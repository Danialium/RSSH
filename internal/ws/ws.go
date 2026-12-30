package ws

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const (
	OpContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	OpClose        = 0x8
	OpPing         = 0x9
	OpPong         = 0xA
)

// DialOptions configures an outbound RFC-6455 WebSocket connection.
type DialOptions struct {
	Subprotocol string
	Headers     map[string]string
	Timeout     time.Duration
}

// Conn is a lightweight, zero-dependency RFC-6455 WebSocket connection.
type Conn struct {
	netConn  net.Conn
	br       *bufio.Reader
	isClient bool

	readMu      sync.Mutex
	writeMu     sync.Mutex
	writeClosed bool
}

// Dial connects to a ws:// or wss:// endpoint (respecting HTTP_PROXY/HTTPS_PROXY if set).
func Dial(ctx context.Context, rawURL string, opts DialOptions) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	isTLS := strings.EqualFold(u.Scheme, "wss") || strings.EqualFold(u.Scheme, "https")
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if isTLS {
			port = "443"
		} else {
			port = "80"
		}
	}
	targetAddr := net.JoinHostPort(host, port)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rawConn, err := dialTCPWithEnvProxy(dialCtx, rawURL, targetAddr)
	if err != nil {
		return nil, err
	}

	var conn net.Conn = rawConn
	if isTLS {
		tlsConn := tls.Client(rawConn, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
		if deadline, ok := dialCtx.Deadline(); ok {
			_ = tlsConn.SetDeadline(deadline)
		}
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = rawConn.Close()
			return nil, fmt.Errorf("wss tls handshake to %s: %w", host, err)
		}
		_ = tlsConn.SetDeadline(time.Time{})
		conn = tlsConn
	}

	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}

	var req strings.Builder
	fmt.Fprintf(&req, "GET %s HTTP/1.1\r\n", path)
	fmt.Fprintf(&req, "Host: %s\r\n", u.Host)
	req.WriteString("Upgrade: websocket\r\n")
	req.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&req, "Sec-WebSocket-Key: %s\r\n", secKey)
	req.WriteString("Sec-WebSocket-Version: 13\r\n")
	req.WriteString("User-Agent: rssh/1.0\r\n")
	if opts.Subprotocol != "" {
		fmt.Fprintf(&req, "Sec-WebSocket-Protocol: %s\r\n", opts.Subprotocol)
	}
	for k, v := range opts.Headers {
		fmt.Fprintf(&req, "%s: %s\r\n", k, v)
	}
	req.WriteString("\r\n")

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := io.WriteString(conn, req.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}

	br := bufio.NewReaderSize(conn, 64*1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	_ = conn.SetDeadline(time.Time{})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ws read upgrade response: %w", err)
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		_ = conn.Close()
		return nil, fmt.Errorf("ws upgrade rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if resp.Header.Get("Sec-WebSocket-Accept") != computeAcceptKey(secKey) {
		_ = conn.Close()
		return nil, errors.New("ws invalid Sec-WebSocket-Accept")
	}

	return &Conn{
		netConn:  conn,
		br:       br,
		isClient: true,
	}, nil
}

// UpgradeHTTP upgrades an incoming HTTP request to a server-side WebSocket connection.
func UpgradeHTTP(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "Expected WebSocket Upgrade", http.StatusUpgradeRequired)
		return nil, errors.New("not a websocket upgrade")
	}
	secKey := r.Header.Get("Sec-WebSocket-Key")
	if secKey == "" {
		http.Error(w, "Missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("missing Sec-WebSocket-Key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Hijacking unsupported", http.StatusInternalServerError)
		return nil, errors.New("http hijacker unsupported")
	}
	netConn, brw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}

	accept := computeAcceptKey(secKey)
	sub := r.Header.Get("Sec-WebSocket-Protocol")
	var resp strings.Builder
	resp.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	resp.WriteString("Upgrade: websocket\r\n")
	resp.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&resp, "Sec-WebSocket-Accept: %s\r\n", accept)
	if sub != "" {
		parts := strings.Split(sub, ",")
		fmt.Fprintf(&resp, "Sec-WebSocket-Protocol: %s\r\n", strings.TrimSpace(parts[0]))
	}
	resp.WriteString("\r\n")

	if _, err := brw.WriteString(resp.String()); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	if err := brw.Flush(); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	return &Conn{
		netConn:  netConn,
		br:       brw.Reader,
		isClient: false,
	}, nil
}

// ReadMessage reads the next complete Text or Binary message, automatically answering PINGs.
func (c *Conn) ReadMessage() (opcode byte, payload []byte, err error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	var msgBuf []byte
	var msgOp byte

	for {
		fin, op, data, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case OpPing:
			_ = c.WriteFrame(OpPong, data)
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.WriteFrame(OpClose, nil)
			return OpClose, nil, io.EOF
		case OpText, OpBinary:
			msgOp = op
			msgBuf = append(msgBuf, data...)
			if fin {
				return msgOp, msgBuf, nil
			}
		case OpContinuation:
			msgBuf = append(msgBuf, data...)
			if fin {
				return msgOp, msgBuf, nil
			}
		default:
			return 0, nil, fmt.Errorf("ws unsupported opcode %d", op)
		}
	}
}

func (c *Conn) readFrame() (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(c.br, h[:]); err != nil {
		return false, 0, nil, err
	}
	fin = (h[0] & 0x80) != 0
	op = h[0] & 0x0F
	masked := (h[1] & 0x80) != 0
	length := uint64(h[1] & 0x7F)

	switch length {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}

	if length > 16*1024*1024 {
		return false, 0, nil, errors.New("ws frame exceeds 16MB safety cap")
	}

	var maskKey [4]byte
	if masked {
		if _, err = io.ReadFull(c.br, maskKey[:]); err != nil {
			return false, 0, nil, err
		}
	}

	payload = make([]byte, length)
	if length > 0 {
		if _, err = io.ReadFull(c.br, payload); err != nil {
			return false, 0, nil, err
		}
		if masked {
			maskBytes(payload, maskKey)
		}
	}
	return fin, op, payload, nil
}

func (c *Conn) WriteBinary(data []byte) error {
	return c.WriteFrame(OpBinary, data)
}

func (c *Conn) WriteText(text string) error {
	return c.WriteFrame(OpText, []byte(text))
}

func (c *Conn) WriteFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.writeClosed {
		return errors.New("ws: close frame already sent")
	}
	if opcode == OpClose {
		c.writeClosed = true
	}

	length := len(payload)
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|(opcode&0x0F))

	maskBit := byte(0)
	if c.isClient {
		maskBit = 0x80
	}

	switch {
	case length < 126:
		hdr = append(hdr, maskBit|byte(length))
	case length <= 65535:
		hdr = append(hdr, maskBit|126, byte(length>>8), byte(length))
	default:
		hdr = append(hdr, maskBit|127,
			0, 0, 0, 0,
			byte(length>>24), byte(length>>16), byte(length>>8), byte(length))
	}

	if c.isClient {
		var maskKey [4]byte
		_, _ = rand.Read(maskKey[:])
		hdr = append(hdr, maskKey[:]...)
		buf := make([]byte, len(hdr)+length)
		copy(buf, hdr)
		if length > 0 {
			body := buf[len(hdr):]
			copy(body, payload)
			maskBytes(body, maskKey)
		}
		_, err := writeAll(c.netConn, buf)
		return err
	}

	if _, err := writeAll(c.netConn, hdr); err != nil {
		return err
	}
	if length > 0 {
		_, err := writeAll(c.netConn, payload)
		return err
	}
	return nil
}

func (c *Conn) Close() error                       { return c.netConn.Close() }
func (c *Conn) LocalAddr() net.Addr                { return c.netConn.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr               { return c.netConn.RemoteAddr() }
func (c *Conn) SetDeadline(t time.Time) error      { return c.netConn.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.netConn.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.netConn.SetWriteDeadline(t) }

// StreamAdapter adapts a binary WebSocket Conn directly into a standard byte-stream net.Conn.
type StreamAdapter struct {
	*Conn
	readBuf []byte
	rmu     sync.Mutex
}

func NewStreamAdapter(c *Conn) *StreamAdapter {
	return &StreamAdapter{Conn: c}
}

func (s *StreamAdapter) Read(p []byte) (int, error) {
	s.rmu.Lock()
	defer s.rmu.Unlock()

	for len(s.readBuf) == 0 {
		op, data, err := s.Conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		if op == OpBinary || op == OpText {
			s.readBuf = data
		}
	}
	n := copy(p, s.readBuf)
	s.readBuf = s.readBuf[n:]
	return n, nil
}

func (s *StreamAdapter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > 32*1024 {
			chunk = p[:32*1024]
		}
		p = p[len(chunk):]
		if err := s.Conn.WriteBinary(chunk); err != nil {
			return total, err
		}
		total += len(chunk)
	}
	return total, nil
}

func maskBytes(b []byte, key [4]byte) {
	for i := range b {
		b[i] ^= key[i&3]
	}
}

func computeAcceptKey(secKey string) string {
	h := sha1.New()
	h.Write([]byte(secKey))
	h.Write([]byte(wsGUID))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func writeAll(w io.Writer, b []byte) (int, error) {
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

func dialTCPWithEnvProxy(ctx context.Context, rawURL, targetAddr string) (net.Conn, error) {
	reqURL, err := url.Parse(rawURL)
	if err == nil {
		if strings.EqualFold(reqURL.Scheme, "wss") {
			reqURL.Scheme = "https"
		} else if strings.EqualFold(reqURL.Scheme, "ws") {
			reqURL.Scheme = "http"
		}
		proxyURL, pErr := http.ProxyFromEnvironment(&http.Request{URL: reqURL})
		if pErr == nil && proxyURL != nil && (proxyURL.Scheme == "http" || proxyURL.Scheme == "https") {
			pHost := proxyURL.Host
			if proxyURL.Port() == "" {
				if proxyURL.Scheme == "https" {
					pHost = net.JoinHostPort(proxyURL.Hostname(), "443")
				} else {
					pHost = net.JoinHostPort(proxyURL.Hostname(), "80")
				}
			}
			var d net.Dialer
			pConn, dErr := d.DialContext(ctx, "tcp", pHost)
			if dErr == nil {
				connectReq := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetAddr, targetAddr)
				if _, wErr := io.WriteString(pConn, connectReq); wErr == nil {
					br := bufio.NewReader(pConn)
					resp, rErr := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
					if rErr == nil && resp.StatusCode == 200 {
						return pConn, nil
					}
				}
				_ = pConn.Close()
			}
		}
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", targetAddr)
}
