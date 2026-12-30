package transport

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"rssh/internal/e2ee"
	"rssh/internal/identity"
)

// IncomingConn carries a raw accepted transport stream and the engine that delivered it.
type IncomingConn struct {
	Conn   net.Conn
	Engine string
}

type acceptedConn struct {
	enc    *e2ee.Conn
	engine string
}

// HostHub runs all active free transport engines simultaneously for the target Host Agent.
type HostHub struct {
	store   *identity.Store
	rawCh   chan IncomingConn
	lanLn   *LANListener
	cfLn    *CFHostListener
	mqttLn  *MQTTHostListener
	nostrLn *NostrHostListener

	acceptedCh   chan acceptedConn
	handshakeSem chan struct{}

	errMu       sync.RWMutex
	onAcceptErr func(engine string, err error)

	statusMu sync.RWMutex
	statuses map[string]string
	closed   chan struct{}
}

type HostOptions struct {
	Transport string // "auto" (all), "lan", "cf", "mqtt", "nostr"
	LANPort   int
}

func StartHostHub(store *identity.Store, opts HostOptions) (*HostHub, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Transport))
	if mode == "" {
		mode = "auto"
	}

	h := &HostHub{
		store:        store,
		rawCh:        make(chan IncomingConn, 32),
		acceptedCh:   make(chan acceptedConn, 8),
		handshakeSem: make(chan struct{}, 64),
		statuses:     make(map[string]string),
		closed:       make(chan struct{}),
	}

	setStatus := func(engine, st string) {
		h.statusMu.Lock()
		h.statuses[engine] = st
		h.statusMu.Unlock()
	}

	// Engine 1: Direct Gigabit LAN TCP + UDP Broadcast Discovery
	if mode == "auto" || mode == "lan" {
		lanLn, err := StartLANListener(store, opts.LANPort, h.rawCh)
		if err != nil {
			if mode == "lan" {
				return nil, err
			}
			setStatus("LAN", "err: "+err.Error())
		} else {
			h.lanLn = lanLn
			setStatus("LAN", fmt.Sprintf("online (:%d)", lanLn.Port()))
		}
		// Opportunistic non-blocking STUN telemetry probe in background
		go func() {
			if pub, sErr := ProbeSTUNPublicEndpoint(1500 * time.Millisecond); sErr == nil {
				setStatus("STUN-P2P", "open ("+pub+")")
			}
		}()
	}

	lanCSVFn := func() string {
		if h.lanLn == nil {
			return ""
		}
		return strings.Join(h.lanLn.Endpoints(), ",")
	}

	// Engine 2: Cloudflare Edge Workers + Durable Objects Hibernated WSS (:443)
	if (mode == "auto" && store.Config.CloudflareURL != "") || mode == "cf" {
		if store.Config.CloudflareURL == "" {
			return nil, fmt.Errorf("--cf-url required when --transport=cf")
		}
		setStatus("CF-WSS", "connecting...")
		h.cfLn = StartCFHostListener(
			store,
			store.Config.CloudflareURL,
			store.Config.CloudflareTok,
			lanCSVFn,
			func(st string) { setStatus("CF-WSS", st) },
			h.rawCh,
		)
	}

	// Engine 3a: Zero-Signup Binary MQTT-over-WSS (~118ms)
	if mode == "auto" || mode == "mqtt" {
		setStatus("MQTT-WSS", "connecting...")
		h.mqttLn = StartMQTTHostListener(
			store,
			store.Config.MQTTBrokers,
			lanCSVFn,
			func(st string) { setStatus("MQTT-WSS", st) },
			h.rawCh,
		)
	}

	// Engine 3b: Zero-Signup Port-443 Nostr WSS Fallback Pool
	if mode == "auto" || mode == "nostr" {
		setStatus("NOSTR-443", "connecting...")
		h.nostrLn = StartNostrHostListener(
			store,
			store.Config.NostrRelays,
			lanCSVFn,
			func(st string) { setStatus("NOSTR-443", st) },
			h.rawCh,
		)
	}

	return h, nil
}

// AcceptE2EE waits for the next incoming transport connection and upgrades it to Layer-1 ChaCha20-Poly1305 E2EE.
// Handshakes run concurrently so a slow/abandoned connection (for example a pre-empted
// relay stream during LAN upgrade) cannot block other incoming peers.
func (h *HostHub) AcceptE2EE(onAcceptErr func(engine string, err error)) (*e2ee.Conn, string, error) {
	h.errMu.Lock()
	h.onAcceptErr = onAcceptErr
	h.errMu.Unlock()

	for {
		select {
		case <-h.closed:
			return nil, "", net.ErrClosed
		case inc := <-h.rawCh:
			h.startHandshake(inc)
		case res := <-h.acceptedCh:
			return res.enc, res.engine, nil
		}
	}
}

func (h *HostHub) startHandshake(inc IncomingConn) {
	select {
	case h.handshakeSem <- struct{}{}:
	default:
		_ = inc.Conn.Close()
		return
	}
	go func() {
		defer func() { <-h.handshakeSem }()
		encConn, err := e2ee.HandshakeHost(inc.Conn, h.store, h.store.Config.NetKey)
		if err != nil {
			_ = inc.Conn.Close()
			h.errMu.RLock()
			cb := h.onAcceptErr
			h.errMu.RUnlock()
			if cb != nil {
				cb(inc.Engine, err)
			}
			return
		}
		select {
		case h.acceptedCh <- acceptedConn{enc: encConn, engine: inc.Engine}:
		case <-h.closed:
			_ = encConn.Close()
		}
	}()
}

func (h *HostHub) StatusSummary() string {
	h.statusMu.RLock()
	defer h.statusMu.RUnlock()
	order := []string{"LAN", "STUN-P2P", "CF-WSS", "MQTT-WSS", "NOSTR-443"}
	var parts []string
	for _, k := range order {
		if v, ok := h.statuses[k]; ok {
			parts = append(parts, fmt.Sprintf("%s: %s", k, v))
		}
	}
	return strings.Join(parts, " | ")
}

// StatusMap returns a copy of the live per-engine transport statuses.
func (h *HostHub) StatusMap() map[string]string {
	h.statusMu.RLock()
	defer h.statusMu.RUnlock()
	out := make(map[string]string, len(h.statuses))
	for k, v := range h.statuses {
		out[k] = v
	}
	return out
}

func (h *HostHub) Close() error {
	select {
	case <-h.closed:
	default:
		close(h.closed)
	}
	if h.lanLn != nil {
		_ = h.lanLn.Close()
	}
	if h.cfLn != nil {
		_ = h.cfLn.Close()
	}
	if h.mqttLn != nil {
		_ = h.mqttLn.Close()
	}
	if h.nostrLn != nil {
		_ = h.nostrLn.Close()
	}
	return nil
}

type DialOptions struct {
	Transport string // "auto", "lan", "cf", "mqtt", "nostr"
}

func wrapE2EE(raw net.Conn, eng string, timeout time.Duration, store *identity.Store, targetID string) (*e2ee.Conn, string, error) {
	enc, err := e2ee.HandshakeClientTimeout(raw, store, targetID, store.Config.NetKey, timeout)
	if err != nil {
		_ = raw.Close()
		return nil, "", fmt.Errorf("%s connected but E2EE handshake failed: %w", eng, err)
	}
	return enc, eng, nil
}

// finishRelayedDial validates a speculative direct LAN connection end-to-end with the
// full E2EE handshake. If that probe fails, it falls back to the already-established
// relayed stream instead of throwing away a working transport.
func finishRelayedDial(ctx context.Context, relay net.Conn, relayEng, relayLAN, lanEng string, store *identity.Store, targetID string) (*e2ee.Conn, string, error) {
	var lanErr error
	if relayLAN != "" {
		if lanConn, lErr := TryDialEndpoints(ctx, relayLAN, 250*time.Millisecond); lErr == nil {
			enc, eng, hErr := wrapE2EE(lanConn, lanEng, 3*time.Second, store, targetID)
			if hErr == nil {
				_ = relay.Close() // politely tear down the now-unused relayed session
				return enc, eng, nil
			}
			lanErr = hErr
		}
	}
	enc, eng, hErr := wrapE2EE(relay, relayEng, 15*time.Second, store, targetID)
	if hErr == nil {
		return enc, eng, nil
	}
	if lanErr != nil {
		return nil, "", fmt.Errorf("%s; relay fallback failed: %w", lanErr, hErr)
	}
	return nil, "", hErr
}

// DialE2EE connects to targetID using the selected (or smart-cascaded "auto") transport and completes Layer-1 E2EE handshake.
func DialE2EE(ctx context.Context, store *identity.Store, targetID string, opts DialOptions) (*e2ee.Conn, string, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Transport))
	if mode == "" {
		mode = "auto"
	}

	switch mode {
	case "lan":
		raw, err := DiscoverAndDialLAN(ctx, targetID, store.Config.NetKey, 1500*time.Millisecond)
		if err != nil {
			return nil, "", fmt.Errorf("direct LAN discovery failed: %w", err)
		}
		return wrapE2EE(raw, "lan", 15*time.Second, store, targetID)

	case "cf":
		raw, eng, lanCSV, err := DialCF(ctx, store.Config.CloudflareURL, store.Config.CloudflareTok, targetID)
		if err != nil {
			return nil, "", err
		}
		return finishRelayedDial(ctx, raw, eng, lanCSV, "lan(cf-signaled)", store, targetID)

	case "mqtt":
		raw, eng, lanCSV, err := DialMQTT(ctx, store.Config.MQTTBrokers, store.Config.NetKey, targetID)
		if err != nil {
			return nil, "", err
		}
		return finishRelayedDial(ctx, raw, eng, lanCSV, "lan(mqtt-signaled)", store, targetID)

	case "nostr":
		raw, eng, lanCSV, err := DialNostr(ctx, store.Config.NostrRelays, store.Config.NetKey, targetID)
		if err != nil {
			return nil, "", err
		}
		return finishRelayedDial(ctx, raw, eng, lanCSV, "lan(nostr-signaled)", store, targetID)

	case "auto":
		var errs []string

		// Priority 1: Fast 280ms Direct LAN / Loopback Discovery (< 1ms RTT, Gigabit throughput)
		if raw, err := DiscoverAndDialLAN(ctx, targetID, store.Config.NetKey, 280*time.Millisecond); err == nil {
			if enc, eng, eErr := wrapE2EE(raw, "lan", 6*time.Second, store, targetID); eErr == nil {
				return enc, eng, nil
			} else {
				errs = append(errs, eErr.Error())
			}
		}

		// Priority 2: Private Cloudflare Edge Hibernated WSS (:443, ~104ms RTT) if configured
		if store.Config.CloudflareURL != "" {
			raw, eng, lanCSV, err := DialCF(ctx, store.Config.CloudflareURL, store.Config.CloudflareTok, targetID)
			if err != nil {
				errs = append(errs, "cf: "+err.Error())
			} else if enc, wEng, eErr := finishRelayedDial(ctx, raw, eng, lanCSV, "lan(cf-signaled)", store, targetID); eErr == nil {
				return enc, wEng, nil
			} else {
				errs = append(errs, eErr.Error())
			}
		}

		// Priority 3a: Zero-Signup Binary MQTT-over-WSS (~118ms RTT)
		raw, eng, lanCSV, err := DialMQTT(ctx, store.Config.MQTTBrokers, store.Config.NetKey, targetID)
		if err != nil {
			errs = append(errs, "mqtt: "+err.Error())
		} else if enc, wEng, eErr := finishRelayedDial(ctx, raw, eng, lanCSV, "lan(mqtt-signaled)", store, targetID); eErr == nil {
			return enc, wEng, nil
		} else {
			errs = append(errs, eErr.Error())
		}

		// Priority 3b: Zero-Signup Port-443 Nostr WSS Fallback Pool
		raw, eng, lanCSV, err = DialNostr(ctx, store.Config.NostrRelays, store.Config.NetKey, targetID)
		if err != nil {
			errs = append(errs, "nostr: "+err.Error())
		} else if enc, wEng, eErr := finishRelayedDial(ctx, raw, eng, lanCSV, "lan(nostr-signaled)", store, targetID); eErr == nil {
			return enc, wEng, nil
		} else {
			errs = append(errs, eErr.Error())
		}

		return nil, "", fmt.Errorf("all transports failed for %s (%s)", identity.FormatID(targetID), strings.Join(errs, "; "))

	default:
		return nil, "", fmt.Errorf("unknown transport %q (expected auto|lan|cf|mqtt|nostr)", mode)
	}
}
