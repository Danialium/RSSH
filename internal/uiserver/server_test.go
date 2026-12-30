package uiserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"rssh/internal/identity"
	"rssh/internal/sshclient"
	"rssh/internal/sshd"
	"rssh/internal/ws"
)

func newTestServer(t *testing.T, mutate func(*Options)) (*Server, *identity.Store) {
	t.Helper()
	store, err := identity.LoadOrInit(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrInit: %v", err)
	}
	opts := Options{
		Store:   store,
		Version: "test-version",
		Listen:  "127.0.0.1:0",
	}
	if mutate != nil {
		mutate(&opts)
	}
	srv, err := Start(opts)
	if err != nil {
		t.Fatalf("uiserver.Start: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	return srv, store
}

func httpJSON(t *testing.T, method, rawURL, token string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, rawURL, rdr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if token != "" {
		req.Header.Set("X-Rssh-Token", token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http %s %s: %v", method, rawURL, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return res.StatusCode, out
}

func TestUIListenLoopbackOnlyAndSecurityHeaders(t *testing.T) {
	store, err := identity.LoadOrInit(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrInit: %v", err)
	}
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.168.1.10:0"} {
		if srv, startErr := Start(Options{Store: store, Version: "test", Listen: addr}); startErr == nil {
			srv.Shutdown()
			t.Fatalf("Start(%q) succeeded, want loopback-only error", addr)
		}
	}
	srv, err := Start(Options{Store: store, Version: "test", Listen: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Start loopback: %v", err)
	}
	defer srv.Shutdown()
	res, err := http.Get(srv.BaseURL() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = res.Body.Close()
	if res.Header.Get("X-Frame-Options") != "DENY" || res.Header.Get("X-Content-Type-Options") != "nosniff" ||
		res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing security headers: %v", res.Header)
	}
	tok := srv.Token()
	apiRes, err := http.Get(srv.BaseURL() + "/api/state?token=" + tok)
	if err != nil {
		t.Fatalf("GET state: %v", err)
	}
	_ = apiRes.Body.Close()
	if apiRes.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("API Cache-Control = %q, want no-store", apiRes.Header.Get("Cache-Control"))
	}
}

func TestUIStateConfigKeysAndStaticAssets(t *testing.T) {
	loginEnabled := false
	srv, store := newTestServer(t, func(o *Options) {
		o.LaunchAtLogin = func() bool { return loginEnabled }
		o.SetLaunchAtLogin = func(v bool) error { loginEnabled = v; return nil }
	})
	base := srv.BaseURL()
	tok := srv.Token()

	// Auth is required for API routes.
	code, _ := httpJSON(t, "GET", base+"/api/state", "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("state without token: got %d, want 401", code)
	}
	// State-changing requests must not accept the token in the query string.
	code, _ = httpJSON(t, "POST", base+"/api/agent/stop?token="+tok, "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("POST with query token: got %d, want 401", code)
	}
	// Cross-origin browser requests are rejected even with a valid token.
	originReq, err := http.NewRequest("GET", base+"/api/state", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	originReq.Header.Set("X-Rssh-Token", tok)
	originReq.Header.Set("Origin", "http://evil.example")
	originRes, err := http.DefaultClient.Do(originReq)
	if err != nil {
		t.Fatalf("origin request: %v", err)
	}
	_ = originRes.Body.Close()
	if originRes.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin state request: got %d, want 403", originRes.StatusCode)
	}
	code, state := httpJSON(t, "GET", base+"/api/state", tok, nil)
	if code != http.StatusOK {
		t.Fatalf("state: got %d, want 200", code)
	}
	device := state["device"].(map[string]any)
	if device["id"] != store.Config.DeviceID {
		t.Fatalf("state device id = %v, want %s", device["id"], store.Config.DeviceID)
	}
	ui := state["ui"].(map[string]any)
	if ui["version"] != "test-version" || ui["autoStart"] != false || ui["launchAtLogin"] != false {
		t.Fatalf("unexpected ui state: %+v", ui)
	}

	// Config update mutates store and launch-at-login hook.
	code, cfgResp := httpJSON(t, "POST", base+"/api/config", tok, map[string]any{
		"alias":         "lab-01",
		"accessToken":   "tok-abc",
		"netKey":        "cluster-secret",
		"autoStart":     false,
		"launchAtLogin": true,
		"mqttBrokers":   []string{"wss://a.example/mqtt", " ", "wss://b.example/mqtt"},
	})
	if code != http.StatusOK || cfgResp["ok"] != true {
		t.Fatalf("config update: code=%d resp=%v", code, cfgResp)
	}
	if store.Config.Alias != "lab-01" || store.Config.AccessToken != "tok-abc" || store.Config.NetKey != "cluster-secret" {
		t.Fatalf("config not persisted: %+v", store.Config)
	}
	if len(store.Config.MQTTBrokers) != 2 || store.Config.MQTTBrokers[0] != "wss://a.example/mqtt" {
		t.Fatalf("mqtt brokers not cleaned: %+v", store.Config.MQTTBrokers)
	}
	if !loginEnabled {
		t.Fatal("launch-at-login hook was not called")
	}
	_, state = httpJSON(t, "GET", base+"/api/state", tok, nil)
	if state["ui"].(map[string]any)["launchAtLogin"] != true {
		t.Fatalf("ui launchAtLogin not reported: %+v", state["ui"])
	}

	// Authorized keys add/list/remove. Invalid keys are rejected.
	code, _ = httpJSON(t, "POST", base+"/api/keys/add", tok, map[string]any{"key": "not-a-valid-key"})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid key add: got %d, want 400", code)
	}
	sshPub, err := ssh.NewPublicKey(store.PubKey)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	code, _ = httpJSON(t, "POST", base+"/api/keys/add", tok, map[string]any{"key": pubLine})
	if code != http.StatusOK {
		t.Fatalf("keys add: %d", code)
	}
	_, keysResp := httpJSON(t, "GET", base+"/api/keys", tok, nil)
	keys := keysResp["keys"].([]any)
	if len(keys) != 1 || !strings.Contains(keys[0].(string), "ssh-ed25519") {
		t.Fatalf("unexpected keys: %v", keys)
	}
	code, _ = httpJSON(t, "POST", base+"/api/keys/remove", tok, map[string]any{"index": 0})
	if code != http.StatusOK {
		t.Fatalf("keys remove: %d", code)
	}
	_, keysResp = httpJSON(t, "GET", base+"/api/keys", tok, nil)
	if len(keysResp["keys"].([]any)) != 0 {
		t.Fatalf("keys not removed: %v", keysResp["keys"])
	}

	// Embedded static assets are served without authentication (the token gates the APIs).
	for _, path := range []string{"/", "/styles.css", "/app.js", "/i18n.js", "/vendor/xterm.js", "/vendor/addon-fit.js", "/assets/icon.png"} {
		res, err := http.Get(base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("GET %s: status=%d len=%d", path, res.StatusCode, len(body))
		}
	}
}

// startEmbeddedSSH runs an RSSH embedded SSH server on loopback and returns a raw SSH client for tests.
func startEmbeddedSSH(t *testing.T, store *identity.Store) *ssh.Client {
	t.Helper()
	sshSrv, err := sshd.NewServer(store, sshd.Options{})
	if err != nil {
		t.Fatalf("sshd.NewServer: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go sshSrv.ServeConn(c, "test")
		}
	}()
	raw, err := net.DialTimeout("tcp", ln.Addr().String(), 5*time.Second)
	if err != nil {
		_ = ln.Close()
		t.Fatalf("dial: %v", err)
	}
	cfg := &ssh.ClientConfig{
		User:            "rssh",
		Auth:            []ssh.AuthMethod{ssh.Password(store.Config.AccessToken)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	cc, chans, reqs, err := ssh.NewClientConn(raw, "test", cfg)
	if err != nil {
		_ = raw.Close()
		_ = ln.Close()
		t.Fatalf("ssh handshake: %v", err)
	}
	cli := ssh.NewClient(cc, chans, reqs)
	t.Cleanup(func() {
		_ = cli.Close()
		_ = ln.Close()
	})
	return cli
}

func TestSFTPAPIOverSSHConnection(t *testing.T) {
	srv, store := newTestServer(t, nil)
	sshCli := startEmbeddedSSH(t, store)
	srv.mu.Lock()
	srv.conns["conn-sftp"] = &activeConn{
		ID:        "conn-sftp",
		Client:    &sshclient.Client{SSH: sshCli, Target: "123456789", Engine: "lan"},
		CreatedAt: time.Now(),
	}
	srv.mu.Unlock()

	base := srv.BaseURL()
	tok := srv.Token()

	// Resolve the temp dir through the SFTP server itself so the test works with Windows /C:/ paths too.
	tmp := t.TempDir()
	probe, err := sshclient.NewSFTP(sshCli)
	if err != nil {
		t.Fatalf("probe sftp: %v", err)
	}
	root, err := probe.RealPath(tmp)
	_ = probe.Close()
	if err != nil {
		t.Fatalf("realpath temp dir: %v", err)
	}

	code, list := httpJSON(t, "POST", base+"/api/sftp/list", tok, map[string]any{"connId": "conn-sftp", "path": root})
	if code != http.StatusOK {
		t.Fatalf("list: code=%d resp=%v", code, list)
	}
	if list["path"] != root || len(list["entries"].([]any)) != 0 {
		t.Fatalf("unexpected initial listing: %+v", list)
	}

	// Upload raw body.
	uploadURL := base + "/api/sftp/upload?" + url.Values{
		"connId": {"conn-sftp"},
		"dir":    {root},
		"name":   {"hello.txt"},
	}.Encode()
	upReq, _ := http.NewRequest("POST", uploadURL, strings.NewReader("hello ui sftp"))
	upReq.Header.Set("X-Rssh-Token", tok)
	upRes, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	upBody, _ := io.ReadAll(upRes.Body)
	_ = upRes.Body.Close()
	if upRes.StatusCode != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", upRes.StatusCode, upBody)
	}

	// Invalid upload name is rejected.
	badURL := base + "/api/sftp/upload?" + url.Values{"connId": {"conn-sftp"}, "dir": {root}, "name": {"../escape"}}.Encode()
	badReq, _ := http.NewRequest("POST", badURL, strings.NewReader("x"))
	badReq.Header.Set("X-Rssh-Token", tok)
	badRes, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad upload: %v", err)
	}
	_ = badRes.Body.Close()
	if badRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad upload name: got status %d, want 400", badRes.StatusCode)
	}

	_, list = httpJSON(t, "POST", base+"/api/sftp/list", tok, map[string]any{"connId": "conn-sftp", "path": root})
	entries := list["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries after upload: %+v", entries)
	}
	entry := entries[0].(map[string]any)
	if entry["name"] != "hello.txt" || entry["isDir"] != false || entry["size"].(float64) != 13 {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if page, ok := entry["path"].(string); !ok || !strings.HasSuffix(page, "/hello.txt") {
		t.Fatalf("unexpected entry path: %v", entry["path"])
	}

	// Download via query token.
	dlURL := base + "/api/sftp/download?" + url.Values{
		"connId": {"conn-sftp"},
		"path":   {entry["path"].(string)},
		"token":  {tok},
	}.Encode()
	dlRes, err := http.Get(dlURL)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	dlBody, _ := io.ReadAll(dlRes.Body)
	_ = dlRes.Body.Close()
	if dlRes.StatusCode != http.StatusOK || string(dlBody) != "hello ui sftp" {
		t.Fatalf("download status=%d body=%q", dlRes.StatusCode, string(dlBody))
	}
	if !strings.Contains(dlRes.Header.Get("Content-Disposition"), "hello.txt") {
		t.Fatalf("missing content-disposition: %q", dlRes.Header.Get("Content-Disposition"))
	}

	// Mkdir, rename, remove.
	subPath := strings.TrimRight(root, "/") + "/sub"
	code, resp := httpJSON(t, "POST", base+"/api/sftp/mkdir", tok, map[string]any{"connId": "conn-sftp", "path": subPath})
	if code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("mkdir: code=%d resp=%v", code, resp)
	}
	renamedPath := strings.TrimRight(root, "/") + "/renamed.txt"
	code, resp = httpJSON(t, "POST", base+"/api/sftp/rename", tok, map[string]any{
		"connId":  "conn-sftp",
		"oldPath": entry["path"].(string),
		"newPath": renamedPath,
	})
	if code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("rename: code=%d resp=%v", code, resp)
	}
	code, resp = httpJSON(t, "POST", base+"/api/sftp/remove", tok, map[string]any{"connId": "conn-sftp", "path": renamedPath, "isDir": false})
	if code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("remove file: code=%d resp=%v", code, resp)
	}
	code, resp = httpJSON(t, "POST", base+"/api/sftp/remove", tok, map[string]any{"connId": "conn-sftp", "path": subPath, "isDir": true})
	if code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("remove dir: code=%d resp=%v", code, resp)
	}

	// Unknown connection returns 404.
	code, _ = httpJSON(t, "POST", base+"/api/sftp/list", tok, map[string]any{"connId": "missing", "path": "/"})
	if code != http.StatusNotFound {
		t.Fatalf("unknown connection: got %d, want 404", code)
	}
}

func TestTerminalWebSocketExec(t *testing.T) {
	srv, store := newTestServer(t, nil)
	sshCli := startEmbeddedSSH(t, store)
	srv.mu.Lock()
	srv.conns["conn-term"] = &activeConn{
		ID:        "conn-term",
		Client:    &sshclient.Client{SSH: sshCli, Target: "123456789", Engine: "lan"},
		CreatedAt: time.Now(),
	}
	srv.mu.Unlock()

	wsBase := "ws://" + strings.TrimPrefix(srv.BaseURL(), "http://")

	// Unauthorized token must be rejected before the upgrade.
	badURL := wsBase + "/ws/term?token=wrong&id=conn-term"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := ws.Dial(ctx, badURL, ws.DialOptions{Timeout: 3 * time.Second}); err == nil {
		t.Fatal("websocket with wrong token should fail")
	}

	goodURL := wsBase + "/ws/term?" + url.Values{
		"token": {srv.Token()},
		"id":    {"conn-term"},
		"cmd":   {"echo WS_TERM_OK"},
	}.Encode()
	conn, err := ws.Dial(ctx, goodURL, ws.DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(12 * time.Second))

	var out strings.Builder
	sawConnected := false
	sawExit := false
	exitCode := -1
	for {
		op, payload, rErr := conn.ReadMessage()
		if rErr != nil {
			break
		}
		if op == ws.OpBinary {
			out.Write(payload)
			continue
		}
		if op == ws.OpText {
			var ctrl struct {
				Type    string `json:"type"`
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			if jErr := json.Unmarshal(payload, &ctrl); jErr != nil {
				continue
			}
			switch ctrl.Type {
			case "connected":
				sawConnected = true
			case "error":
				t.Fatalf("terminal error: %s", ctrl.Message)
			case "exit":
				sawExit = true
				exitCode = ctrl.Code
			}
			if sawExit {
				break
			}
		}
	}
	if !sawConnected {
		t.Fatal("never received connected control message")
	}
	if !sawExit {
		t.Fatalf("never received exit control message (out=%q)", out.String())
	}
	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0 (out=%q)", exitCode, out.String())
	}
	if !strings.Contains(out.String(), "WS_TERM_OK") {
		t.Fatalf("terminal output missing marker: %q", out.String())
	}
}
