package transport

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"rssh/internal/identity"
	"rssh/internal/ws"
)

type mqttSynPayload struct {
	C2H string `json:"c2h"`
	H2C string `json:"h2c"`
}

type mqttSynAckPayload struct {
	LAN string `json:"lan,omitempty"`
}

// mqttClient implements a minimal, high-throughput, zero-dependency MQTT v3.1.1 binary client over WebSocket.
type mqttClient struct {
	wsConn *ws.Conn
	br     *bufio.Reader

	writeMu sync.Mutex
	pktID   atomic.Uint32

	subMu    sync.RWMutex
	handlers map[string]func([]byte)
	subAcks  map[uint16]chan struct{}

	closed    chan struct{}
	closeOnce sync.Once
}

func dialMQTT(ctx context.Context, brokerURL string) (*mqttClient, error) {
	u, err := url.Parse(brokerURL)
	if err != nil {
		return nil, err
	}
	var user, pass string
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
		u.User = nil
	}

	wsConn, err := ws.Dial(ctx, u.String(), ws.DialOptions{
		Subprotocol: "mqtt",
		Timeout:     12 * time.Second,
	})
	if err != nil {
		return nil, err
	}

	stream := ws.NewStreamAdapter(wsConn)
	br := bufio.NewReaderSize(stream, 64*1024)

	clientID := "rssh-" + randHex(6)
	connPkt := buildMQTTConnect(clientID, user, pass, 45)
	_ = wsConn.SetDeadline(time.Now().Add(10 * time.Second))
	if err := wsConn.WriteBinary(connPkt); err != nil {
		_ = wsConn.Close()
		return nil, err
	}

	pType, body, err := readMQTTPacket(br)
	_ = wsConn.SetDeadline(time.Time{})
	if err != nil {
		_ = wsConn.Close()
		return nil, fmt.Errorf("mqtt read connack: %w", err)
	}
	if pType != 2 || len(body) < 2 || body[1] != 0 {
		_ = wsConn.Close()
		code := byte(255)
		if len(body) >= 2 {
			code = body[1]
		}
		return nil, fmt.Errorf("mqtt connack rejected (code=%d)", code)
	}

	mc := &mqttClient{
		wsConn:   wsConn,
		br:       br,
		handlers: make(map[string]func([]byte)),
		subAcks:  make(map[uint16]chan struct{}),
		closed:   make(chan struct{}),
	}
	go mc.readLoop()
	go mc.keepAliveLoop()
	return mc, nil
}

func (m *mqttClient) Subscribe(ctx context.Context, topic string, fn func([]byte)) error {
	id := uint16(m.pktID.Add(1)%65000 + 1)
	ackCh := make(chan struct{})

	m.subMu.Lock()
	m.handlers[topic] = fn
	m.subAcks[id] = ackCh
	m.subMu.Unlock()

	pkt := buildMQTTSubscribe(id, topic)
	m.writeMu.Lock()
	err := m.wsConn.WriteBinary(pkt)
	m.writeMu.Unlock()
	if err != nil {
		return err
	}

	select {
	case <-ackCh:
		return nil
	case <-m.closed:
		return errors.New("mqtt connection closed during subscribe")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *mqttClient) Unsubscribe(topic string) {
	m.subMu.Lock()
	delete(m.handlers, topic)
	m.subMu.Unlock()

	id := uint16(m.pktID.Add(1)%65000 + 1)
	pkt := buildMQTTUnsubscribe(id, topic)
	m.writeMu.Lock()
	_ = m.wsConn.WriteBinary(pkt)
	m.writeMu.Unlock()
}

func (m *mqttClient) Publish(topic string, payload []byte) error {
	pkt := buildMQTTPublishQoS0(topic, payload)
	m.writeMu.Lock()
	err := m.wsConn.WriteBinary(pkt)
	m.writeMu.Unlock()
	return err
}

func (m *mqttClient) Close() error {
	m.closeOnce.Do(func() {
		close(m.closed)
		m.writeMu.Lock()
		_ = m.wsConn.WriteBinary([]byte{0xE0, 0x00}) // MQTT DISCONNECT
		m.writeMu.Unlock()
		_ = m.wsConn.Close()
	})
	return nil
}

func (m *mqttClient) keepAliveLoop() {
	t := time.NewTicker(22 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.closed:
			return
		case <-t.C:
			m.writeMu.Lock()
			err := m.wsConn.WriteBinary([]byte{0xC0, 0x00}) // MQTT PINGREQ
			m.writeMu.Unlock()
			if err != nil {
				_ = m.Close()
				return
			}
		}
	}
}

func (m *mqttClient) readLoop() {
	defer m.Close()
	for {
		pType, body, err := readMQTTPacket(m.br)
		if err != nil {
			return
		}
		switch pType {
		case 3: // PUBLISH (QoS 0)
			if len(body) < 2 {
				continue
			}
			tLen := int(binary.BigEndian.Uint16(body[0:2]))
			if 2+tLen > len(body) {
				continue
			}
			topic := string(body[2 : 2+tLen])
			payload := body[2+tLen:]

			m.subMu.RLock()
			fn := m.handlers[topic]
			m.subMu.RUnlock()
			if fn != nil {
				cp := make([]byte, len(payload))
				copy(cp, payload)
				fn(cp)
			}
		case 9: // SUBACK
			if len(body) >= 2 {
				id := binary.BigEndian.Uint16(body[0:2])
				m.subMu.Lock()
				ch := m.subAcks[id]
				delete(m.subAcks, id)
				m.subMu.Unlock()
				if ch != nil {
					close(ch)
				}
			}
		case 13: // PINGRESP
		}
	}
}

// MQTTHostListener listens for blinded session requests across one or more free MQTT-WSS brokers.
type MQTTHostListener struct {
	brokers []string
	store   *identity.Store
	lanFn   func() string
	statusF func(string)
	closed  chan struct{}
}

func StartMQTTHostListener(store *identity.Store, brokers []string, lanFn func() string, statusF func(string), outCh chan<- IncomingConn) *MQTTHostListener {
	if len(brokers) == 0 {
		brokers = identity.DefaultMQTTBrokers
	}
	l := &MQTTHostListener{
		brokers: brokers,
		store:   store,
		lanFn:   lanFn,
		statusF: statusF,
		closed:  make(chan struct{}),
	}
	for i, b := range brokers {
		go l.brokerLoop(b, i == 0, outCh)
	}
	return l
}

func (l *MQTTHostListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *MQTTHostListener) brokerLoop(brokerURL string, primary bool, outCh chan<- IncomingConn) {
	backoff := time.Second
	for {
		select {
		case <-l.closed:
			return
		default:
		}

		err := l.runBrokerSession(brokerURL, primary, outCh)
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

func (l *MQTTHostListener) runBrokerSession(brokerURL string, primary bool, outCh chan<- IncomingConn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	mc, err := dialMQTT(ctx, brokerURL)
	cancel()
	if err != nil {
		return err
	}
	defer mc.Close()

	var seenMu sync.Mutex
	seenSessions := make(map[string]time.Time)

	handleInbox := func(raw []byte) {
		h, payload, ok := decodePacket(raw)
		if !ok || h.Type != pktSYN {
			return
		}
		var syn mqttSynPayload
		if jErr := json.Unmarshal(payload, &syn); jErr != nil || syn.C2H == "" || syn.H2C == "" {
			return
		}

		sKey := fmt.Sprintf("%d:%s", h.SessionID, syn.C2H)
		seenMu.Lock()
		if _, dup := seenSessions[sKey]; dup {
			seenMu.Unlock()
			return
		}
		seenSessions[sKey] = time.Now()
		seenMu.Unlock()

		go func() {
			var pConn *PacketStreamConn
			pConn = newPacketStreamConn(
				h.SessionID,
				"mqtt-host",
				"mqtt-client:"+syn.C2H,
				func(pkt []byte) error { return mc.Publish(syn.H2C, pkt) },
				func() { mc.Unsubscribe(syn.C2H) },
			)
			subCtx, subCancel := context.WithTimeout(context.Background(), 8*time.Second)
			sErr := mc.Subscribe(subCtx, syn.C2H, func(p []byte) {
				pConn.FeedPacket(p)
			})
			subCancel()
			if sErr != nil {
				_ = pConn.Close()
				return
			}

			lanCSV := ""
			if l.lanFn != nil {
				lanCSV = l.lanFn()
			}
			ackBody, _ := json.Marshal(mqttSynAckPayload{LAN: lanCSV})
			synAck := encodePacket(packetHdr{
				Type:      pktSYNACK,
				SessionID: h.SessionID,
				Ack:       1,
			}, ackBody)
			if pErr := mc.Publish(syn.H2C, synAck); pErr != nil {
				_ = pConn.Close()
				return
			}

			select {
			case outCh <- IncomingConn{Conn: pConn, Engine: "mqtt-wss"}:
			case <-l.closed:
				_ = pConn.Close()
			}
		}()
	}

	subscribeWindow := func() error {
		slot := time.Now().Unix() / 3600
		ids := []string{identity.NormalizeID(l.store.Config.DeviceID)}
		if l.store.Config.Alias != "" {
			a := identity.NormalizeID(l.store.Config.Alias)
			if a != "" && a != ids[0] {
				ids = append(ids, a)
			}
		}
		for _, id := range ids {
			for _, s := range []int64{slot - 1, slot, slot + 1} {
				topic := blindMQTTInboxTopic(l.store.Config.NetKey, id, s)
				sCtx, sCancel := context.WithTimeout(context.Background(), 8*time.Second)
				sErr := mc.Subscribe(sCtx, topic, handleInbox)
				sCancel()
				if sErr != nil {
					return sErr
				}
			}
		}
		return nil
	}

	if err := subscribeWindow(); err != nil {
		return err
	}
	if primary && l.statusF != nil {
		l.statusF("online")
	}

	refresh := time.NewTicker(20 * time.Minute)
	defer refresh.Stop()

	for {
		select {
		case <-l.closed:
			return nil
		case <-mc.closed:
			return errors.New("broker socket closed")
		case <-refresh.C:
			if err := subscribeWindow(); err != nil {
				return err
			}
		}
	}
}

// DialMQTT connects to a target Device ID over Zero-Signup Binary MQTT-WSS (~118ms RTT).
func DialMQTT(ctx context.Context, brokers []string, netKey, targetID string, allowLANUpgrade bool) (net.Conn, string, error) {
	if len(brokers) == 0 {
		brokers = identity.DefaultMQTTBrokers
	}
	norm := identity.NormalizeID(targetID)
	var lastErr error

	for _, bURL := range brokers {
		c, eng, err := dialSingleMQTTBroker(ctx, bURL, netKey, norm, allowLANUpgrade)
		if err == nil {
			return c, eng, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no MQTT brokers configured")
	}
	return nil, "", lastErr
}

func dialSingleMQTTBroker(ctx context.Context, brokerURL, netKey, normTarget string, allowLANUpgrade bool) (net.Conn, string, error) {
	mc, err := dialMQTT(ctx, brokerURL)
	if err != nil {
		return nil, "", err
	}

	var sidBuf [2]byte
	_, _ = rand.Read(sidBuf[:])
	sid := binary.BigEndian.Uint16(sidBuf[:])
	if sid == 0 {
		sid = 1
	}

	c2hTopic := "rssh1/s/" + randHex(12)
	h2cTopic := "rssh1/s/" + randHex(12)

	synAckCh := make(chan mqttSynAckPayload, 1)
	var streamMu sync.Mutex
	var pConn *PacketStreamConn
	var earlyPackets [][]byte

	subCtx, subCancel := context.WithTimeout(ctx, 8*time.Second)
	err = mc.Subscribe(subCtx, h2cTopic, func(raw []byte) {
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
			earlyPackets = append(earlyPackets, cp)
		}
		streamMu.Unlock()
		if pc != nil {
			pc.FeedPacket(raw)
		}
	})
	subCancel()
	if err != nil {
		_ = mc.Close()
		return nil, "", err
	}

	synBody, _ := json.Marshal(mqttSynPayload{C2H: c2hTopic, H2C: h2cTopic})
	synPkt := encodePacket(packetHdr{
		Type:      pktSYN,
		SessionID: sid,
	}, synBody)

	slot := time.Now().Unix() / 3600
	inboxNow := blindMQTTInboxTopic(netKey, normTarget, slot)

	if err := mc.Publish(inboxNow, synPkt); err != nil {
		_ = mc.Close()
		return nil, "", err
	}

	// Retry SYN once after 1.5s if no immediate response (handles transient packet loss)
	retryTimer := time.NewTimer(1500 * time.Millisecond)
	defer retryTimer.Stop()
	timeoutTimer := time.NewTimer(8 * time.Second)
	defer timeoutTimer.Stop()

	var ackPayload mqttSynAckPayload
	gotAck := false
	for !gotAck {
		select {
		case ackPayload = <-synAckCh:
			gotAck = true
		case <-retryTimer.C:
			_ = mc.Publish(inboxNow, synPkt)
		case <-timeoutTimer.C:
			_ = mc.Close()
			return nil, "", fmt.Errorf("device %s did not respond on MQTT-WSS", identity.FormatID(normTarget))
		case <-ctx.Done():
			_ = mc.Close()
			return nil, "", ctx.Err()
		}
	}

	// Opportunistic <1ms Direct LAN Jump if both peers are on the same local network!
	if allowLANUpgrade && ackPayload.LAN != "" {
		if lanConn, lErr := TryDialEndpoints(ctx, ackPayload.LAN, 200*time.Millisecond); lErr == nil {
			// Politely close unused MQTT session on host
			_ = mc.Publish(c2hTopic, encodePacket(packetHdr{Type: pktFIN, SessionID: sid}, nil))
			_ = mc.Close()
			return lanConn, "lan(mqtt-signaled)", nil
		}
	}

	streamMu.Lock()
	pConn = newPacketStreamConn(
		sid,
		"mqtt-client",
		"mqtt-host:"+normTarget,
		func(pkt []byte) error { return mc.Publish(c2hTopic, pkt) },
		func() { _ = mc.Close() },
	)
	buffered := earlyPackets
	earlyPackets = nil
	streamMu.Unlock()

	for _, pkt := range buffered {
		pConn.FeedPacket(pkt)
	}
	return pConn, "mqtt-wss", nil
}

// blindMQTTInboxTopic computes HMAC-SHA256(netKey, id || hourSlot) so public brokers never see Device IDs.
func blindMQTTInboxTopic(netKey, normID string, hourSlot int64) string {
	mac := hmac.New(sha256.New, []byte(netKey))
	mac.Write([]byte("rssh-mqtt-inbox-v1:"))
	mac.Write([]byte(normID))
	mac.Write([]byte(":"))
	mac.Write([]byte(strconv.FormatInt(hourSlot, 10)))
	sum := mac.Sum(nil)
	return "rssh1/i/" + hex.EncodeToString(sum[:16])
}

// --- MQTT v3.1.1 Wire Encoding Helpers ---

func buildMQTTConnect(clientID, user, pass string, keepAliveSec uint16) []byte {
	var flags byte = 0x02 // Clean Session
	payload := encodeMQTTStr(clientID)
	if user != "" {
		flags |= 0x80
		payload = append(payload, encodeMQTTStr(user)...)
		if pass != "" {
			flags |= 0x40
			payload = append(payload, encodeMQTTStr(pass)...)
		}
	}
	vh := make([]byte, 0, 10)
	vh = append(vh, encodeMQTTStr("MQTT")...)
	vh = append(vh, 0x04, flags, byte(keepAliveSec>>8), byte(keepAliveSec))

	rem := len(vh) + len(payload)
	pkt := make([]byte, 0, 5+rem)
	pkt = append(pkt, 0x10)
	pkt = append(pkt, encodeMQTTVarLen(rem)...)
	pkt = append(pkt, vh...)
	pkt = append(pkt, payload...)
	return pkt
}

func buildMQTTSubscribe(pktID uint16, topic string) []byte {
	body := make([]byte, 2, 2+2+len(topic)+1)
	binary.BigEndian.PutUint16(body[0:2], pktID)
	body = append(body, encodeMQTTStr(topic)...)
	body = append(body, 0x00) // QoS 0

	pkt := make([]byte, 0, 5+len(body))
	pkt = append(pkt, 0x82)
	pkt = append(pkt, encodeMQTTVarLen(len(body))...)
	pkt = append(pkt, body...)
	return pkt
}

func buildMQTTUnsubscribe(pktID uint16, topic string) []byte {
	body := make([]byte, 2, 2+2+len(topic))
	binary.BigEndian.PutUint16(body[0:2], pktID)
	body = append(body, encodeMQTTStr(topic)...)

	pkt := make([]byte, 0, 5+len(body))
	pkt = append(pkt, 0xA2)
	pkt = append(pkt, encodeMQTTVarLen(len(body))...)
	pkt = append(pkt, body...)
	return pkt
}

func buildMQTTPublishQoS0(topic string, payload []byte) []byte {
	tBuf := encodeMQTTStr(topic)
	rem := len(tBuf) + len(payload)
	pkt := make([]byte, 0, 5+rem)
	pkt = append(pkt, 0x30)
	pkt = append(pkt, encodeMQTTVarLen(rem)...)
	pkt = append(pkt, tBuf...)
	pkt = append(pkt, payload...)
	return pkt
}

func encodeMQTTStr(s string) []byte {
	b := make([]byte, 2+len(s))
	binary.BigEndian.PutUint16(b[0:2], uint16(len(s)))
	copy(b[2:], s)
	return b
}

func encodeMQTTVarLen(n int) []byte {
	var out []byte
	for {
		enc := byte(n % 128)
		n /= 128
		if n > 0 {
			enc |= 0x80
		}
		out = append(out, enc)
		if n == 0 {
			break
		}
	}
	return out
}

func readMQTTPacket(br *bufio.Reader) (pktType byte, body []byte, err error) {
	first, err := br.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	pktType = first >> 4

	mul := 1
	remLen := 0
	for i := 0; i < 4; i++ {
		b, rErr := br.ReadByte()
		if rErr != nil {
			return 0, nil, rErr
		}
		remLen += int(b&0x7F) * mul
		if (b & 0x80) == 0 {
			break
		}
		mul *= 128
	}
	if remLen > 8*1024*1024 {
		return 0, nil, errors.New("mqtt packet exceeds 8MB cap")
	}
	body = make([]byte, remLen)
	if remLen > 0 {
		if _, err = io.ReadFull(br, body); err != nil {
			return 0, nil, err
		}
	}
	return pktType, body, nil
}
