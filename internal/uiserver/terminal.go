package uiserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"rssh/internal/ws"
)

type termControl struct {
	Type    string `json:"type"`
	Message string `json:"message,omitempty"`
	Code    int    `json:"code,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
}

func writeTermControl(w *ws.Conn, msg termControl) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	_ = w.WriteText(string(b))
}

type wsBinaryWriter struct {
	w *ws.Conn
}

func (bw *wsBinaryWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := bw.w.WriteBinary(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true // non-browser client (tests / CLI tools)
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// handleTerminalWS upgrades a browser WebSocket into an interactive SSH PTY session.
// Binary frames carry raw terminal bytes in both directions; text frames carry JSON control messages.
func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	if !tokensEqual(q.Get("token"), s.token) {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !sameOrigin(r) {
		writeErr(w, http.StatusForbidden, "invalid origin")
		return
	}
	ac, err := s.getConn(q.Get("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}

	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	if cols < 20 {
		cols = 100
	}
	if cols > 500 {
		cols = 500
	}
	if rows < 5 {
		rows = 30
	}
	if rows > 300 {
		rows = 300
	}
	startCmd := strings.TrimSpace(q.Get("cmd"))

	sess, err := ac.Client.SSH.NewSession()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "open SSH session: "+err.Error())
		return
	}
	ptyOK := false
	defer func() {
		if !ptyOK {
			_ = sess.Close()
		}
	}()
	if err := sess.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}); err != nil {
		writeErr(w, http.StatusBadGateway, "request PTY: "+err.Error())
		return
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "open SSH stdin: "+err.Error())
		return
	}

	wsConn, err := ws.UpgradeHTTP(w, r)
	if err != nil {
		return
	}
	ptyOK = true
	defer wsConn.Close()
	defer sess.Close()

	pr, pw := io.Pipe()
	sess.Stdout = pw
	sess.Stderr = pw

	if startCmd != "" {
		err = sess.Start(startCmd)
	} else {
		err = sess.Shell()
	}
	if err != nil {
		_ = pw.Close()
		writeTermControl(wsConn, termControl{Type: "error", Message: "start shell: " + err.Error()})
		return
	}
	writeTermControl(wsConn, termControl{Type: "connected"})

	// Wait for the remote process and close the pipe so the output pump sees EOF.
	waitDone := make(chan error, 1)
	go func() {
		wErr := sess.Wait()
		_ = pw.Close()
		waitDone <- wErr
	}()

	// Browser -> SSH input and resize control messages.
	go func() {
		defer sess.Close()
		for {
			op, payload, rErr := wsConn.ReadMessage()
			if rErr != nil {
				return
			}
			switch op {
			case ws.OpBinary:
				if _, wErr := stdin.Write(payload); wErr != nil {
					return
				}
			case ws.OpText:
				var ctrl termControl
				if json.Unmarshal(payload, &ctrl) == nil && ctrl.Type == "resize" {
					if ctrl.Cols > 0 && ctrl.Rows > 0 {
						_ = sess.WindowChange(ctrl.Rows, ctrl.Cols)
					}
				}
			}
		}
	}()

	// SSH output -> browser binary frames.
	_, _ = io.Copy(&wsBinaryWriter{w: wsConn}, pr)

	waitErr := <-waitDone
	code := 0
	msg := ""
	if waitErr != nil {
		var ee *ssh.ExitError
		if errors.As(waitErr, &ee) {
			code = ee.ExitStatus()
		} else {
			code = 1
			msg = waitErr.Error()
		}
	}
	writeTermControl(wsConn, termControl{Type: "exit", Code: code, Message: msg})
	_ = wsConn.Close()
}
