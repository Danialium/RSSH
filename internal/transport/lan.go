package transport

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"rssh/internal/identity"
)

var lanDiscoveryPorts = []int{41822, 41823, 41824}

var lanDiscMagic = [4]byte{'R', 'L', 'A', 'N'}

// LANListener hosts Engine 1: Direct Gigabit LAN TCP socket + HMAC-authenticated UDP LAN discovery.
type LANListener struct {
	tcpLn   net.Listener
	udpConn *net.UDPConn
	port    int
	store   *identity.Store
	closed  chan struct{}
}

func StartLANListener(store *identity.Store, preferredPort int, outCh chan<- IncomingConn) (*LANListener, error) {
	addr := fmt.Sprintf("0.0.0.0:%d", preferredPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil && preferredPort != 0 {
		ln, err = net.Listen("tcp", "0.0.0.0:0")
	}
	if err != nil {
		return nil, err
	}
	tcpPort := ln.Addr().(*net.TCPAddr).Port

	var udpConn *net.UDPConn
	for _, up := range lanDiscoveryPorts {
		uc, uErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: up})
		if uErr == nil {
			udpConn = uc
			break
		}
	}

	l := &LANListener{
		tcpLn:   ln,
		udpConn: udpConn,
		port:    tcpPort,
		store:   store,
		closed:  make(chan struct{}),
	}

	go l.acceptLoop(outCh)
	if udpConn != nil {
		go l.udpResponderLoop()
	}
	return l, nil
}

func (l *LANListener) Port() int { return l.port }

// Endpoints returns comma-separated local IPv4:port candidates for <1ms direct LAN jump.
func (l *LANListener) Endpoints() []string {
	var eps []string
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagLoopback) != 0 {
				continue
			}
			addrs, aErr := iface.Addrs()
			if aErr != nil {
				continue
			}
			for _, a := range addrs {
				var ip net.IP
				switch v := a.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				ip4 := ip.To4()
				if ip4 == nil || ip4.IsLoopback() || ip4[0] == 169 && ip4[1] == 254 {
					continue
				}
				eps = append(eps, net.JoinHostPort(ip4.String(), strconv.Itoa(l.port)))
			}
		}
	}
	// Do not advertise 127.0.0.1: a remote client would dial its OWN loopback
	// (possibly another local service/agent) instead of this host. Same-machine
	// peers discover each other through the UDP loopback probe above.
	return eps
}

func (l *LANListener) acceptLoop(outCh chan<- IncomingConn) {
	for {
		c, err := l.tcpLn.Accept()
		if err != nil {
			select {
			case <-l.closed:
				return
			default:
				continue
			}
		}
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(25 * time.Second)
		}
		select {
		case outCh <- IncomingConn{Conn: c, Engine: "lan"}:
		case <-l.closed:
			_ = c.Close()
			return
		}
	}
}

// UDP Discovery Wire Packet:
// Query: "RLAN" (4) | 0x01 (1) | Nonce (16) | HMAC-SHA256(NetKey, "q" || Nonce || normTargetID) (32) = 53 bytes
// Reply: "RLAN" (4) | 0x02 (1) | Nonce (16) | TCPPort (2 BE) | HMAC-SHA256(NetKey, "r" || Nonce || portBytes) (32) = 55 bytes
func (l *LANListener) udpResponderLoop() {
	buf := make([]byte, 256)
	for {
		n, raddr, err := l.udpConn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-l.closed:
				return
			default:
				continue
			}
		}
		if n != 53 || !bytes.Equal(buf[0:4], lanDiscMagic[:]) || buf[4] != 0x01 {
			continue
		}
		nonce := buf[5:21]
		gotMAC := buf[21:53]

		matched := false
		targets := []string{identity.NormalizeID(l.store.Config.DeviceID)}
		if l.store.Config.Alias != "" {
			targets = append(targets, identity.NormalizeID(l.store.Config.Alias))
		}
		for _, t := range targets {
			exp := lanMAC(l.store.Config.NetKey, "q", nonce, []byte(t))
			if hmac.Equal(gotMAC, exp) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}

		var portBytes [2]byte
		binary.BigEndian.PutUint16(portBytes[:], uint16(l.port))
		respMAC := lanMAC(l.store.Config.NetKey, "r", nonce, portBytes[:])

		var reply [55]byte
		copy(reply[0:4], lanDiscMagic[:])
		reply[4] = 0x02
		copy(reply[5:21], nonce)
		copy(reply[21:23], portBytes[:])
		copy(reply[23:55], respMAC)
		_, _ = l.udpConn.WriteToUDP(reply[:], raddr)
	}
}

func (l *LANListener) Close() error {
	close(l.closed)
	if l.udpConn != nil {
		_ = l.udpConn.Close()
	}
	return l.tcpLn.Close()
}

// DiscoverAndDialLAN broadcasts an HMAC-blinded LAN probe (plus loopback) and dials the responding host in <1ms.
func DiscoverAndDialLAN(ctx context.Context, targetID, netKey string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 300 * time.Millisecond
	}
	norm := identity.NormalizeID(targetID)

	uc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	defer uc.Close()

	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	qMAC := lanMAC(netKey, "q", nonce[:], []byte(norm))

	var pkt [53]byte
	copy(pkt[0:4], lanDiscMagic[:])
	pkt[4] = 0x01
	copy(pkt[5:21], nonce[:])
	copy(pkt[21:53], qMAC)

	bcastIPs := collectBroadcastAddrs()
	for _, ip := range bcastIPs {
		for _, p := range lanDiscoveryPorts {
			_, _ = uc.WriteToUDP(pkt[:], &net.UDPAddr{IP: ip, Port: p})
		}
	}

	_ = uc.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 256)
	for {
		n, raddr, rErr := uc.ReadFromUDP(buf)
		if rErr != nil {
			return nil, rErr
		}
		if n != 55 || !bytes.Equal(buf[0:4], lanDiscMagic[:]) || buf[4] != 0x02 {
			continue
		}
		if !bytes.Equal(buf[5:21], nonce[:]) {
			continue
		}
		portBytes := buf[21:23]
		expMAC := lanMAC(netKey, "r", nonce[:], portBytes)
		if !hmac.Equal(buf[23:55], expMAC) {
			continue
		}
		tcpPort := int(binary.BigEndian.Uint16(portBytes))
		targetAddr := net.JoinHostPort(raddr.IP.String(), strconv.Itoa(tcpPort))
		return dialFastTCP(ctx, targetAddr, timeout)
	}
}

// TryDialEndpoints races TCP connections against a CSV list of candidate IP:Port endpoints (used for LAN upgrade).
func TryDialEndpoints(ctx context.Context, csvEndpoints string, timeout time.Duration) (net.Conn, error) {
	parts := strings.Split(csvEndpoints, ",")
	var candidates []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return nil, errors.New("no direct endpoints")
	}

	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resCh := make(chan net.Conn, len(candidates))
	for _, ep := range candidates {
		go func(addr string) {
			c, err := dialFastTCP(dialCtx, addr, timeout)
			if err == nil {
				resCh <- c
			} else {
				resCh <- nil
			}
		}(ep)
	}

	for range candidates {
		select {
		case c := <-resCh:
			if c != nil {
				cancel()
				// Drain & close any extra winners asynchronously
				go func(rem int) {
					for i := 0; i < rem; i++ {
						if extra := <-resCh; extra != nil {
							_ = extra.Close()
						}
					}
				}(len(candidates) - 1)
				return c, nil
			}
		case <-dialCtx.Done():
			return nil, dialCtx.Err()
		}
	}
	return nil, errors.New("direct endpoint dial failed")
}

// ProbeSTUNPublicEndpoint performs a non-blocking RFC-5389 STUN Binding Request (Google / Cloudflare STUN).
func ProbeSTUNPublicEndpoint(timeout time.Duration) (string, error) {
	servers := []string{"stun.l.google.com:19302", "stun.cloudflare.com:3478"}
	for _, srv := range servers {
		raddr, err := net.ResolveUDPAddr("udp4", srv)
		if err != nil {
			continue
		}
		c, err := net.DialUDP("udp4", nil, raddr)
		if err != nil {
			continue
		}
		_ = c.SetDeadline(time.Now().Add(timeout))
		var req [20]byte
		binary.BigEndian.PutUint16(req[0:2], 0x0001) // Binding Request
		binary.BigEndian.PutUint16(req[2:4], 0x0000)
		binary.BigEndian.PutUint32(req[4:8], 0x2112A442) // Magic Cookie
		_, _ = rand.Read(req[8:20])

		_, err = c.Write(req[:])
		if err != nil {
			_ = c.Close()
			continue
		}
		var resp [512]byte
		n, err := c.Read(resp[:])
		_ = c.Close()
		if err != nil || n < 20 {
			continue
		}
		if ipPort := parseSTUNXorMapped(resp[:n]); ipPort != "" {
			return ipPort, nil
		}
	}
	return "", errors.New("stun UDP unavailable on current network")
}

func parseSTUNXorMapped(pkt []byte) string {
	pos := 20
	for pos+4 <= len(pkt) {
		attrType := binary.BigEndian.Uint16(pkt[pos : pos+2])
		attrLen := int(binary.BigEndian.Uint16(pkt[pos+2 : pos+4]))
		pos += 4
		if pos+attrLen > len(pkt) {
			break
		}
		// 0x0020 = XOR-MAPPED-ADDRESS
		if attrType == 0x0020 && attrLen >= 8 && pkt[pos+1] == 0x01 {
			xPort := binary.BigEndian.Uint16(pkt[pos+2:pos+4]) ^ 0x2112
			ip := net.IPv4(
				pkt[pos+4]^0x21,
				pkt[pos+5]^0x12,
				pkt[pos+6]^0xA4,
				pkt[pos+7]^0x42,
			)
			return net.JoinHostPort(ip.String(), strconv.Itoa(int(xPort)))
		}
		// Attributes are padded to 4-byte boundaries
		pad := (4 - (attrLen % 4)) % 4
		pos += attrLen + pad
	}
	return ""
}

func dialFastTCP(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(25 * time.Second)
	}
	return c, nil
}

func collectBroadcastAddrs() []net.IP {
	seen := map[string]bool{"127.0.0.1": true, "255.255.255.255": true}
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4bcast}

	ifaces, err := net.Interfaces()
	if err != nil {
		return ips
	}
	for _, iface := range ifaces {
		if (iface.Flags&net.FlagUp) == 0 || (iface.Flags&net.FlagBroadcast) == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			mask := ipnet.Mask
			if ip4 == nil || len(mask) != 4 {
				continue
			}
			bcast := net.IPv4(
				ip4[0]|^mask[0],
				ip4[1]|^mask[1],
				ip4[2]|^mask[2],
				ip4[3]|^mask[3],
			)
			if !seen[bcast.String()] {
				seen[bcast.String()] = true
				ips = append(ips, bcast)
			}
		}
	}
	return ips
}

func lanMAC(netKey, tag string, a, b []byte) []byte {
	m := hmac.New(sha256.New, []byte(netKey))
	m.Write([]byte("rssh-lan-v1:"))
	m.Write([]byte(tag))
	m.Write(a)
	m.Write(b)
	return m.Sum(nil)
}
