package transport

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	pktMagic  = 0x52
	pktSYN    = 0x01
	pktSYNACK = 0x02
	pktDATA   = 0x03
	pktACK    = 0x04
	pktPING   = 0x05
	pktFIN    = 0x06

	pktHeaderLen   = 13
	maxPacketChunk = 12 * 1024 // 12 KB chunks pass cleanly through all MQTT/WSS relays
	maxInFlight    = 24        // ~288 KB sliding window
)

type packetHdr struct {
	Type      byte
	Flags     byte
	SessionID uint16
	Seq       uint32
	Ack       uint32
}

func encodePacket(h packetHdr, payload []byte) []byte {
	buf := make([]byte, pktHeaderLen+len(payload))
	buf[0] = pktMagic
	buf[1] = h.Type
	buf[2] = h.Flags
	binary.BigEndian.PutUint16(buf[3:5], h.SessionID)
	binary.BigEndian.PutUint32(buf[5:9], h.Seq)
	binary.BigEndian.PutUint32(buf[9:13], h.Ack)
	copy(buf[pktHeaderLen:], payload)
	return buf
}

func decodePacket(raw []byte) (packetHdr, []byte, bool) {
	if len(raw) < pktHeaderLen || raw[0] != pktMagic {
		return packetHdr{}, nil, false
	}
	h := packetHdr{
		Type:      raw[1],
		Flags:     raw[2],
		SessionID: binary.BigEndian.Uint16(raw[3:5]),
		Seq:       binary.BigEndian.Uint32(raw[5:9]),
		Ack:       binary.BigEndian.Uint32(raw[9:13]),
	}
	return h, raw[pktHeaderLen:], true
}

type sentSegment struct {
	seq      uint32
	payload  []byte
	lastSent time.Time
}

type packetAddr string

func (a packetAddr) Network() string { return "rssh-pkt" }
func (a packetAddr) String() string  { return string(a) }

// PacketStreamConn converts an unreliable/unordered message channel (MQTT-WSS / Nostr-WSS)
// into a reliable, ordered, flow-controlled byte-stream net.Conn.
type PacketStreamConn struct {
	sessionID  uint16
	localAddr  packetAddr
	remoteAddr packetAddr
	sendRaw    func([]byte) error
	onClose    func()

	mu          sync.Mutex
	cond        *sync.Cond
	nextSendSeq uint32
	peerAcked   uint32
	inFlight    []sentSegment

	nextRecvSeq uint32
	oooBuf      map[uint32][]byte
	recvQueue   []byte
	ackDirty    bool

	lastRecv     time.Time
	readDeadline time.Time
	closed       bool
	closeOnce    sync.Once
	doneCh       chan struct{}
}

func newPacketStreamConn(sessionID uint16, local, remote string, sendFn func([]byte) error, onClose func()) *PacketStreamConn {
	c := &PacketStreamConn{
		sessionID:   sessionID,
		localAddr:   packetAddr(local),
		remoteAddr:  packetAddr(remote),
		sendRaw:     sendFn,
		onClose:     onClose,
		nextSendSeq: 1,
		peerAcked:   1,
		nextRecvSeq: 1,
		oooBuf:      make(map[uint32][]byte),
		lastRecv:    time.Now(),
		doneCh:      make(chan struct{}),
	}
	c.cond = sync.NewCond(&c.mu)
	go c.maintenanceLoop()
	return c
}

// FeedPacket processes an incoming raw frame routed to this session.
func (c *PacketStreamConn) FeedPacket(raw []byte) {
	h, payload, ok := decodePacket(raw)
	if !ok || h.SessionID != c.sessionID {
		return
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.lastRecv = time.Now()

	// Process cumulative ACK
	if h.Ack > c.peerAcked {
		c.peerAcked = h.Ack
		keep := c.inFlight[:0]
		for _, seg := range c.inFlight {
			if seg.seq >= h.Ack {
				keep = append(keep, seg)
			}
		}
		c.inFlight = keep
		c.cond.Broadcast()
	}

	switch h.Type {
	case pktDATA:
		if h.Seq == c.nextRecvSeq {
			c.recvQueue = append(c.recvQueue, payload...)
			c.nextRecvSeq++
			for {
				nxt, exists := c.oooBuf[c.nextRecvSeq]
				if !exists {
					break
				}
				delete(c.oooBuf, c.nextRecvSeq)
				c.recvQueue = append(c.recvQueue, nxt...)
				c.nextRecvSeq++
			}
			c.ackDirty = true
			c.cond.Broadcast()
		} else if h.Seq > c.nextRecvSeq && h.Seq-c.nextRecvSeq <= maxInFlight*2 {
			if _, dup := c.oooBuf[h.Seq]; !dup {
				cp := make([]byte, len(payload))
				copy(cp, payload)
				c.oooBuf[h.Seq] = cp
			}
			c.ackDirty = true
		} else if h.Seq < c.nextRecvSeq {
			// Duplicate old packet -> re-send cumulative ACK immediately
			c.ackDirty = true
		}
	case pktPING:
		c.ackDirty = true
	case pktFIN:
		c.closed = true
		c.cond.Broadcast()
		c.mu.Unlock()
		c.Close()
		return
	}

	shouldAck := c.ackDirty
	ackVal := c.nextRecvSeq
	c.ackDirty = false
	c.mu.Unlock()

	if shouldAck {
		_ = c.sendRaw(encodePacket(packetHdr{
			Type:      pktACK,
			SessionID: c.sessionID,
			Ack:       ackVal,
		}, nil))
	}
}

func (c *PacketStreamConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for len(c.recvQueue) == 0 {
		if c.closed {
			return 0, io.EOF
		}
		if !c.readDeadline.IsZero() && !time.Now().Before(c.readDeadline) {
			return 0, errTimeout{}
		}
		c.cond.Wait()
	}

	n := copy(p, c.recvQueue)
	c.recvQueue = c.recvQueue[n:]
	if len(c.recvQueue) == 0 {
		c.recvQueue = nil
	}
	return n, nil
}

func (c *PacketStreamConn) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxPacketChunk {
			chunk = p[:maxPacketChunk]
		}
		p = p[len(chunk):]

		c.mu.Lock()
		for len(c.inFlight) >= maxInFlight && !c.closed {
			c.cond.Wait()
		}
		if c.closed {
			c.mu.Unlock()
			return total, io.ErrClosedPipe
		}
		seq := c.nextSendSeq
		c.nextSendSeq++
		ack := c.nextRecvSeq
		c.ackDirty = false

		cp := make([]byte, len(chunk))
		copy(cp, chunk)
		c.inFlight = append(c.inFlight, sentSegment{
			seq:      seq,
			payload:  cp,
			lastSent: time.Now(),
		})
		c.mu.Unlock()

		pkt := encodePacket(packetHdr{
			Type:      pktDATA,
			SessionID: c.sessionID,
			Seq:       seq,
			Ack:       ack,
		}, cp)
		if err := c.sendRaw(pkt); err != nil {
			return total, err
		}
		total += len(chunk)
	}
	return total, nil
}

func (c *PacketStreamConn) maintenanceLoop() {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	lastPing := time.Now()

	for {
		select {
		case <-c.doneCh:
			return
		case now := <-ticker.C:
			var toResend [][]byte
			var sendPing bool
			var pingAck uint32

			c.mu.Lock()
			if c.closed {
				c.mu.Unlock()
				return
			}
			if !c.readDeadline.IsZero() && !now.Before(c.readDeadline) {
				c.cond.Broadcast()
			}
			if now.Sub(c.lastRecv) > 90*time.Second {
				c.mu.Unlock()
				_ = c.Close()
				return
			}
			for i := range c.inFlight {
				if now.Sub(c.inFlight[i].lastSent) >= 950*time.Millisecond {
					c.inFlight[i].lastSent = now
					pkt := encodePacket(packetHdr{
						Type:      pktDATA,
						SessionID: c.sessionID,
						Seq:       c.inFlight[i].seq,
						Ack:       c.nextRecvSeq,
					}, c.inFlight[i].payload)
					toResend = append(toResend, pkt)
				}
			}
			if len(toResend) == 0 && now.Sub(lastPing) >= 20*time.Second {
				lastPing = now
				sendPing = true
				pingAck = c.nextRecvSeq
			}
			c.mu.Unlock()

			for _, pkt := range toResend {
				_ = c.sendRaw(pkt)
			}
			if sendPing {
				_ = c.sendRaw(encodePacket(packetHdr{
					Type:      pktPING,
					SessionID: c.sessionID,
					Ack:       pingAck,
				}, nil))
			}
		}
	}
}

func (c *PacketStreamConn) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		ack := c.nextRecvSeq
		c.cond.Broadcast()
		c.mu.Unlock()

		close(c.doneCh)
		_ = c.sendRaw(encodePacket(packetHdr{
			Type:      pktFIN,
			SessionID: c.sessionID,
			Ack:       ack,
		}, nil))
		if c.onClose != nil {
			c.onClose()
		}
	})
	return nil
}

func (c *PacketStreamConn) LocalAddr() net.Addr  { return c.localAddr }
func (c *PacketStreamConn) RemoteAddr() net.Addr { return c.remoteAddr }
func (c *PacketStreamConn) SetDeadline(t time.Time) error {
	return c.SetReadDeadline(t)
}
func (c *PacketStreamConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.cond.Broadcast()
	c.mu.Unlock()
	return nil
}
func (c *PacketStreamConn) SetWriteDeadline(t time.Time) error {
	if !t.IsZero() && time.Now().After(t) {
		return errors.New("write deadline exceeded")
	}
	return nil
}

type errTimeout struct{}

func (errTimeout) Error() string   { return "i/o timeout" }
func (errTimeout) Timeout() bool   { return true }
func (errTimeout) Temporary() bool { return true }
