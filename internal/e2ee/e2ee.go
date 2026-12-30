package e2ee

import (
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"

	"rssh/internal/identity"
)

const (
	maxFramePayload = 32 * 1024
	clientHelloLen  = 5 + 32 + 32 + 32 + 64 // 165 bytes
	serverHelloLen  = 5 + 32 + 32 + 32 + 64 // 165 bytes
)

var (
	magicClient = [5]byte{'R', 'S', 'S', 'H', 0x01}
	magicServer = [5]byte{'R', 'S', 'S', 'H', 0x02}
)

// Conn wraps an untrusted net.Conn with forward-secret X25519 + Ed25519 + ChaCha20-Poly1305 AEAD framing.
// Relays (Cloudflare, MQTT, Nostr) only ever see opaque random-looking ciphertext.
type Conn struct {
	raw        net.Conn
	PeerPubKey ed25519.PublicKey

	readMu  sync.Mutex
	readAE  cipher.AEAD
	readSeq uint64
	readBuf []byte

	writeMu  sync.Mutex
	writeAE  cipher.AEAD
	writeSeq uint64
}

// HandshakeClient executes Layer-1 E2EE mutual handshake as the dialing SSH client.
func HandshakeClient(raw net.Conn, store *identity.Store, targetID string, netKey string) (*Conn, error) {
	return HandshakeClientTimeout(raw, store, targetID, netKey, 15*time.Second)
}

// HandshakeClientTimeout is HandshakeClient with a custom handshake deadline.
// A shorter timeout is useful when probing speculative connections (e.g. LAN upgrade)
// that must fail fast and fall back to the relayed stream.
func HandshakeClientTimeout(raw net.Conn, store *identity.Store, targetID string, netKey string, timeout time.Duration) (*Conn, error) {
	normTarget := identity.NormalizeID(targetID)
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	_ = raw.SetDeadline(time.Now().Add(timeout))
	defer func() { _ = raw.SetDeadline(time.Time{}) }()

	curve := ecdh.X25519()
	cEphPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	cEphPub := cEphPriv.PublicKey().Bytes()

	// Build ClientHello: Magic(5) | cEphPub(32) | cEdPub(32) | NetMAC(32) | EdSig(64)
	netMAC := computeNetMAC(netKey, "c2h", cEphPub, store.PubKey, []byte(normTarget))
	sigMsg := buildTranscript("RSSH-CLIENT-V1", cEphPub, nil, []byte(normTarget))
	sig := ed25519.Sign(store.PrivKey, sigMsg)

	var hello [clientHelloLen]byte
	copy(hello[0:5], magicClient[:])
	copy(hello[5:37], cEphPub)
	copy(hello[37:69], store.PubKey)
	copy(hello[69:101], netMAC)
	copy(hello[101:165], sig)

	if _, err := writeFull(raw, hello[:]); err != nil {
		return nil, fmt.Errorf("e2ee write client hello: %w", err)
	}

	var sHello [serverHelloLen]byte
	if _, err := io.ReadFull(raw, sHello[:]); err != nil {
		return nil, fmt.Errorf("e2ee read server hello: %w", err)
	}
	if [5]byte(sHello[0:5]) != magicServer {
		return nil, errors.New("e2ee invalid server magic")
	}

	sEphPubBytes := sHello[5:37]
	hEdPub := ed25519.PublicKey(append([]byte(nil), sHello[37:69]...))
	gotMAC := sHello[69:101]
	hSig := sHello[101:165]

	expMAC := computeNetMAC(netKey, "h2c", cEphPub, sEphPubBytes, hEdPub)
	if !hmac.Equal(gotMAC, expMAC) {
		return nil, errors.New("e2ee network key mismatch (check --net-key)")
	}

	hTranscript := buildTranscript("RSSH-HOST-V1", cEphPub, sEphPubBytes, hEdPub)
	if !ed25519.Verify(hEdPub, hTranscript, hSig) {
		return nil, errors.New("e2ee host Ed25519 signature verification failed")
	}

	if err := store.VerifyOrPinDevice(normTarget, hEdPub, true); err != nil {
		return nil, err
	}

	sEphPub, err := curve.NewPublicKey(sEphPubBytes)
	if err != nil {
		return nil, fmt.Errorf("e2ee invalid server X25519 key: %w", err)
	}
	shared, err := cEphPriv.ECDH(sEphPub)
	if err != nil {
		return nil, err
	}

	c2hAE, h2cAE, err := deriveAEADs(shared, cEphPub, sEphPubBytes)
	if err != nil {
		return nil, err
	}

	return &Conn{
		raw:        raw,
		PeerPubKey: hEdPub,
		readAE:     h2cAE,
		writeAE:    c2hAE,
	}, nil
}

// HandshakeHost executes Layer-1 E2EE handshake as the target Host Agent.
func HandshakeHost(raw net.Conn, store *identity.Store, netKey string) (*Conn, error) {
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	defer func() { _ = raw.SetDeadline(time.Time{}) }()

	var cHello [clientHelloLen]byte
	if _, err := io.ReadFull(raw, cHello[:]); err != nil {
		return nil, fmt.Errorf("e2ee read client hello: %w", err)
	}
	if [5]byte(cHello[0:5]) != magicClient {
		return nil, errors.New("e2ee invalid client magic")
	}

	cEphPubBytes := cHello[5:37]
	cEdPub := ed25519.PublicKey(append([]byte(nil), cHello[37:69]...))
	gotMAC := cHello[69:101]
	cSig := cHello[101:165]

	// Accept either numeric DeviceID or configured Alias as target identifier
	validTarget := ""
	candidates := []string{identity.NormalizeID(store.Config.DeviceID)}
	if store.Config.Alias != "" {
		candidates = append(candidates, identity.NormalizeID(store.Config.Alias))
	}
	for _, cand := range candidates {
		exp := computeNetMAC(netKey, "c2h", cEphPubBytes, cEdPub, []byte(cand))
		if hmac.Equal(gotMAC, exp) {
			validTarget = cand
			break
		}
	}
	if validTarget == "" {
		return nil, errors.New("e2ee rejected client: invalid network key or wrong target ID")
	}

	cTranscript := buildTranscript("RSSH-CLIENT-V1", cEphPubBytes, nil, []byte(validTarget))
	if !ed25519.Verify(cEdPub, cTranscript, cSig) {
		return nil, errors.New("e2ee client Ed25519 signature invalid")
	}

	curve := ecdh.X25519()
	sEphPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	sEphPubBytes := sEphPriv.PublicKey().Bytes()

	cEphPub, err := curve.NewPublicKey(cEphPubBytes)
	if err != nil {
		return nil, err
	}
	shared, err := sEphPriv.ECDH(cEphPub)
	if err != nil {
		return nil, err
	}

	sMAC := computeNetMAC(netKey, "h2c", cEphPubBytes, sEphPubBytes, store.PubKey)
	sTranscript := buildTranscript("RSSH-HOST-V1", cEphPubBytes, sEphPubBytes, store.PubKey)
	sSig := ed25519.Sign(store.PrivKey, sTranscript)

	var sHello [serverHelloLen]byte
	copy(sHello[0:5], magicServer[:])
	copy(sHello[5:37], sEphPubBytes)
	copy(sHello[37:69], store.PubKey)
	copy(sHello[69:101], sMAC)
	copy(sHello[101:165], sSig)

	if _, err := writeFull(raw, sHello[:]); err != nil {
		return nil, fmt.Errorf("e2ee write server hello: %w", err)
	}

	c2hAE, h2cAE, err := deriveAEADs(shared, cEphPubBytes, sEphPubBytes)
	if err != nil {
		return nil, err
	}

	return &Conn{
		raw:        raw,
		PeerPubKey: cEdPub,
		readAE:     c2hAE,
		writeAE:    h2cAE,
	}, nil
}

func (c *Conn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.readBuf) > 0 {
		n := copy(p, c.readBuf)
		c.readBuf = c.readBuf[n:]
		return n, nil
	}

	var hdr [2]byte
	if _, err := io.ReadFull(c.raw, hdr[:]); err != nil {
		return 0, err
	}
	ptLen := int(binary.BigEndian.Uint16(hdr[:]))
	ctLen := ptLen + chacha20poly1305.Overhead
	ct := make([]byte, ctLen)
	if _, err := io.ReadFull(c.raw, ct); err != nil {
		return 0, err
	}

	var nonce [chacha20poly1305.NonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:], c.readSeq)
	c.readSeq++

	pt, err := c.readAE.Open(ct[:0], nonce[:], ct, hdr[:])
	if err != nil {
		return 0, fmt.Errorf("e2ee decrypt failed: %w", err)
	}

	n := copy(p, pt)
	if n < len(pt) {
		c.readBuf = append(c.readBuf[:0], pt[n:]...)
	}
	return n, nil
}

func (c *Conn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxFramePayload {
			chunk = p[:maxFramePayload]
		}
		p = p[len(chunk):]

		var hdr [2]byte
		binary.BigEndian.PutUint16(hdr[:], uint16(len(chunk)))

		var nonce [chacha20poly1305.NonceSize]byte
		binary.BigEndian.PutUint64(nonce[4:], c.writeSeq)
		c.writeSeq++

		frame := make([]byte, 2, 2+len(chunk)+chacha20poly1305.Overhead)
		copy(frame[0:2], hdr[:])
		frame = c.writeAE.Seal(frame, nonce[:], chunk, hdr[:])

		if _, err := writeFull(c.raw, frame); err != nil {
			return total, err
		}
		total += len(chunk)
	}
	return total, nil
}

func (c *Conn) Close() error                       { return c.raw.Close() }
func (c *Conn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *Conn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }

func deriveAEADs(shared, cEph, sEph []byte) (c2h cipher.AEAD, h2c cipher.AEAD, err error) {
	salt := make([]byte, 0, len(cEph)+len(sEph))
	salt = append(salt, cEph...)
	salt = append(salt, sEph...)

	r := hkdf.New(sha256.New, shared, salt, []byte("rssh-e2ee-chacha20poly1305-v1"))
	k1 := make([]byte, chacha20poly1305.KeySize)
	k2 := make([]byte, chacha20poly1305.KeySize)
	if _, err = io.ReadFull(r, k1); err != nil {
		return nil, nil, err
	}
	if _, err = io.ReadFull(r, k2); err != nil {
		return nil, nil, err
	}
	c2h, err = chacha20poly1305.New(k1)
	if err != nil {
		return nil, nil, err
	}
	h2c, err = chacha20poly1305.New(k2)
	return c2h, h2c, err
}

func computeNetMAC(netKey, dir string, a, b, c []byte) []byte {
	mac := hmac.New(sha256.New, []byte(netKey))
	mac.Write([]byte(dir))
	mac.Write(a)
	mac.Write(b)
	mac.Write(c)
	return mac.Sum(nil)
}

func buildTranscript(label string, a, b, c []byte) []byte {
	h := sha256.New()
	h.Write([]byte(label))
	h.Write(a)
	if len(b) > 0 {
		h.Write(b)
	}
	h.Write(c)
	return h.Sum(nil)
}

func writeFull(w io.Writer, b []byte) (int, error) {
	total := 0
	for total < len(b) {
		n, err := w.Write(b[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
