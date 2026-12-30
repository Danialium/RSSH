package agent

import (
	"fmt"
	"sync"
	"time"

	"rssh/internal/identity"
	"rssh/internal/sshd"
	"rssh/internal/transport"
)

// Options configures the background RSSH host agent.
type Options struct {
	Transport        string
	PasswordOverride string
	NoAuthWithNetKey bool
	BridgeAddr       string
	ShellOverride    string
	OnLog            func(string)
}

// Agent manages the host transport hub and embedded SSH server lifecycle.
type Agent struct {
	store *identity.Store
	opts  Options

	mu        sync.Mutex
	hub       *transport.HostHub
	running   bool
	startedAt time.Time
}

func New(store *identity.Store, opts Options) *Agent {
	return &Agent{store: store, opts: opts}
}

func (a *Agent) logf(format string, args ...any) {
	if a.opts.OnLog != nil {
		a.opts.OnLog(fmt.Sprintf(format, args...))
	}
}

// Start brings up all configured transport engines and the embedded SSH server.
func (a *Agent) Start() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running {
		return nil
	}
	sshSrv, err := sshd.NewServer(a.store, sshd.Options{
		PasswordOverride: a.opts.PasswordOverride,
		NoAuthWithNetKey: a.opts.NoAuthWithNetKey,
		BridgeAddr:       a.opts.BridgeAddr,
		ShellOverride:    a.opts.ShellOverride,
		OnSessionLog:     a.opts.OnLog,
	})
	if err != nil {
		return err
	}
	hub, err := transport.StartHostHub(a.store, transport.HostOptions{
		Transport: a.opts.Transport,
		LANPort:   a.store.Config.LANPort,
	})
	if err != nil {
		return err
	}
	a.hub = hub
	a.running = true
	a.startedAt = time.Now()
	go a.acceptLoop(hub, sshSrv)
	return nil
}

func (a *Agent) acceptLoop(hub *transport.HostHub, sshSrv *sshd.Server) {
	for {
		encConn, engine, err := hub.AcceptE2EE(func(eng string, hErr error) {
			a.logf("[%s] rejected unauthenticated peer: %v", eng, hErr)
		})
		if err != nil {
			return
		}
		a.logf("[%s] E2EE tunnel established with peer ed25519:%s",
			engine, identity.FingerprintShort(encConn.PeerPubKey))
		go sshSrv.ServeConn(encConn, engine)
	}
}

// Stop shuts down transports and waits for the accept loop to exit.
func (a *Agent) Stop() {
	a.mu.Lock()
	if !a.running {
		a.mu.Unlock()
		return
	}
	hub := a.hub
	a.hub = nil
	a.running = false
	a.mu.Unlock()
	if hub != nil {
		_ = hub.Close()
	}
}

func (a *Agent) Running() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running
}

func (a *Agent) StartedAt() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.startedAt
}

// StatusMap returns live transport statuses, or empty when stopped.
func (a *Agent) StatusMap() map[string]string {
	a.mu.Lock()
	hub := a.hub
	running := a.running
	a.mu.Unlock()
	if !running || hub == nil {
		return map[string]string{}
	}
	return hub.StatusMap()
}
