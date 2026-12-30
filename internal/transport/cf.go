package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"rssh/internal/identity"
	"rssh/internal/ws"
)

type cfControlMsg struct {
	Type      string `json:"type"`
	SID       string `json:"sid,omitempty"`
	HostLAN   string `json:"hostLan,omitempty"`
	ClientLAN string `json:"clientLan,omitempty"`
}

// CFHostListener maintains persistent hibernated WebSocket presence on Cloudflare Worker (or rssh relay).
type CFHostListener struct {
	baseURL string
	token   string
	store   *identity.Store
	lanFn   func() string
	statusF func(string)
	closed  chan struct{}
}

func StartCFHostListener(store *identity.Store, baseURL, token string, lanFn func() string, statusF func(string), outCh chan<- IncomingConn) *CFHostListener {
	l := &CFHostListener{
		baseURL: normalizeWSBaseURL(baseURL),
		token:   token,
		store:   store,
		lanFn:   lanFn,
		statusF: statusF,
		closed:  make(chan struct{}),
	}
	go l.keepConnectedLoop(identity.NormalizeID(store.Config.DeviceID), true, outCh)
	if store.Config.Alias != "" {
		alias := identity.NormalizeID(store.Config.Alias)
		if alias != "" && alias != identity.NormalizeID(store.Config.DeviceID) {
			go l.keepConnectedLoop(alias, false, outCh)
		}
	}
	return l
}

func (l *CFHostListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *CFHostListener) keepConnectedLoop(regID string, primary bool, outCh chan<- IncomingConn) {
	backoff := time.Second
	for {
		select {
		case <-l.closed:
			return
		default:
		}

		err := l.runSingleSession(regID, primary, outCh)
		if primary && l.statusF != nil && err != nil {
			l.statusF("reconnecting (" + err.Error() + ")")
		}

		select {
		case <-l.closed:
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (l *CFHostListener) runSingleSession(regID string, primary bool, outCh chan<- IncomingConn) error {
	lanCSV := ""
	if l.lanFn != nil {
		lanCSV = l.lanFn()
	}
	u, err := buildCFURL(l.baseURL, map[string]string{
		"id":   regID,
		"role": "host",
		"lan":  lanCSV,
	})
	if err != nil {
		return err
	}

	hdrs := map[string]string{}
	if l.token != "" {
		hdrs["X-Rssh-Token"] = l.token
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-l.closed:
			cancel()
		case <-ctx.Done():
		}
	}()

	conn, err := ws.Dial(ctx, u, ws.DialOptions{Headers: hdrs, Timeout: 12 * time.Second})
	if err != nil {
		return err
	}
	defer conn.Close()

	if primary && l.statusF != nil {
		l.statusF("online")
	}

	// Keepalive compatible with Cloudflare Durable Object WebSocketAutoResponse("PING","PONG")
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-l.closed:
				return
			case <-t.C:
				if wErr := conn.WriteText("PING"); wErr != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	for {
		op, data, rErr := conn.ReadMessage()
		if rErr != nil {
			return rErr
		}
		if op != ws.OpText && op != ws.OpBinary {
			continue
		}
		if string(data) == "PONG" {
			continue
		}
		var msg cfControlMsg
		if jErr := json.Unmarshal(data, &msg); jErr != nil {
			continue
		}
		if msg.Type == "DIAL" && msg.SID != "" {
			go l.acceptPipe(regID, msg.SID, hdrs, outCh)
		}
	}
}

func (l *CFHostListener) acceptPipe(regID, sid string, hdrs map[string]string, outCh chan<- IncomingConn) {
	u, err := buildCFURL(l.baseURL, map[string]string{
		"id":   regID,
		"role": "pipe",
		"sid":  sid,
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	pipeWS, err := ws.Dial(ctx, u, ws.DialOptions{Headers: hdrs, Timeout: 12 * time.Second})
	if err != nil {
		return
	}
	select {
	case outCh <- IncomingConn{Conn: ws.NewStreamAdapter(pipeWS), Engine: "cf"}:
	case <-l.closed:
		_ = pipeWS.Close()
	}
}

// DialCF connects to a target Device ID via Cloudflare Edge Worker (and upgrades to <1ms Direct LAN if reachable).
func DialCF(ctx context.Context, baseURL, token, targetID string, allowLANUpgrade bool) (net.Conn, string, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, "", errors.New("cloudflare worker URL not configured")
	}
	norm := identity.NormalizeID(targetID)
	sid := randHex(12)

	u, err := buildCFURL(normalizeWSBaseURL(baseURL), map[string]string{
		"id":   norm,
		"role": "client",
		"sid":  sid,
	})
	if err != nil {
		return nil, "", err
	}

	hdrs := map[string]string{}
	if token != "" {
		hdrs["X-Rssh-Token"] = token
	}

	cws, err := ws.Dial(ctx, u, ws.DialOptions{Headers: hdrs, Timeout: 12 * time.Second})
	if err != nil {
		return nil, "", err
	}

	deadline := time.Now().Add(12 * time.Second)
	_ = cws.SetReadDeadline(deadline)
	for {
		op, data, rErr := cws.ReadMessage()
		if rErr != nil {
			_ = cws.Close()
			return nil, "", fmt.Errorf("cf relay handshake failed: %w", rErr)
		}
		if op != ws.OpText && op != ws.OpBinary {
			continue
		}
		var msg cfControlMsg
		if jErr := json.Unmarshal(data, &msg); jErr != nil {
			continue
		}
		if msg.Type == "RINGING" && allowLANUpgrade && msg.HostLAN != "" {
			if lanConn, lErr := TryDialEndpoints(ctx, msg.HostLAN, 220*time.Millisecond); lErr == nil {
				_ = cws.Close()
				return lanConn, "lan(cf-signaled)", nil
			}
		}
		if msg.Type == "READY" {
			_ = cws.SetReadDeadline(time.Time{})
			return ws.NewStreamAdapter(cws), "cf-wss", nil
		}
	}
}

// ServeRelay runs a built-in self-hosted HTTP/WebSocket relay speaking the exact Cloudflare Worker protocol.
func ServeRelay(ctx context.Context, listenAddr, requiredToken string) error {
	type hostSlot struct {
		ws  *ws.Conn
		lan string
	}
	var mu sync.Mutex
	hosts := make(map[string]hostSlot)
	waitingClients := make(map[string]*ws.Conn) // key: id + ":" + sid

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if requiredToken != "" {
			tok := r.Header.Get("X-Rssh-Token")
			if tok == "" {
				tok = r.URL.Query().Get("token")
			}
			if tok != requiredToken {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
		}
		devID := identity.NormalizeID(r.URL.Query().Get("id"))
		if devID == "" {
			http.Error(w, "Missing ?id=", http.StatusBadRequest)
			return
		}
		role := r.URL.Query().Get("role")
		sid := r.URL.Query().Get("sid")
		lan := r.URL.Query().Get("lan")

		switch role {
		case "host":
			c, err := ws.UpgradeHTTP(w, r)
			if err != nil {
				return
			}
			mu.Lock()
			if old, ok := hosts[devID]; ok {
				_ = old.ws.Close()
			}
			hosts[devID] = hostSlot{ws: c, lan: lan}
			mu.Unlock()

			defer func() {
				mu.Lock()
				if cur, ok := hosts[devID]; ok && cur.ws == c {
					delete(hosts, devID)
				}
				mu.Unlock()
				_ = c.Close()
			}()

			for {
				op, data, rErr := c.ReadMessage()
				if rErr != nil {
					return
				}
				if (op == ws.OpText || op == ws.OpBinary) && string(data) == "PING" {
					_ = c.WriteText("PONG")
				}
			}

		case "client":
			mu.Lock()
			h, ok := hosts[devID]
			mu.Unlock()
			if !ok {
				http.Error(w, "Host device offline", http.StatusNotFound)
				return
			}
			if sid == "" {
				sid = randHex(12)
			}
			c, err := ws.UpgradeHTTP(w, r)
			if err != nil {
				return
			}
			key := devID + ":" + sid
			mu.Lock()
			waitingClients[key] = c
			mu.Unlock()

			dialB, _ := json.Marshal(cfControlMsg{Type: "DIAL", SID: sid, ClientLAN: lan})
			if wErr := h.ws.WriteText(string(dialB)); wErr != nil {
				mu.Lock()
				delete(waitingClients, key)
				mu.Unlock()
				_ = c.Close()
				return
			}
			ringB, _ := json.Marshal(cfControlMsg{Type: "RINGING", SID: sid, HostLAN: h.lan})
			_ = c.WriteText(string(ringB))

			// Wait up to 15s to be claimed by pipe; once claimed, pipe handler owns both sockets.
			time.Sleep(15 * time.Second)
			mu.Lock()
			stillWaiting := waitingClients[key] == c
			if stillWaiting {
				delete(waitingClients, key)
			}
			mu.Unlock()
			if stillWaiting {
				_ = c.Close()
			}

		case "pipe":
			key := devID + ":" + sid
			mu.Lock()
			clientWS, ok := waitingClients[key]
			if ok {
				delete(waitingClients, key)
			}
			mu.Unlock()
			if !ok {
				http.Error(w, "Session expired", http.StatusGone)
				return
			}
			pipeWS, err := ws.UpgradeHTTP(w, r)
			if err != nil {
				_ = clientWS.Close()
				return
			}
			readyB, _ := json.Marshal(cfControlMsg{Type: "READY", SID: sid})
			if wErr := clientWS.WriteText(string(readyB)); wErr != nil {
				_ = clientWS.Close()
				_ = pipeWS.Close()
				return
			}
			bridgeWebSockets(clientWS, pipeWS)

		default:
			http.Error(w, "Invalid role", http.StatusBadRequest)
		}
	})

	srv := &http.Server{Addr: listenAddr, Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	err := srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func bridgeWebSockets(a, b *ws.Conn) {
	var once sync.Once
	closeBoth := func() {
		once.Do(func() {
			_ = a.Close()
			_ = b.Close()
		})
	}
	var wg sync.WaitGroup
	wg.Add(2)
	pump := func(src, dst *ws.Conn) {
		defer wg.Done()
		defer closeBoth()
		for {
			op, data, err := src.ReadMessage()
			if err != nil {
				return
			}
			if op == ws.OpBinary || op == ws.OpText {
				if wErr := dst.WriteFrame(op, data); wErr != nil {
					return
				}
			}
		}
	}
	go pump(a, b)
	go pump(b, a)
	wg.Wait()
}

func normalizeWSBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "https://") {
		return "wss://" + strings.TrimPrefix(s, "https://")
	}
	if strings.HasPrefix(s, "http://") {
		return "ws://" + strings.TrimPrefix(s, "http://")
	}
	if !strings.Contains(s, "://") && s != "" {
		return "wss://" + s
	}
	return s
}

func buildCFURL(base string, params map[string]string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if u.Path == "" {
		u.Path = "/"
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
