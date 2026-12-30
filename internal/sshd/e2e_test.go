package sshd_test

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"rssh/internal/identity"
	"rssh/internal/pty"
	"rssh/internal/sshd"
	"rssh/internal/transport"
)

func TestEndToEndDirectLANAndCFWSSAndPTY(t *testing.T) {
	hostDir := t.TempDir()
	clientDir := t.TempDir()

	hostStore, err := identity.LoadOrInit(hostDir)
	if err != nil {
		t.Fatalf("host LoadOrInit: %v", err)
	}
	clientStore, err := identity.LoadOrInit(clientDir)
	if err != nil {
		t.Fatalf("client LoadOrInit: %v", err)
	}

	// Verify 9-digit deterministic ID formatting
	if len(hostStore.Config.DeviceID) != 9 {
		t.Fatalf("expected 9-digit ID, got %q", hostStore.Config.DeviceID)
	}

	// Start local Cloudflare-compatible WebSocket relay on ephemeral port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	relayAddr := ln.Addr().String()
	_ = ln.Close()

	relayCtx, relayCancel := context.WithCancel(context.Background())
	defer relayCancel()
	go func() {
		_ = transport.ServeRelay(relayCtx, relayAddr, "unit-tok")
	}()
	time.Sleep(120 * time.Millisecond)

	hostStore.Config.NetKey = "test-cluster-secret-key"
	hostStore.Config.CloudflareURL = "ws://" + relayAddr
	hostStore.Config.CloudflareTok = "unit-tok"

	clientStore.Config.NetKey = "test-cluster-secret-key"
	clientStore.Config.CloudflareURL = "ws://" + relayAddr
	clientStore.Config.CloudflareTok = "unit-tok"

	srv, err := sshd.NewServer(hostStore, sshd.Options{})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// Test 1: Engine 1 (Direct LAN Discovery + E2EE + Embedded SSHv2 exec & PTY)
	hubLAN, err := transport.StartHostHub(hostStore, transport.HostOptions{Transport: "lan"})
	if err != nil {
		t.Fatalf("StartHostHub(lan): %v", err)
	}
	defer hubLAN.Close()

	go func() {
		for {
			enc, eng, aErr := hubLAN.AcceptE2EE(nil)
			if aErr != nil {
				return
			}
			go srv.ServeConn(enc, eng)
		}
	}()

	runSSHCheck := func(tpMode string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		encConn, usedEngine, dErr := transport.DialE2EE(ctx, clientStore, identity.FormatID(hostStore.Config.DeviceID), transport.DialOptions{
			Transport: tpMode,
		})
		if dErr != nil {
			t.Fatalf("DialE2EE(%s): %v", tpMode, dErr)
		}
		defer encConn.Close()
		t.Logf("DialE2EE(%s) succeeded via engine=%s", tpMode, usedEngine)

		cConn, chans, reqs, sErr := ssh.NewClientConn(encConn, "rssh-host", &ssh.ClientConfig{
			User:            "rssh",
			Auth:            []ssh.AuthMethod{ssh.Password(hostStore.Config.AccessToken)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			Timeout:         8 * time.Second,
		})
		if sErr != nil {
			t.Fatalf("ssh.NewClientConn(%s): %v", tpMode, sErr)
		}
		sshClient := ssh.NewClient(cConn, chans, reqs)
		defer sshClient.Close()

		sess, err := sshClient.NewSession()
		if err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		out, err := sess.CombinedOutput("echo RSSH_E2E_OK")
		_ = sess.Close()
		if err != nil {
			t.Fatalf("CombinedOutput(%s): %v (out=%s)", tpMode, err, string(out))
		}
		if !strings.Contains(string(out), "RSSH_E2E_OK") {
			t.Fatalf("unexpected exec output: %q", string(out))
		}
	}

	runSSHCheck("lan")

	// Test 2: Engine 2 (Cloudflare WSS Relay with LAN disabled so traffic flows strictly over WebSocket frames)
	hubCF, err := transport.StartHostHub(hostStore, transport.HostOptions{Transport: "cf"})
	if err != nil {
		t.Fatalf("StartHostHub(cf): %v", err)
	}
	defer hubCF.Close()
	go func() {
		for {
			enc, eng, aErr := hubCF.AcceptE2EE(nil)
			if aErr != nil {
				return
			}
			go srv.ServeConn(enc, eng)
		}
	}()
	time.Sleep(200 * time.Millisecond)
	runSSHCheck("cf")

	// Test 3: Native OS PTY / ConPTY interactive allocation smoke test
	pSess, err := pty.Start("", 100, 30, nil, "")
	if err != nil {
		t.Fatalf("pty.Start failed: %v", err)
	}
	defer pSess.Close()

	_ = pSess.Resize(120, 40)
	var ptyBuf bytes.Buffer
	doneRead := make(chan struct{})
	go func() {
		tmp := make([]byte, 1024)
		for {
			n, rErr := pSess.Read(tmp)
			if n > 0 {
				ptyBuf.Write(tmp[:n])
				if strings.Contains(ptyBuf.String(), "PTY_ALIVE_77") {
					select {
					case <-doneRead:
					default:
						close(doneRead)
					}
					return
				}
			}
			if rErr != nil {
				return
			}
		}
	}()
	_, _ = pSess.Write([]byte("echo PTY_ALIVE_77\r\n"))

	select {
	case <-doneRead:
		t.Logf("Native PTY interactive echo verified!")
	case <-time.After(6 * time.Second):
		t.Fatalf("timed out waiting for PTY output; captured so far: %q", ptyBuf.String())
	}
}
