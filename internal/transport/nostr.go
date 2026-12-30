package transport

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"sync"
	"time"

	"rssh/internal/identity"
	"rssh/internal/ws"
)

// NIP-01 Ephemeral Kind 24242: Relays route in real-time in RAM and NEVER persist to disk.
const nostrEphemeralKind = 24242

type nostrEvent struct {
	ID        string     `json:"id"`
	PubKey    string     `json:"pubkey"`
	CreatedAt int64      `json:"created_at"`
	Kind      int        `json:"kind"`
	Tags      [][]string `json:"tags"`
	Content   string     `json:"content"`
	Sig       string     `json:"sig"`
}

// nostrConn wraps a NIP-01 WebSocket connection on standard port 443.
type nostrConn struct {
	wsConn *ws.Conn
	priv   *big.Int
	pubHex string

	subMu    sync.RWMutex
	handlers map[string]func([]byte)

	writeMu   sync.Mutex
	closed    chan struct{}
	closeOnce sync.Once
}

func dialNostr(ctx context.Context, relayURL string) (*nostrConn, error) {
	wsConn, err := ws.Dial(ctx, relayURL, ws.DialOptions{Timeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	priv, pubX := secpGenerateKey()
	nc := &nostrConn{
		wsConn:   wsConn,
		priv:     priv,
		pubHex:   hex.EncodeToString(pad32(pubX)),
		handlers: make(map[string]func([]byte)),
		closed:   make(chan struct{}),
	}
	go nc.readLoop()
	return nc, nil
}

func (n *nostrConn) SubscribeTag(subID, tagVal string, fn func([]byte)) error {
	n.subMu.Lock()
	n.handlers[tagVal] = fn
	n.subMu.Unlock()

	filter := map[string]any{
		"kinds": []int{nostrEphemeralKind},
		"#t":    []string{tagVal},
	}
	msg, _ := json.Marshal([]any{"REQ", subID, filter})
	n.writeMu.Lock()
	err := n.wsConn.WriteText(string(msg))
	n.writeMu.Unlock()
	return err
}

func (n *nostrConn) UnsubscribeTag(subID, tagVal string) {
	n.subMu.Lock()
	delete(n.handlers, tagVal)
	n.subMu.Unlock()

	msg, _ := json.Marshal([]any{"CLOSE", subID})
	n.writeMu.Lock()
	_ = n.wsConn.WriteText(string(msg))
	n.writeMu.Unlock()
}

func (n *nostrConn) PublishTag(tagVal string, rawPayload []byte) error {
	ev := nostrEvent{
		PubKey:    n.pubHex,
		CreatedAt: time.Now().Unix(),
		Kind:      nostrEphemeralKind,
		Tags:      [][]string{{"t", tagVal}},
		Content:   base64.StdEncoding.EncodeToString(rawPayload),
	}
	// NIP-01 canonical commitment: [0, pubkey, created_at, kind, tags, content]
	commit, _ := json.Marshal([]any{0, ev.PubKey, ev.CreatedAt, ev.Kind, ev.Tags, ev.Content})
	idHash := sha256.Sum256(commit)
	ev.ID = hex.EncodeToString(idHash[:])
	sig := bip340Sign(n.priv, idHash[:])
	ev.Sig = hex.EncodeToString(sig)

	wire, _ := json.Marshal([]any{"EVENT", ev})
	n.writeMu.Lock()
	err := n.wsConn.WriteText(string(wire))
	n.writeMu.Unlock()
	return err
}

func (n *nostrConn) Close() error {
	n.closeOnce.Do(func() {
		close(n.closed)
		_ = n.wsConn.Close()
	})
	return nil
}

func (n *nostrConn) readLoop() {
	defer n.Close()
	for {
		op, data, err := n.wsConn.ReadMessage()
		if err != nil {
			return
		}
		if op != ws.OpText && op != ws.OpBinary {
			continue
		}
		var arr []json.RawMessage
		if err := json.Unmarshal(data, &arr); err != nil || len(arr) < 3 {
			continue
		}
		var kindStr string
		if err := json.Unmarshal(arr[0], &kindStr); err != nil || kindStr != "EVENT" {
			continue
		}
		var ev nostrEvent
		if err := json.Unmarshal(arr[len(arr)-1], &ev); err != nil {
			continue
		}
		var tagVal string
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "t" {
				tagVal = t[1]
				break
			}
		}
		if tagVal == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(ev.Content)
		if err != nil {
			continue
		}
		n.subMu.RLock()
		fn := n.handlers[tagVal]
		n.subMu.RUnlock()
		if fn != nil {
			fn(raw)
		}
	}
}

// NostrHostListener provides a Zero-Signup Port-443 WSS fallback pool (e.g. wss://nos.lol).
type NostrHostListener struct {
	relays  []string
	store   *identity.Store
	lanFn   func() string
	statusF func(string)
	closed  chan struct{}
}

func StartNostrHostListener(store *identity.Store, relays []string, lanFn func() string, statusF func(string), outCh chan<- IncomingConn) *NostrHostListener {
	if len(relays) == 0 {
		relays = identity.DefaultNostrRelays
	}
	l := &NostrHostListener{
		relays:  relays,
		store:   store,
		lanFn:   lanFn,
		statusF: statusF,
		closed:  make(chan struct{}),
	}
	// Maintain connection to primary port-443 relay
	go l.relayLoop(relays[0], true, outCh)
	return l
}

func (l *NostrHostListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *NostrHostListener) relayLoop(relayURL string, primary bool, outCh chan<- IncomingConn) {
	backoff := 2 * time.Second
	for {
		select {
		case <-l.closed:
			return
		default:
		}
		err := l.runSingleRelay(relayURL, primary, outCh)
		if primary && l.statusF != nil && err != nil {
			l.statusF("reconnecting")
		}
		select {
		case <-l.closed:
			return
		case <-time.After(backoff):
		}
		if backoff < 20*time.Second {
			backoff *= 2
		}
	}
}

func (l *NostrHostListener) runSingleRelay(relayURL string, primary bool, outCh chan<- IncomingConn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	nc, err := dialNostr(ctx, relayURL)
	cancel()
	if err != nil {
		return err
	}
	defer nc.Close()

	var seenMu sync.Mutex
	seen := make(map[string]bool)

	handleInbox := func(raw []byte) {
		h, payload, ok := decodePacket(raw)
		if !ok || h.Type != pktSYN {
			return
		}
		var syn mqttSynPayload
		if err := json.Unmarshal(payload, &syn); err != nil || syn.C2H == "" || syn.H2C == "" {
			return
		}
		key := fmt.Sprintf("%d:%s", h.SessionID, syn.C2H)
		seenMu.Lock()
		if seen[key] {
			seenMu.Unlock()
			return
		}
		seen[key] = true
		seenMu.Unlock()

		go func() {
			subID := "s-" + randHex(4)
			var pConn *PacketStreamConn
			pConn = newPacketStreamConn(
				h.SessionID,
				"nostr-host",
				"nostr-client:"+syn.C2H,
				func(pkt []byte) error { return nc.PublishTag(syn.H2C, pkt) },
				func() { nc.UnsubscribeTag(subID, syn.C2H) },
			)
			if err := nc.SubscribeTag(subID, syn.C2H, func(p []byte) { pConn.FeedPacket(p) }); err != nil {
				_ = pConn.Close()
				return
			}
			lanCSV := ""
			if l.lanFn != nil {
				lanCSV = l.lanFn()
			}
			ackBody, _ := json.Marshal(mqttSynAckPayload{LAN: lanCSV})
			_ = nc.PublishTag(syn.H2C, encodePacket(packetHdr{
				Type:      pktSYNACK,
				SessionID: h.SessionID,
				Ack:       1,
			}, ackBody))

			select {
			case outCh <- IncomingConn{Conn: pConn, Engine: "nostr-wss:443"}:
			case <-l.closed:
				_ = pConn.Close()
			}
		}()
	}

	slot := time.Now().Unix() / 3600
	normID := identity.NormalizeID(l.store.Config.DeviceID)
	for i, s := range []int64{slot - 1, slot, slot + 1} {
		tag := blindNostrTag(l.store.Config.NetKey, normID, s)
		if err := nc.SubscribeTag(fmt.Sprintf("in-%d", i), tag, handleInbox); err != nil {
			return err
		}
	}
	if primary && l.statusF != nil {
		l.statusF("online")
	}

	select {
	case <-l.closed:
		return nil
	case <-nc.closed:
		return errors.New("nostr socket closed")
	}
}

// DialNostr dials a target Device ID over Port-443 Nostr WSS relay pool.
func DialNostr(ctx context.Context, relays []string, netKey, targetID string, allowLANUpgrade bool) (net.Conn, string, error) {
	if len(relays) == 0 {
		relays = identity.DefaultNostrRelays
	}
	norm := identity.NormalizeID(targetID)
	var lastErr error
	for _, rURL := range relays {
		c, eng, err := dialSingleNostr(ctx, rURL, netKey, norm, allowLANUpgrade)
		if err == nil {
			return c, eng, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no nostr relays configured")
	}
	return nil, "", lastErr
}

func dialSingleNostr(ctx context.Context, relayURL, netKey, normTarget string, allowLANUpgrade bool) (net.Conn, string, error) {
	nc, err := dialNostr(ctx, relayURL)
	if err != nil {
		return nil, "", err
	}
	var sidBuf [2]byte
	_, _ = rand.Read(sidBuf[:])
	sid := binary.BigEndian.Uint16(sidBuf[:])
	if sid == 0 {
		sid = 1
	}

	c2hTag := "rs" + randHex(12)
	h2cTag := "rs" + randHex(12)

	synAckCh := make(chan mqttSynAckPayload, 1)
	var streamMu sync.Mutex
	var pConn *PacketStreamConn
	var early [][]byte

	if err := nc.SubscribeTag("c-"+randHex(4), h2cTag, func(raw []byte) {
		h, payload, ok := decodePacket(raw)
		if !ok || h.SessionID != sid {
			return
		}
		if h.Type == pktSYNACK {
			var sa mqttSynAckPayload
			_ = json.Unmarshal(payload, &sa)
			select {
			case synAckCh <- sa:
			default:
			}
			return
		}
		streamMu.Lock()
		pc := pConn
		if pc == nil {
			cp := make([]byte, len(raw))
			copy(cp, raw)
			early = append(early, cp)
		}
		streamMu.Unlock()
		if pc != nil {
			pc.FeedPacket(raw)
		}
	}); err != nil {
		_ = nc.Close()
		return nil, "", err
	}

	time.Sleep(120 * time.Millisecond) // Let REQ settle on relay before firing SYN
	synBody, _ := json.Marshal(mqttSynPayload{C2H: c2hTag, H2C: h2cTag})
	synPkt := encodePacket(packetHdr{Type: pktSYN, SessionID: sid}, synBody)
	inboxTag := blindNostrTag(netKey, normTarget, time.Now().Unix()/3600)
	if err := nc.PublishTag(inboxTag, synPkt); err != nil {
		_ = nc.Close()
		return nil, "", err
	}

	tOut := time.NewTimer(8 * time.Second)
	defer tOut.Stop()
	var ack mqttSynAckPayload
	select {
	case ack = <-synAckCh:
	case <-tOut.C:
		_ = nc.Close()
		return nil, "", fmt.Errorf("device %s did not respond on Nostr WSS :443", identity.FormatID(normTarget))
	case <-ctx.Done():
		_ = nc.Close()
		return nil, "", ctx.Err()
	}

	if allowLANUpgrade && ack.LAN != "" {
		if lanConn, lErr := TryDialEndpoints(ctx, ack.LAN, 200*time.Millisecond); lErr == nil {
			_ = nc.PublishTag(c2hTag, encodePacket(packetHdr{Type: pktFIN, SessionID: sid}, nil))
			_ = nc.Close()
			return lanConn, "lan(nostr-signaled)", nil
		}
	}

	streamMu.Lock()
	pConn = newPacketStreamConn(
		sid,
		"nostr-client",
		"nostr-host:"+normTarget,
		func(pkt []byte) error { return nc.PublishTag(c2hTag, pkt) },
		func() { _ = nc.Close() },
	)
	buf := early
	early = nil
	streamMu.Unlock()

	for _, p := range buf {
		pConn.FeedPacket(p)
	}
	return pConn, "nostr-wss:443", nil
}

func blindNostrTag(netKey, normID string, hourSlot int64) string {
	mac := hmac.New(sha256.New, []byte(netKey))
	mac.Write([]byte("rssh-nostr-v1:"))
	mac.Write([]byte(normID))
	mac.Write([]byte(":"))
	mac.Write([]byte(strconv.FormatInt(hourSlot, 10)))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// --- Zero-Dependency Pure Go math/big secp256k1 + BIP-340 Schnorr Signer ---
// Used strictly for ephemeral Nostr NIP-01 relay envelope compliance (E2EE security is provided by Layer-1 X25519+Ed25519+ChaCha20).

var (
	secpP, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F", 16)
	secpN, _  = new(big.Int).SetString("FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141", 16)
	secpGx, _ = new(big.Int).SetString("79BE667EF9DCBBAC55A06295CE870B07029BFCDB2DCE28D959F2815B16F81798", 16)
	secpGy, _ = new(big.Int).SetString("483ADA7726A3C4655DA4FBFC0E1108A8FD17B448A68554199C47D08FFB10D4B8", 16)
	bigTwo    = big.NewInt(2)
	bigThree  = big.NewInt(3)
)

func secpAdd(x1, y1, x2, y2 *big.Int) (*big.Int, *big.Int) {
	if x1 == nil {
		return x2, y2
	}
	if x2 == nil {
		return x1, y1
	}
	if x1.Cmp(x2) == 0 {
		if y1.Cmp(y2) != 0 || y1.Sign() == 0 {
			return nil, nil
		}
		// Point doubling: s = (3*x1^2) / (2*y1) mod p
		num := new(big.Int).Mul(x1, x1)
		num.Mul(num, bigThree)
		num.Mod(num, secpP)
		den := new(big.Int).Mul(bigTwo, y1)
		den.ModInverse(den, secpP)
		s := new(big.Int).Mul(num, den)
		s.Mod(s, secpP)

		x3 := new(big.Int).Mul(s, s)
		x3.Sub(x3, x1)
		x3.Sub(x3, x2)
		x3.Mod(x3, secpP)

		y3 := new(big.Int).Sub(x1, x3)
		y3.Mul(s, y3)
		y3.Sub(y3, y1)
		y3.Mod(y3, secpP)
		return x3, y3
	}
	num := new(big.Int).Sub(y2, y1)
	num.Mod(num, secpP)
	den := new(big.Int).Sub(x2, x1)
	den.Mod(den, secpP)
	den.ModInverse(den, secpP)
	s := new(big.Int).Mul(num, den)
	s.Mod(s, secpP)

	x3 := new(big.Int).Mul(s, s)
	x3.Sub(x3, x1)
	x3.Sub(x3, x2)
	x3.Mod(x3, secpP)

	y3 := new(big.Int).Sub(x1, x3)
	y3.Mul(s, y3)
	y3.Sub(y3, y1)
	y3.Mod(y3, secpP)
	return x3, y3
}

func secpScalarBaseMult(k *big.Int) (*big.Int, *big.Int) {
	var rx, ry *big.Int
	qx, qy := new(big.Int).Set(secpGx), new(big.Int).Set(secpGy)
	for i := 0; i < k.BitLen(); i++ {
		if k.Bit(i) == 1 {
			rx, ry = secpAdd(rx, ry, qx, qy)
		}
		qx, qy = secpAdd(qx, qy, qx, qy)
	}
	return rx, ry
}

func secpGenerateKey() (*big.Int, *big.Int) {
	var buf [32]byte
	for {
		_, _ = rand.Read(buf[:])
		d := new(big.Int).SetBytes(buf[:])
		d.Mod(d, secpN)
		if d.Sign() <= 0 {
			continue
		}
		px, py := secpScalarBaseMult(d)
		if py.Bit(0) == 1 {
			d.Sub(secpN, d)
		}
		return d, px
	}
}

func bip340TaggedHash(tag string, msgs ...[]byte) []byte {
	th := sha256.Sum256([]byte(tag))
	h := sha256.New()
	h.Write(th[:])
	h.Write(th[:])
	for _, m := range msgs {
		h.Write(m)
	}
	return h.Sum(nil)
}

func bip340Sign(d *big.Int, msg32 []byte) []byte {
	px, py := secpScalarBaseMult(d)
	dUse := new(big.Int).Set(d)
	if py.Bit(0) == 1 {
		dUse.Sub(secpN, dUse)
	}

	var randAux [32]byte
	_, _ = rand.Read(randAux[:])
	kHash := bip340TaggedHash("BIP0340/nonce", randAux[:], pad32(px), msg32)
	k := new(big.Int).SetBytes(kHash)
	k.Mod(k, secpN)
	if k.Sign() == 0 {
		k.SetInt64(1)
	}

	rx, ry := secpScalarBaseMult(k)
	if ry.Bit(0) == 1 {
		k.Sub(secpN, k)
	}

	eHash := bip340TaggedHash("BIP0340/challenge", pad32(rx), pad32(px), msg32)
	e := new(big.Int).SetBytes(eHash)
	e.Mod(e, secpN)

	// s = (k + e*d) mod n
	s := new(big.Int).Mul(e, dUse)
	s.Add(s, k)
	s.Mod(s, secpN)

	sig := make([]byte, 64)
	copy(sig[0:32], pad32(rx))
	copy(sig[32:64], pad32(s))
	return sig
}

func pad32(v *big.Int) []byte {
	out := make([]byte, 32)
	b := v.Bytes()
	if len(b) > 32 {
		b = b[len(b)-32:]
	}
	copy(out[32-len(b):], b)
	return out
}
