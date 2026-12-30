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

// HostHub runs all active free transport engines simultaneously for the target Host Agent.
type HostHub struct {
	store   *identity.Store
	rawCh   chan IncomingConn
	lanLn   *LANListener
	cfLn    *CFHostListener
	mqttLn  *MQTTHostListener
	nostrLn *NostrHostListener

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
		store:    store,
		rawCh:    make(chan IncomingConn, 32),
		statuses: make(map[string]string),
		closed:   make(chan struct{}),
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
func (h *HostHub) AcceptE2EE(onAcceptErr func(engine string, err error)) (*e2ee.Conn, string, error) {
	for {
		select {
		case <-h.closed:
			return nil, "", net.ErrClosed
		case inc := <-h.rawCh:
			encConn, err := e2ee.HandshakeHost(inc.Conn, h.store, h.store.Config.NetKey)
			if err != nil {
				_ = inc.Conn.Close()
				if onAcceptErr != nil {
					onAcceptErr(inc.Engine, err)
				}
				continue
			}
			return encConn, inc.Engine, nil
		}
	}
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

// DialE2EE connects to targetID using the selected (or smart-cascaded "auto") transport and completes Layer-1 E2EE handshake.
func DialE2EE(ctx context.Context, store *identity.Store, targetID string, opts DialOptions) (*e2ee.Conn, string, error) {
	mode := strings.ToLower(strings.TrimSpace(opts.Transport))
	if mode == "" {
		mode = "auto"
	}

	wrapE2EE := func(raw net.Conn, eng string) (*e2ee.Conn, string, error) {
		enc, err := e2ee.HandshakeClient(raw, store, targetID, store.Config.NetKey)
		if err != nil {
			_ = raw.Close()
			return nil, "", fmt.Errorf("%s connected but E2EE handshake failed: %w", eng, err)
		}
		return enc, eng, nil
	}

	switch mode {
	case "lan":
		raw, err := DiscoverAndDialLAN(ctx, targetID, store.Config.NetKey, 1500*time.Millisecond)
		if err != nil {
			return nil, "", fmt.Errorf("direct LAN discovery failed: %w", err)
		}
		return wrapE2EE(raw, "lan")

	case "cf":
		raw, eng, err := DialCF(ctx, store.Config.CloudflareURL, store.Config.CloudflareTok, targetID, true)
		if err != nil {
			return nil, "", err
		}
		return wrapE2EE(raw, eng)

	case "mqtt":
		raw, eng, err := DialMQTT(ctx, store.Config.MQTTBrokers, store.Config.NetKey, targetID, true)
		if err != nil {
			return nil, "", err
		}
		return wrapE2EE(raw, eng)

	case "nostr":
		raw, eng, err := DialNostr(ctx, store.Config.NostrRelays, store.Config.NetKey, targetID, true)
		if err != nil {
			return nil, "", err
		}
		return wrapE2EE(raw, eng)

	case "auto":
		var errs []string

		// Priority 1: Fast 280ms Direct LAN / Loopback Discovery (< 1ms RTT, Gigabit throughput)
		if raw, err := DiscoverAndDialLAN(ctx, targetID, store.Config.NetKey, 280*time.Millisecond); err == nil {
			if enc, eng, eErr := wrapE2EE(raw, "lan"); eErr == nil {
				return enc, eng, nil
			} else {
				errs = append(errs, eErr.Error())
			}
		}

		// Priority 2: Private Cloudflare Edge Hibernated WSS (:443, ~104ms RTT) if configured
		if store.Config.CloudflareURL != "" {
			if raw, eng, err := DialCF(ctx, store.Config.CloudflareURL, store.Config.CloudflareTok, targetID, true); err == nil {
				if enc, wEng, eErr := wrapE2EE(raw, eng); eErr == nil {
					return enc, wEng, nil
				} else {
					errs = append(errs, eErr.Error())
				}
			} else {
				errs = append(errs, "cf: "+err.Error())
			}
		}

		// Priority 3a: Zero-Signup Binary MQTT-over-WSS (~118ms RTT)
		if raw, eng, err := DialMQTT(ctx, store.Config.MQTTBrokers, store.Config.NetKey, targetID, true); err == nil {
			if enc, wEng, eErr := wrapE2EE(raw, eng); eErr == nil {
				return enc, wEng, nil
			} else {
				errs = append(errs, eErr.Error())
			}
		} else {
			errs = append(errs, "mqtt: "+err.Error())
		}

		// Priority 3b: Zero-Signup Port-443 Nostr WSS Fallback Pool
		if raw, eng, err := DialNostr(ctx, store.Config.NostrRelays, store.Config.NetKey, targetID, true); err == nil {
			if enc, wEng, eErr := wrapE2EE(raw, eng); eErr == nil {
				return enc, wEng, nil
			} else {
				errs = append(errs, eErr.Error())
			}
		} else {
			errs = append(errs, "nostr: "+err.Error())
		}

		return nil, "", fmt.Errorf("all transports failed for %s (%s)", identity.FormatID(targetID), strings.Join(errs, "; "))

	default:
		return nil, "", fmt.Errorf("unknown transport %q (expected auto|lan|cf|mqtt|nostr)", mode)
	}
}
