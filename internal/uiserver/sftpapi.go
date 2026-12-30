package uiserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"rssh/internal/sshclient"
)

type sftpConnReq struct {
	ConnID string `json:"connId"`
	Path   string `json:"path"`
}

type sftpRenameReq struct {
	ConnID  string `json:"connId"`
	OldPath string `json:"oldPath"`
	NewPath string `json:"newPath"`
}

type sftpRemoveReq struct {
	ConnID string `json:"connId"`
	Path   string `json:"path"`
	IsDir  bool   `json:"isDir"`
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func (s *Server) sftpFor(connID string) (*sshclient.SFTP, int, error) {
	ac, err := s.getConn(connID)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	client, err := ac.Client.SFTP()
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	return client, 0, nil
}

func sftpErrStatus(err error) int {
	var se *sshclient.SFTPError
	if errors.As(err, &se) {
		switch se.Code {
		case 2: // no such file
			return http.StatusNotFound
		case 3: // permission denied
			return http.StatusForbidden
		default:
			return http.StatusBadRequest
		}
	}
	return http.StatusBadGateway
}

// sftpJoin joins a remote SFTP directory path and an entry name.
func sftpJoin(base, name string) string {
	base = strings.TrimSpace(base)
	if base == "" || base == "/" {
		return "/" + name
	}
	if strings.HasSuffix(base, "/") {
		return base + name
	}
	return base + "/" + name
}

// sftpParent returns the logical parent of an SFTP path, supporting both Unix paths and /C:/ Windows drive paths.
func sftpParent(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "/"
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	// "/C:" is a Windows drive root exposed by the embedded SFTP server.
	if len(p) == 3 && p[0] == '/' && p[2] == ':' {
		return "/"
	}
	idx := strings.LastIndex(p, "/")
	if idx <= 0 {
		return "/"
	}
	parent := p[:idx]
	if len(parent) == 3 && parent[0] == '/' && parent[2] == ':' {
		return parent + "/"
	}
	if parent == "" {
		return "/"
	}
	return parent
}

func sftpBaseName(p string) string {
	p = strings.ReplaceAll(strings.TrimRight(p, "/"), "\\", "/")
	if p == "" {
		return ""
	}
	return path.Base(p)
}

func validRemoteName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return false
	}
	return true
}

func (s *Server) handleSFTPList(w http.ResponseWriter, r *http.Request) {
	var req sftpConnReq
	if !decodeJSONBody(w, r, &req) {
		return
	}
	client, status, err := s.sftpFor(req.ConnID)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	p := strings.TrimSpace(req.Path)
	if p == "" {
		p, err = client.RealPath(".")
		if err != nil {
			writeErr(w, sftpErrStatus(err), "resolve home: "+err.Error())
			return
		}
	}
	entries, err := client.ReadDir(p)
	if err != nil {
		writeErr(w, sftpErrStatus(err), err.Error())
		return
	}
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		if e.Name == "." || e.Name == ".." || e.Name == "" {
			continue
		}
		out = append(out, map[string]any{
			"name":    e.Name,
			"path":    sftpJoin(p, e.Name),
			"isDir":   e.IsDir,
			"size":    e.Size,
			"mode":    e.Mode,
			"modTime": e.ModTime,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"path":    p,
		"parent":  sftpParent(p),
		"entries": out,
	})
}

func (s *Server) handleSFTPDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	client, status, err := s.sftpFor(q.Get("connId"))
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	p := strings.TrimSpace(q.Get("path"))
	if p == "" {
		writeErr(w, http.StatusBadRequest, "path required")
		return
	}
	info, err := client.Stat(p)
	if err != nil {
		writeErr(w, sftpErrStatus(err), err.Error())
		return
	}
	if info.IsDir {
		writeErr(w, http.StatusBadRequest, "cannot download a directory")
		return
	}
	name := sftpBaseName(p)
	if name == "" || name == "." || name == "/" {
		name = "download"
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if disposition == "" {
		disposition = fmt.Sprintf("attachment; filename=%q", strconv.Quote(name))
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := client.Download(p, w); err != nil {
		s.addLog("sftp download failed: " + err.Error())
	}
}

func (s *Server) handleSFTPUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	client, status, err := s.sftpFor(q.Get("connId"))
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	dir := strings.TrimSpace(q.Get("dir"))
	name := q.Get("name")
	if !validRemoteName(name) {
		writeErr(w, http.StatusBadRequest, "invalid file name")
		return
	}
	if dir == "" {
		dir = "/"
	}
	target := sftpJoin(dir, name)
	if err := client.Upload(target, r.Body); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"path": target,
		"name": name,
		"size": r.ContentLength,
	})
}

func (s *Server) handleSFTPMkdir(w http.ResponseWriter, r *http.Request) {
	var req sftpConnReq
	if !decodeJSONBody(w, r, &req) {
		return
	}
	client, status, err := s.sftpFor(req.ConnID)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	p := strings.TrimSpace(req.Path)
	if p == "" {
		writeErr(w, http.StatusBadRequest, "path required")
		return
	}
	if err := client.Mkdir(p); err != nil {
		writeErr(w, sftpErrStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": p})
}

func (s *Server) handleSFTPRemove(w http.ResponseWriter, r *http.Request) {
	var req sftpRemoveReq
	if !decodeJSONBody(w, r, &req) {
		return
	}
	client, status, err := s.sftpFor(req.ConnID)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	p := strings.TrimSpace(req.Path)
	if p == "" || p == "/" {
		writeErr(w, http.StatusBadRequest, "invalid path")
		return
	}
	if req.IsDir {
		if err := client.Rmdir(p); err != nil {
			// Some SFTP servers implement directory removal through SSH_FXP_REMOVE.
			if rErr := client.Remove(p); rErr != nil {
				writeErr(w, sftpErrStatus(err), err.Error())
				return
			}
		}
	} else if err := client.Remove(p); err != nil {
		writeErr(w, sftpErrStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSFTPRename(w http.ResponseWriter, r *http.Request) {
	var req sftpRenameReq
	if !decodeJSONBody(w, r, &req) {
		return
	}
	client, status, err := s.sftpFor(req.ConnID)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	oldPath := strings.TrimSpace(req.OldPath)
	newPath := strings.TrimSpace(req.NewPath)
	if oldPath == "" || newPath == "" {
		writeErr(w, http.StatusBadRequest, "oldPath and newPath required")
		return
	}
	if !validRemoteName(sftpBaseName(newPath)) {
		writeErr(w, http.StatusBadRequest, "invalid target name")
		return
	}
	if err := client.Rename(oldPath, newPath); err != nil {
		writeErr(w, sftpErrStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

var _ = io.EOF
