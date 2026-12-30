package sshclient_test

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"rssh/internal/identity"
	"rssh/internal/sshclient"
	"rssh/internal/sshd"
)

// startTestSSH wires an embedded RSSH SSH server to a standard SSH client over an in-memory pipe.
func startTestSSH(t *testing.T) (*ssh.Client, string) {
	t.Helper()
	store, err := identity.LoadOrInit(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	srv, err := sshd.NewServer(store, sshd.Options{})
	if err != nil {
		t.Fatalf("sshd: %v", err)
	}
	// A real loopback listener is used instead of net.Pipe: both SSH peers write their
	// version banner before reading, which deadlocks on an unbuffered synchronous pipe.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go srv.ServeConn(c, "test")
		}
	}()

	cfg := &ssh.ClientConfig{
		User:            "rssh",
		Auth:            []ssh.AuthMethod{ssh.Password(store.Config.AccessToken)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	raw, err := net.DialTimeout("tcp", ln.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	cc, chans, reqs, err := ssh.NewClientConn(raw, "test", cfg)
	if err != nil {
		_ = raw.Close()
		t.Fatalf("ssh client handshake: %v", err)
	}
	client := ssh.NewClient(cc, chans, reqs)
	t.Cleanup(func() { _ = client.Close() })
	return client, store.Config.AccessToken
}

func TestSFTPRoundTrip(t *testing.T) {
	client, _ := startTestSSH(t)
	sftp, err := sshclient.NewSFTP(client)
	if err != nil {
		t.Fatalf("new sftp: %v", err)
	}
	defer sftp.Close()

	tmp := t.TempDir()
	// Resolve through REALPATH so the same test works against Windows drive paths (/C:/...) and Unix paths.
	root, err := sftp.RealPath(tmp)
	if err != nil {
		t.Fatalf("realpath: %v", err)
	}
	if root == "" {
		t.Fatal("realpath returned empty path")
	}

	entries, err := sftp.ReadDir(root)
	if err != nil {
		t.Fatalf("readdir temp: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty temp dir, got %d entries", len(entries))
	}

	sub := strings.TrimRight(root, "/") + "/sub"
	if err := sftp.Mkdir(sub); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	target := sub + "/hello.txt"
	payload := bytes.Repeat([]byte("rssh-sftp-roundtrip-"), 5000)
	if err := sftp.Upload(target, bytes.NewReader(payload)); err != nil {
		t.Fatalf("upload: %v", err)
	}

	info, err := sftp.Stat(target)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Size != int64(len(payload)) || info.IsDir {
		t.Fatalf("unexpected stat: %+v", info)
	}

	var got bytes.Buffer
	if err := sftp.Download(target, &got); err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("download mismatch: got %d bytes, want %d", got.Len(), len(payload))
	}

	entries, err = sftp.ReadDir(sub)
	if err != nil {
		t.Fatalf("readdir sub: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "hello.txt" || entries[0].IsDir {
		t.Fatalf("unexpected entries: %+v", entries)
	}

	renamed := sub + "/renamed.txt"
	if err := sftp.Rename(target, renamed); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := sftp.Stat(target); err == nil {
		t.Fatal("old path still exists after rename")
	}
	if err := sftp.Remove(renamed); err != nil {
		t.Fatalf("remove file: %v", err)
	}
	if err := sftp.Rmdir(sub); err != nil {
		t.Fatalf("rmdir: %v", err)
	}
}

func TestSFTPLargeDownload(t *testing.T) {
	client, _ := startTestSSH(t)
	sftp, err := sshclient.NewSFTP(client)
	if err != nil {
		t.Fatalf("new sftp: %v", err)
	}
	defer sftp.Close()

	tmp := t.TempDir()
	payload := bytes.Repeat([]byte{0, 1, 2, 3, 250, 251, 252, 253}, 30000) // 240 KB
	local := filepath.Join(tmp, "blob.bin")
	if err := os.WriteFile(local, payload, 0600); err != nil {
		t.Fatal(err)
	}
	root := mustRealPath(t, sftp, tmp)
	// Use a different remote name: uploading over the local source path would truncate it.
	remote := strings.TrimRight(root, "/") + "/uploaded.bin"
	f, err := os.Open(local)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := sftp.Upload(remote, f); err != nil {
		t.Fatalf("upload large: %v", err)
	}
	var got bytes.Buffer
	if err := sftp.Download(remote, &got); err != nil {
		t.Fatalf("download large: %v", err)
	}
	if !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("large binary mismatch: got %d, want %d", got.Len(), len(payload))
	}
}

func mustRealPath(t *testing.T, sftp *sshclient.SFTP, p string) string {
	t.Helper()
	rp, err := sftp.RealPath(p)
	if err != nil {
		t.Fatalf("realpath(%q): %v", p, err)
	}
	return rp
}

var _ = io.EOF
