package sshclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"rssh/internal/e2ee"
	"rssh/internal/identity"
	"rssh/internal/transport"
)

// DialOptions selects how a target device is reached.
type DialOptions struct {
	Transport string // auto|lan|cf|mqtt|nostr
	Password  string // target access token (SSH password); optional when keys or --no-auth are used
}

// Client is an authenticated SSH session carried inside an RSSH E2EE tunnel.
type Client struct {
	SSH    *ssh.Client
	E2EE   *e2ee.Conn
	Target string
	Engine string
	PeerFP string

	sftpMu sync.Mutex
	sftp   *SFTP
}

// Dial establishes the E2EE tunnel to targetID and performs the SSH handshake.
func Dial(ctx context.Context, store *identity.Store, targetID string, opts DialOptions) (*Client, error) {
	norm := identity.NormalizeID(targetID)
	enc, engine, err := transport.DialE2EE(ctx, store, norm, transport.DialOptions{Transport: opts.Transport})
	if err != nil {
		return nil, err
	}

	cfg := &ssh.ClientConfig{
		User:            "rssh",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         12 * time.Second,
	}
	if strings.TrimSpace(opts.Password) != "" {
		cfg.Auth = append(cfg.Auth, ssh.Password(opts.Password))
	}
	cfg.Auth = append(cfg.Auth, loadDefaultKeys()...)

	sshConn, chans, reqs, err := ssh.NewClientConn(enc, norm, cfg)
	if err != nil {
		_ = enc.Close()
		return nil, friendlySSHErr(err)
	}
	return &Client{
		SSH:    ssh.NewClient(sshConn, chans, reqs),
		E2EE:   enc,
		Target: norm,
		Engine: engine,
		PeerFP: identity.FingerprintShort(enc.PeerPubKey),
	}, nil
}

func friendlySSHErr(err error) error {
	msg := err.Error()
	if strings.Contains(msg, "unable to authenticate") {
		return errors.New("SSH authentication failed: invalid access token and no authorized public key")
	}
	if strings.Contains(msg, "no auth passed yet") {
		return errors.New("SSH authentication required: enter the target Access Token or add a public key on the target")
	}
	return err
}

func loadDefaultKeys() []ssh.AuthMethod {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var methods []ssh.AuthMethod
	for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
		raw, rErr := os.ReadFile(filepath.Join(home, ".ssh", name))
		if rErr != nil {
			continue
		}
		signer, pErr := ssh.ParsePrivateKey(raw)
		if pErr != nil {
			continue
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	return methods
}

// SFTP returns a lazily initialized SFTP subsystem client over the SSH connection.
func (c *Client) SFTP() (*SFTP, error) {
	c.sftpMu.Lock()
	defer c.sftpMu.Unlock()
	if c.sftp != nil {
		return c.sftp, nil
	}
	s, err := NewSFTP(c.SSH)
	if err != nil {
		return nil, err
	}
	c.sftp = s
	return s, nil
}

func (c *Client) Close() {
	c.sftpMu.Lock()
	if c.sftp != nil {
		_ = c.sftp.Close()
		c.sftp = nil
	}
	c.sftpMu.Unlock()
	if c.SSH != nil {
		_ = c.SSH.Close()
	}
	if c.E2EE != nil {
		_ = c.E2EE.Close()
	}
}

var _ net.Conn = (*e2ee.Conn)(nil)

// WaitSession closes an SSH session and returns a channel that fires when it exits.
func (c *Client) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

const defaultDialTimeout = 30 * time.Second

func DialWithTimeout(store *identity.Store, targetID string, opts DialOptions) (*Client, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultDialTimeout)
	c, err := Dial(ctx, store, targetID, opts)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return c, cancel, nil
}

var _ = fmt.Sprintf
