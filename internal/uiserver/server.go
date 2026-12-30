package uiserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"rssh/internal/agent"
	"rssh/internal/identity"
	"rssh/internal/sshclient"
)

//go:embed web
var webFS embed.FS

// Options configures the local RSSH web UI server.
type Options struct {
	Store     *identity.Store
	Version   string
	Listen    string
	Transport string
	NoAuth    bool
	AutoStart bool
	// LaunchAtLogin reports whether the OS autostart entry is installed.
	LaunchAtLogin func() bool
	// SetLaunchAtLogin installs or removes the OS autostart entry.
	SetLaunchAtLogin func(bool) error
}

type logEntry struct {
	ID   int64  `json:"id"`
	Time string `json:"time"`
	Line string `json:"line"`
}

type activeConn struct {
	ID        string
	Client    *sshclient.Client
	CreatedAt time.Time
}

type uiSettings struct {
	AutoStart *bool `json:"auto_start,omitempty"`
}

// Server hosts the embedded web UI, REST API, terminal WebSockets and host agent lifecycle.
type Server struct {
	store  *identity.Store
	opts   Options
	token  string
	ln     net.Listener
	http   *http.Server
	agent  *agent.Agent
	quitCh chan struct{}
	once   sync.Once

	mu      sync.Mutex
	logs    []logEntry
	nextLog int64
	conns   map[string]*activeConn
	auto    bool
	stopped bool
}

// Start launches the localhost UI server and optionally starts the host agent.
func Start(opts Options) (*Server, error) {
	if opts.Listen == "" {
		opts.Listen = "127.0.0.1:0"
	}
	if opts.Transport == "" {
		opts.Transport = "auto"
	}
	token, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	s := &Server{
		store:  opts.Store,
		opts:   opts,
		token:  token,
		quitCh: make(chan struct{}),
		conns:  make(map[string]*activeConn),
		auto:   opts.AutoStart,
	}
	s.loadUISettings()

	s.agent = agent.New(opts.Store, agent.Options{
		Transport:        opts.Transport,
		NoAuthWithNetKey: opts.NoAuth,
		OnLog:            s.addLog,
	})

	if err := validateLoopbackListen(opts.Listen); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", opts.Listen)
	if err != nil {
		return nil, fmt.Errorf("listen UI: %w", err)
	}
	s.ln = ln

	mux := http.NewServeMux()
	s.routes(mux)
	s.http = &http.Server{
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	go func() {
		_ = s.http.Serve(ln)
	}()

	if s.auto {
		if err := s.agent.Start(); err != nil {
			s.addLog("agent start failed: " + err.Error())
		} else {
			s.addLog("agent started")
		}
	}
	return s, nil
}

func (s *Server) URL() string {
	return fmt.Sprintf("http://%s/?token=%s", s.ln.Addr().String(), s.token)
}

func (s *Server) BaseURL() string {
	return fmt.Sprintf("http://%s", s.ln.Addr().String())
}

func (s *Server) Token() string { return s.token }

// AgentRunning reports whether the host agent is accepting connections.
func (s *Server) AgentRunning() bool { return s.agent != nil && s.agent.Running() }

// StartAgent starts the host agent and records it in the activity log.
func (s *Server) StartAgent() error {
	if err := s.agent.Start(); err != nil {
		s.addLog("agent start failed: " + err.Error())
		return err
	}
	s.addLog("agent started")
	return nil
}

// StopAgent stops the host agent and records it in the activity log.
func (s *Server) StopAgent() {
	s.agent.Stop()
	s.addLog("agent stopped")
}

// QuitCh fires when the UI asks the process to exit.
func (s *Server) QuitCh() <-chan struct{} { return s.quitCh }

// Shutdown stops HTTP, the host agent and all SSH connections.
func (s *Server) Shutdown() {
	s.once.Do(func() {
		close(s.quitCh)
		s.mu.Lock()
		s.stopped = true
		conns := make([]*activeConn, 0, len(s.conns))
		for _, c := range s.conns {
			conns = append(conns, c)
		}
		s.conns = make(map[string]*activeConn)
		s.mu.Unlock()

		for _, c := range conns {
			c.Client.Close()
		}
		if s.agent != nil {
			s.agent.Stop()
		}
		if s.http != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = s.http.Shutdown(ctx)
			cancel()
		}
		if s.ln != nil {
			_ = s.ln.Close()
		}
	})
}

func (s *Server) addLog(line string) {
	s.mu.Lock()
	s.nextLog++
	entry := logEntry{
		ID:   s.nextLog,
		Time: time.Now().Format("15:04:05"),
		Line: line,
	}
	s.logs = append(s.logs, entry)
	if len(s.logs) > 600 {
		s.logs = s.logs[len(s.logs)-600:]
	}
	s.mu.Unlock()
}

func (s *Server) uiSettingsPath() string {
	return filepath.Join(s.store.Dir, "ui_settings.json")
}

func (s *Server) loadUISettings() {
	raw, err := os.ReadFile(s.uiSettingsPath())
	if err != nil {
		return
	}
	var st uiSettings
	if json.Unmarshal(raw, &st) == nil && st.AutoStart != nil {
		s.auto = *st.AutoStart
	}
}

func (s *Server) saveAutoStart(v bool) error {
	s.auto = v
	b, err := json.MarshalIndent(uiSettings{AutoStart: &v}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.uiSettingsPath(), b, 0600)
}

func (s *Server) routes(mux *http.ServeMux) {
	sub, err := fs.Sub(webFS, "web")
	if err == nil {
		fileSrv := http.FileServer(http.FS(sub))
		mux.Handle("/", fileSrv)
	}

	mux.HandleFunc("/api/state", s.requireAuth(s.handleState))
	mux.HandleFunc("/api/config", s.requireAuth(s.handleConfig))
	mux.HandleFunc("/api/agent/start", s.requireAuth(s.handleAgentStart))
	mux.HandleFunc("/api/agent/stop", s.requireAuth(s.handleAgentStop))
	mux.HandleFunc("/api/keys", s.requireAuth(s.handleKeys))
	mux.HandleFunc("/api/keys/add", s.requireAuth(s.handleKeyAdd))
	mux.HandleFunc("/api/keys/remove", s.requireAuth(s.handleKeyRemove))
	mux.HandleFunc("/api/known/forget", s.requireAuth(s.handleKnownForget))
	mux.HandleFunc("/api/connect", s.requireAuth(s.handleConnect))
	mux.HandleFunc("/api/disconnect", s.requireAuth(s.handleDisconnect))
	mux.HandleFunc("/api/quit", s.requireAuth(s.handleQuit))

	mux.HandleFunc("/api/sftp/list", s.requireAuth(s.handleSFTPList))
	mux.HandleFunc("/api/sftp/download", s.requireAuth(s.handleSFTPDownload))
	mux.HandleFunc("/api/sftp/upload", s.requireAuth(s.handleSFTPUpload))
	mux.HandleFunc("/api/sftp/mkdir", s.requireAuth(s.handleSFTPMkdir))
	mux.HandleFunc("/api/sftp/remove", s.requireAuth(s.handleSFTPRemove))
	mux.HandleFunc("/api/sftp/rename", s.requireAuth(s.handleSFTPRename))

	mux.HandleFunc("/ws/term", s.handleTerminalWS)
}

// validateLoopbackListen enforces that the local dashboard never binds to a
// network interface. Only loopback hosts are accepted so the unencrypted HTTP
// dashboard and its bearer token can never be exposed to the LAN or internet.
func validateLoopbackListen(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid UI listen address %q: %w", addr, err)
	}
	host = strings.TrimSpace(host)
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("UI listen address %q must be a loopback address (127.0.0.1, ::1, or localhost)", addr)
	}
	return nil
}

// securityHeaders adds baseline hardening headers to every dashboard response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func tokensEqual(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !sameOrigin(r) {
			writeErr(w, http.StatusForbidden, "invalid origin")
			return
		}
		tok := r.Header.Get("X-Rssh-Token")
		// Query tokens are kept only for GET downloads/navigation; state-changing
		// requests must carry the custom header (which cross-origin forms cannot set).
		if tok == "" && r.Method == http.MethodGet {
			tok = r.URL.Query().Get("token")
		}
		if !tokensEqual(tok, s.token) {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cfg := s.store.Config
	keys := readAuthorizedKeys(s.store.AuthorizedKeysPath())

	s.mu.Lock()
	logs := append([]logEntry(nil), s.logs...)
	conns := make([]map[string]any, 0, len(s.conns))
	for _, c := range s.conns {
		conns = append(conns, map[string]any{
			"id":        c.ID,
			"target":    c.Client.Target,
			"engine":    c.Client.Engine,
			"peerFP":    c.Client.PeerFP,
			"createdAt": c.CreatedAt.Format(time.RFC3339),
		})
	}
	auto := s.auto
	s.mu.Unlock()

	known := s.store.KnownDevices()
	knownList := make([]map[string]string, 0, len(known))
	for id, pub := range known {
		knownList = append(knownList, map[string]string{
			"id":        id,
			"formatted": identity.FormatID(id),
			"publicKey": pub,
		})
	}

	agentState := map[string]any{
		"running":   s.agent.Running(),
		"startedAt": s.agent.StartedAt(),
		"statuses":  s.agent.StatusMap(),
	}

	resp := map[string]any{
		"device": map[string]any{
			"id":              cfg.DeviceID,
			"formattedId":     identity.FormatID(cfg.DeviceID),
			"alias":           cfg.Alias,
			"fingerprint":     identity.FingerprintShort(s.store.PubKey),
			"accessToken":     cfg.AccessToken,
			"netKey":          cfg.NetKey,
			"cloudflareUrl":   cfg.CloudflareURL,
			"cloudflareToken": cfg.CloudflareTok,
			"mqttBrokers":     cfg.MQTTBrokers,
			"nostrRelays":     cfg.NostrRelays,
			"dir":             s.store.Dir,
		},
		"agent":       agentState,
		"logs":        logs,
		"keys":        keys,
		"known":       knownList,
		"connections": conns,
		"ui": map[string]any{
			"autoStart":     auto,
			"launchAtLogin": s.launchAtLogin(),
			"version":       s.opts.Version,
			"os":            runtime.GOOS,
			"arch":          runtime.GOARCH,
		},
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		NetKey          *string   `json:"netKey"`
		Alias           *string   `json:"alias"`
		AccessToken     *string   `json:"accessToken"`
		CloudflareURL   *string   `json:"cloudflareUrl"`
		CloudflareToken *string   `json:"cloudflareToken"`
		MQTTBrokers     *[]string `json:"mqttBrokers"`
		NostrRelays     *[]string `json:"nostrRelays"`
		AutoStart       *bool     `json:"autoStart"`
		LaunchAtLogin   *bool     `json:"launchAtLogin"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	// Stop the running agent first so the config file is not read mid-mutation.
	wasRunning := s.agent.Running()
	if wasRunning {
		s.agent.Stop()
	}
	cfg := &s.store.Config
	if req.NetKey != nil && strings.TrimSpace(*req.NetKey) != "" {
		cfg.NetKey = strings.TrimSpace(*req.NetKey)
	}
	if req.Alias != nil {
		cfg.Alias = identity.NormalizeID(*req.Alias)
	}
	if req.AccessToken != nil && strings.TrimSpace(*req.AccessToken) != "" {
		cfg.AccessToken = strings.TrimSpace(*req.AccessToken)
	}
	if req.CloudflareURL != nil {
		cfg.CloudflareURL = strings.TrimSpace(*req.CloudflareURL)
	}
	if req.CloudflareToken != nil {
		cfg.CloudflareTok = strings.TrimSpace(*req.CloudflareToken)
	}
	if req.MQTTBrokers != nil {
		cfg.MQTTBrokers = cleanList(*req.MQTTBrokers)
	}
	if req.NostrRelays != nil {
		cfg.NostrRelays = cleanList(*req.NostrRelays)
	}
	if err := s.store.Save(); err != nil {
		if wasRunning {
			_ = s.agent.Start()
		}
		writeErr(w, http.StatusInternalServerError, "save config: "+err.Error())
		return
	}
	if req.AutoStart != nil {
		saved := *req.AutoStart
		s.mu.Lock()
		s.auto = saved
		s.mu.Unlock()
		if err := s.saveAutoStart(saved); err != nil {
			s.addLog("save ui settings failed: " + err.Error())
		}
	}
	if req.LaunchAtLogin != nil && s.opts.SetLaunchAtLogin != nil {
		if err := s.opts.SetLaunchAtLogin(*req.LaunchAtLogin); err != nil {
			s.addLog("launch at login failed: " + err.Error())
			if wasRunning {
				_ = s.agent.Start()
			}
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if wasRunning {
		s.addLog("agent restarting after config change")
		if err := s.agent.Start(); err != nil {
			s.addLog("agent restart failed: " + err.Error())
		} else {
			s.addLog("agent restarted")
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) launchAtLogin() bool {
	if s.opts.LaunchAtLogin == nil {
		return false
	}
	return s.opts.LaunchAtLogin()
}

func cleanList(in []string) []string {
	var out []string
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) handleAgentStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if err := s.agent.Start(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.addLog("agent started")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAgentStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.agent.Stop()
	s.addLog("agent stopped")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Target    string `json:"target"`
		Password  string `json:"password"`
		Transport string `json:"transport"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	req.Target = strings.TrimSpace(req.Target)
	if req.Target == "" {
		writeErr(w, http.StatusBadRequest, "target device ID required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	client, err := sshclient.Dial(ctx, s.store, req.Target, sshclient.DialOptions{
		Transport: req.Transport,
		Password:  req.Password,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	id, err := randomHex(8)
	if err != nil {
		client.Close()
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	ac := &activeConn{ID: id, Client: client, CreatedAt: time.Now()}
	s.mu.Lock()
	s.conns[id] = ac
	s.mu.Unlock()
	s.addLog(fmt.Sprintf("connected to %s via %s (E2EE %s)", identity.FormatID(client.Target), client.Engine, client.PeerFP))
	writeJSON(w, http.StatusOK, map[string]any{
		"id":        id,
		"target":    client.Target,
		"formatted": identity.FormatID(client.Target),
		"engine":    client.Engine,
		"peerFP":    client.PeerFP,
	})
}

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	s.mu.Lock()
	ac := s.conns[req.ID]
	if ac != nil {
		delete(s.conns, req.ID)
	}
	s.mu.Unlock()
	if ac == nil {
		writeErr(w, http.StatusNotFound, "connection not found")
		return
	}
	ac.Client.Close()
	s.addLog("disconnected " + identity.FormatID(ac.Client.Target))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	go s.Shutdown()
}

func (s *Server) handleKeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": readAuthorizedKeys(s.store.AuthorizedKeysPath())})
}

func (s *Server) handleKeyAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Key string `json:"key"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	key := strings.TrimSpace(req.Key)
	if key == "" {
		writeErr(w, http.StatusBadRequest, "empty key")
		return
	}
	if raw, err := os.ReadFile(key); err == nil && len(raw) > 0 {
		key = strings.TrimSpace(string(raw))
	}
	// Only accept syntactically valid OpenSSH public-key lines.
	var keyLines []string
	for _, line := range strings.Split(key, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line)); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid SSH public key")
			return
		}
		keyLines = append(keyLines, line)
	}
	if len(keyLines) == 0 {
		writeErr(w, http.StatusBadRequest, "empty key")
		return
	}
	f, err := os.OpenFile(s.store.AuthorizedKeysPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, err = fmt.Fprintln(f, strings.Join(keyLines, "\n"))
	_ = f.Close()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleKeyRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Index int `json:"index"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	keys := readAuthorizedKeys(s.store.AuthorizedKeysPath())
	if req.Index < 0 || req.Index >= len(keys) {
		writeErr(w, http.StatusBadRequest, "invalid key index")
		return
	}
	keys = append(keys[:req.Index], keys[req.Index+1:]...)
	content := strings.Join(keys, "\n")
	if content != "" {
		content += "\n"
	}
	if err := os.WriteFile(s.store.AuthorizedKeysPath(), []byte(content), 0600); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleKnownForget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.store.ForgetKnownDevice(req.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func readAuthorizedKeys(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

func (s *Server) getConn(id string) (*activeConn, error) {
	s.mu.Lock()
	ac := s.conns[id]
	s.mu.Unlock()
	if ac == nil {
		return nil, errors.New("connection not found or closed")
	}
	return ac, nil
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
