package sshd

import (
	"bytes"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"rssh/internal/identity"
	"rssh/internal/pty"
)

type Options struct {
	PasswordOverride string
	NoAuthWithNetKey bool
	BridgeAddr       string // If non-empty (e.g. "127.0.0.1:22"), pipe raw stream directly to local sshd
	ShellOverride    string
	OnSessionLog     func(msg string)
}

type Server struct {
	store     *identity.Store
	opts      Options
	sshConfig *ssh.ServerConfig
}

func NewServer(store *identity.Store, opts Options) (*Server, error) {
	if opts.NoAuthWithNetKey && (strings.TrimSpace(store.Config.NetKey) == "" || store.Config.NetKey == identity.DefaultNetKey) {
		return nil, fmt.Errorf("--no-auth requires a custom secret --net-key (the default network key is public)")
	}
	signer, err := ssh.NewSignerFromKey(store.PrivKey)
	if err != nil {
		return nil, fmt.Errorf("ssh host key signer: %w", err)
	}

	s := &Server{
		store: store,
		opts:  opts,
	}

	expectedPass := store.Config.AccessToken
	if opts.PasswordOverride != "" {
		expectedPass = opts.PasswordOverride
	}

	cfg := &ssh.ServerConfig{
		NoClientAuth: opts.NoAuthWithNetKey,
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if expectedPass != "" && subtle.ConstantTimeCompare(pass, []byte(expectedPass)) == 1 {
				return &ssh.Permissions{Extensions: map[string]string{"auth": "token"}}, nil
			}
			return nil, fmt.Errorf("invalid access token for %s", c.User())
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, pubKey ssh.PublicKey) (*ssh.Permissions, error) {
			if s.isAuthorizedSSHKey(pubKey) {
				return &ssh.Permissions{Extensions: map[string]string{"auth": "pubkey"}}, nil
			}
			return nil, fmt.Errorf("public key not in authorized_keys")
		},
	}
	cfg.AddHostKey(signer)
	s.sshConfig = cfg
	return s, nil
}

func (s *Server) isAuthorizedSSHKey(candidate ssh.PublicKey) bool {
	candBytes := candidate.Marshal()
	paths := []string{s.store.AuthorizedKeysPath()}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".ssh", "authorized_keys"))
	}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for len(raw) > 0 {
			pub, _, _, rest, pErr := ssh.ParseAuthorizedKey(raw)
			raw = rest
			if pErr != nil {
				continue
			}
			if bytes.Equal(pub.Marshal(), candBytes) {
				return true
			}
		}
	}
	return false
}

// ServeConn handles one incoming E2EE-authenticated connection (either bridging to local sshd or running embedded SSHv2).
func (s *Server) ServeConn(conn net.Conn, engineName string) {
	defer conn.Close()

	if s.opts.BridgeAddr != "" {
		dst, err := net.Dial("tcp", s.opts.BridgeAddr)
		if err != nil {
			s.logf("[%s] bridge dial %s failed: %v", engineName, s.opts.BridgeAddr, err)
			return
		}
		defer dst.Close()
		s.logf("[%s] bridged session -> %s", engineName, s.opts.BridgeAddr)
		pipeBidirectional(conn, dst)
		return
	}

	sshConn, chans, reqs, err := ssh.NewServerConn(conn, s.sshConfig)
	if err != nil {
		s.logf("[%s] ssh auth/handshake closed: %v", engineName, err)
		return
	}
	defer sshConn.Close()
	s.logf("[%s] ssh login user=%q client=%q", engineName, sshConn.User(), string(sshConn.ClientVersion()))

	go s.handleGlobalRequests(sshConn, reqs)

	var wg sync.WaitGroup
	for newCh := range chans {
		switch newCh.ChannelType() {
		case "session":
			wg.Add(1)
			go func(nc ssh.NewChannel) {
				defer wg.Done()
				s.handleSessionChannel(nc)
			}(newCh)
		case "direct-tcpip":
			wg.Add(1)
			go func(nc ssh.NewChannel) {
				defer wg.Done()
				s.handleDirectTCPIP(nc)
			}(newCh)
		default:
			_ = newCh.Reject(ssh.UnknownChannelType, "unsupported channel type: "+newCh.ChannelType())
		}
	}
	wg.Wait()
}

type ptyReqMsg struct {
	Term     string
	Columns  uint32
	Rows     uint32
	WidthPx  uint32
	HeightPx uint32
	Modes    string
}

type winChangeMsg struct {
	Columns  uint32
	Rows     uint32
	WidthPx  uint32
	HeightPx uint32
}

type envReqMsg struct {
	Name  string
	Value string
}

type execReqMsg struct {
	Command string
}

type subsystemReqMsg struct {
	Subsystem string
}

func (s *Server) handleSessionChannel(newCh ssh.NewChannel) {
	ch, requests, err := newCh.Accept()
	if err != nil {
		return
	}
	defer ch.Close()

	homeDir, _ := os.UserHomeDir()
	envMap := make(map[string]string)
	for _, kv := range os.Environ() {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			envMap[kv[:idx]] = kv[idx+1:]
		}
	}

	var wantPTY bool
	var cols, rows uint16 = 80, 24
	var activePTY pty.Session
	var ptyMu sync.Mutex

	buildEnvSlice := func() []string {
		if _, ok := envMap["TERM"]; !ok {
			envMap["TERM"] = "xterm-256color"
		}
		out := make([]string, 0, len(envMap))
		for k, v := range envMap {
			out = append(out, k+"="+v)
		}
		return out
	}

	sendExitStatus := func(code int) {
		var status [4]byte
		binary.BigEndian.PutUint32(status[:], uint32(code))
		_, _ = ch.SendRequest("exit-status", false, status[:])
	}

	for req := range requests {
		switch req.Type {
		case "env":
			var msg envReqMsg
			if ssh.Unmarshal(req.Payload, &msg) == nil && msg.Name != "" {
				envMap[msg.Name] = msg.Value
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			} else if req.WantReply {
				_ = req.Reply(false, nil)
			}

		case "pty-req":
			var msg ptyReqMsg
			if ssh.Unmarshal(req.Payload, &msg) == nil {
				wantPTY = true
				if msg.Term != "" {
					envMap["TERM"] = msg.Term
				}
				if msg.Columns > 0 {
					cols = uint16(msg.Columns)
				}
				if msg.Rows > 0 {
					rows = uint16(msg.Rows)
				}
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			} else if req.WantReply {
				_ = req.Reply(false, nil)
			}

		case "window-change":
			var msg winChangeMsg
			if ssh.Unmarshal(req.Payload, &msg) == nil {
				cols = uint16(msg.Columns)
				rows = uint16(msg.Rows)
				ptyMu.Lock()
				ap := activePTY
				ptyMu.Unlock()
				if ap != nil {
					_ = ap.Resize(cols, rows)
				}
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			}

		case "shell":
			shellCmd := s.opts.ShellOverride
			if wantPTY {
				sess, pErr := pty.Start(shellCmd, cols, rows, buildEnvSlice(), homeDir)
				if pErr != nil {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					_, _ = fmt.Fprintf(ch.Stderr(), "Failed to allocate PTY: %v\r\n", pErr)
					sendExitStatus(1)
					return
				}
				ptyMu.Lock()
				activePTY = sess
				ptyMu.Unlock()
				if req.WantReply {
					_ = req.Reply(true, nil)
				}

				go pumpPTYSession(ch, sess, sendExitStatus)
			} else {
				cmd := pty.ExecShellCommand(pty.DefaultShell())
				if homeDir != "" {
					cmd.Dir = homeDir
				}
				cmd.Env = buildEnvSlice()
				cmd.Stdin = ch
				cmd.Stdout = ch
				cmd.Stderr = ch.Stderr()
				if err := cmd.Start(); err != nil {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					sendExitStatus(1)
					return
				}
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				go func() {
					err := cmd.Wait()
					code := 0
					if err != nil {
						code = 1
					}
					sendExitStatus(code)
					_ = ch.CloseWrite()
					_ = ch.Close()
				}()
			}

		case "exec":
			var msg execReqMsg
			if err := ssh.Unmarshal(req.Payload, &msg); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			// Built-in Cross-Platform SCP handler (`scp -t` / `scp -f`) for Windows & Linux compatibility!
			if isSCPCommand(msg.Command) {
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				go func(cmdLine string) {
					code := handleSCP(ch, cmdLine, homeDir)
					sendExitStatus(code)
					_ = ch.CloseWrite()
					_ = ch.Close()
				}(msg.Command)
				continue
			}

			if wantPTY {
				sess, pErr := pty.Start(msg.Command, cols, rows, buildEnvSlice(), homeDir)
				if pErr != nil {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					sendExitStatus(1)
					return
				}
				ptyMu.Lock()
				activePTY = sess
				ptyMu.Unlock()
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				go pumpPTYSession(ch, sess, sendExitStatus)
			} else {
				cmd := pty.ExecShellCommand(msg.Command)
				if homeDir != "" {
					cmd.Dir = homeDir
				}
				cmd.Env = buildEnvSlice()
				stdinPipe, _ := cmd.StdinPipe()
				stdoutPipe, _ := cmd.StdoutPipe()
				stderrPipe, _ := cmd.StderrPipe()

				if err := cmd.Start(); err != nil {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					_, _ = fmt.Fprintf(ch.Stderr(), "exec error: %v\n", err)
					sendExitStatus(127)
					return
				}
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				go func() {
					go func() {
						_, _ = io.Copy(stdinPipe, ch)
						_ = stdinPipe.Close()
					}()
					var ioWG sync.WaitGroup
					ioWG.Add(2)
					go func() {
						defer ioWG.Done()
						_, _ = io.Copy(ch, stdoutPipe)
					}()
					go func() {
						defer ioWG.Done()
						_, _ = io.Copy(ch.Stderr(), stderrPipe)
					}()
					ioWG.Wait()
					code := 0
					if wErr := cmd.Wait(); wErr != nil {
						code = 1
					}
					sendExitStatus(code)
					_ = ch.CloseWrite()
					_ = ch.Close()
				}()
			}

		case "subsystem":
			var msg subsystemReqMsg
			if ssh.Unmarshal(req.Payload, &msg) == nil && msg.Subsystem == "sftp" {
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				go func() {
					serveSFTP(ch, homeDir)
					sendExitStatus(0)
					_ = ch.CloseWrite()
					_ = ch.Close()
				}()
			} else if req.WantReply {
				_ = req.Reply(false, nil)
			}

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

type directTCPIPMsg struct {
	DestAddr   string
	DestPort   uint32
	OriginAddr string
	OriginPort uint32
}

func (s *Server) handleDirectTCPIP(newCh ssh.NewChannel) {
	var msg directTCPIPMsg
	if err := ssh.Unmarshal(newCh.ExtraData(), &msg); err != nil {
		_ = newCh.Reject(ssh.Prohibited, "invalid direct-tcpip payload")
		return
	}
	target := net.JoinHostPort(msg.DestAddr, strconv.Itoa(int(msg.DestPort)))
	dst, err := net.Dial("tcp", target)
	if err != nil {
		_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := newCh.Accept()
	if err != nil {
		_ = dst.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	defer dst.Close()
	defer ch.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(dst, ch)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(ch, dst)
		_ = ch.CloseWrite()
	}()
	wg.Wait()
}

type tcpipForwardReq struct {
	BindAddr string
	BindPort uint32
}

type forwardedTCPIPMsg struct {
	BindAddr   string
	BindPort   uint32
	OriginAddr string
	OriginPort uint32
}

func (s *Server) handleGlobalRequests(sshConn *ssh.ServerConn, reqs <-chan *ssh.Request) {
	var mu sync.Mutex
	listeners := make(map[string]net.Listener)
	defer func() {
		mu.Lock()
		for _, ln := range listeners {
			_ = ln.Close()
		}
		mu.Unlock()
	}()

	for req := range reqs {
		switch req.Type {
		case "tcpip-forward":
			var msg tcpipForwardReq
			if err := ssh.Unmarshal(req.Payload, &msg); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			bindHost := msg.BindAddr
			if bindHost == "" {
				bindHost = "127.0.0.1"
			}
			ln, err := net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(int(msg.BindPort))))
			if err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			actualPort := uint32(ln.Addr().(*net.TCPAddr).Port)
			key := fmt.Sprintf("%s:%d", msg.BindAddr, actualPort)
			mu.Lock()
			listeners[key] = ln
			mu.Unlock()

			if req.WantReply {
				var resp [4]byte
				binary.BigEndian.PutUint32(resp[:], actualPort)
				_ = req.Reply(true, resp[:])
			}

			go func(l net.Listener, bAddr string, bPort uint32) {
				defer l.Close()
				for {
					c, aErr := l.Accept()
					if aErr != nil {
						return
					}
					rTCP := c.RemoteAddr().(*net.TCPAddr)
					payload := ssh.Marshal(&forwardedTCPIPMsg{
						BindAddr:   bAddr,
						BindPort:   bPort,
						OriginAddr: rTCP.IP.String(),
						OriginPort: uint32(rTCP.Port),
					})
					go func(raw net.Conn) {
						defer raw.Close()
						ch, chReqs, oErr := sshConn.OpenChannel("forwarded-tcpip", payload)
						if oErr != nil {
							return
						}
						go ssh.DiscardRequests(chReqs)
						defer ch.Close()
						var wg sync.WaitGroup
						wg.Add(2)
						go func() {
							defer wg.Done()
							_, _ = io.Copy(ch, raw)
							_ = ch.CloseWrite()
						}()
						go func() {
							defer wg.Done()
							_, _ = io.Copy(raw, ch)
						}()
						wg.Wait()
					}(c)
				}
			}(ln, msg.BindAddr, actualPort)

		case "cancel-tcpip-forward":
			var msg tcpipForwardReq
			if ssh.Unmarshal(req.Payload, &msg) == nil {
				key := fmt.Sprintf("%s:%d", msg.BindAddr, msg.BindPort)
				mu.Lock()
				ln := listeners[key]
				delete(listeners, key)
				mu.Unlock()
				if ln != nil {
					_ = ln.Close()
				}
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			} else if req.WantReply {
				_ = req.Reply(false, nil)
			}

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (s *Server) logf(format string, args ...any) {
	if s.opts.OnSessionLog != nil {
		s.opts.OnSessionLog(fmt.Sprintf(format, args...))
	}
}

func pipeBidirectional(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(b, a)
		_ = b.Close()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		_ = a.Close()
	}()
	wg.Wait()
}

// pumpPTYSession bridges an SSH channel and a native pseudo-terminal until the
// child process exits. ConPTY output pipes can remain open after process exit
// until the pseudo-console is closed, so we drain briefly and then tear down.
func pumpPTYSession(ch ssh.Channel, sess pty.Session, sendExitStatus func(int)) {
	defer sess.Close()
	go func() { _, _ = io.Copy(sess, ch) }()
	copyDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(ch, sess)
		close(copyDone)
	}()
	code := sess.Wait()
	select {
	case <-copyDone:
	case <-time.After(150 * time.Millisecond):
	}
	sendExitStatus(code)
	_ = ch.CloseWrite()
	_ = ch.Close()
}
