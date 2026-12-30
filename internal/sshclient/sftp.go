package sshclient

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// SFTP protocol constants (version 3).
const (
	sftpInit     = 1
	sftpVersion  = 2
	sftpOpen     = 3
	sftpClose    = 4
	sftpRead     = 5
	sftpWrite    = 6
	sftpLstat    = 7
	sftpFstat    = 8
	sftpSetstat  = 9
	sftpFsetstat = 10
	sftpOpendir  = 11
	sftpReaddir  = 12
	sftpRemove   = 13
	sftpMkdir    = 14
	sftpRmdir    = 15
	sftpRealpath = 16
	sftpStat     = 17
	sftpRename   = 18
	sftpStatus   = 101
	sftpHandle   = 102
	sftpData     = 103
	sftpName     = 104
	sftpAttrs    = 105

	sftpOK          = 0
	sftpEOF         = 1
	sftpNoSuchFile  = 2
	sftpPermDenied  = 3
	sftpFailure     = 4
	sftpOpUnsupport = 8

	flagRead   = 0x00000001
	flagWrite  = 0x00000002
	flagAppend = 0x00000004
	flagCreat  = 0x00000008
	flagTrunc  = 0x00000010

	attrSize        = 0x00000001
	attrUIDGID      = 0x00000002
	attrPermissions = 0x00000004
	attrAcModTime   = 0x00000008
	attrExtended    = 0x80000000
)

// FileEntry describes one directory entry or stat result.
type FileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path,omitempty"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	Mode    uint32 `json:"mode"`
	ModTime int64  `json:"mtime"`
}

// SFTP is a minimal, dependency-free SFTP v3 client over an SSH client.
type SFTP struct {
	client *ssh.Client
	sess   *ssh.Session
	in     io.WriteCloser
	out    io.Reader
	mu     sync.Mutex
	nextID uint32
}

// NewSFTP opens the sftp subsystem and performs the v3 version handshake.
func NewSFTP(client *ssh.Client) (*SFTP, error) {
	sess, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("sftp session: %w", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("sftp stdin: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("sftp stdout: %w", err)
	}
	if err := sess.RequestSubsystem("sftp"); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("sftp subsystem: %w", err)
	}
	s := &SFTP{client: client, sess: sess, in: stdin, out: stdout, nextID: 1}
	if err := s.init(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *SFTP) Close() error {
	if s.in != nil {
		_ = s.in.Close()
	}
	if s.sess != nil {
		return s.sess.Close()
	}
	return nil
}

func (s *SFTP) init() error {
	// SSH_FXP_INIT has no request ID: uint32 version 3
	var pkt [4]byte
	binary.BigEndian.PutUint32(pkt[:], 3)
	body := append([]byte{sftpInit}, pkt[:]...)
	if err := s.writePacket(body); err != nil {
		return err
	}
	pktType, _, _, err := s.readPacket()
	if err != nil {
		return err
	}
	if pktType != sftpVersion {
		return fmt.Errorf("sftp unexpected init response type %d", pktType)
	}
	return nil
}

func (s *SFTP) writePacket(body []byte) error {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(body)))
	buf := make([]byte, 0, 4+len(body))
	buf = append(buf, hdr[:]...)
	buf = append(buf, body...)
	_, err := s.in.Write(buf)
	return err
}

func (s *SFTP) readPacket() (pktType byte, reqID uint32, body []byte, err error) {
	var lenBuf [4]byte
	if _, err = io.ReadFull(s.out, lenBuf[:]); err != nil {
		return
	}
	n := binary.BigEndian.Uint32(lenBuf[:])
	if n == 0 || n > 8*1024*1024 {
		err = fmt.Errorf("sftp invalid packet length %d", n)
		return
	}
	buf := make([]byte, n)
	if _, err = io.ReadFull(s.out, buf); err != nil {
		return
	}
	pktType = buf[0]
	r := &sfptReader{buf: buf[1:]}
	if pktType != sftpVersion {
		reqID, _ = r.u32()
	}
	body = r.buf
	return
}

func (s *SFTP) request(pktType byte, body []byte) (respType byte, respBody []byte, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	msg := make([]byte, 0, 5+len(body))
	msg = append(msg, pktType)
	msg = binary.BigEndian.AppendUint32(msg, id)
	msg = append(msg, body...)
	if err = s.writePacket(msg); err != nil {
		return
	}
	for {
		var rid uint32
		respType, rid, respBody, err = s.readPacket()
		if err != nil {
			return
		}
		if rid == id {
			return
		}
	}
}

func (s *SFTP) expectStatus(pktType byte, body []byte) error {
	if pktType != sftpStatus {
		return fmt.Errorf("sftp expected status, got type %d", pktType)
	}
	if len(body) < 4 {
		return errors.New("sftp malformed status")
	}
	code := binary.BigEndian.Uint32(body[:4])
	r := &sfptReader{buf: body[4:]}
	msg, _ := r.str()
	lang, _ := r.str()
	_ = lang
	if code == sftpOK {
		return nil
	}
	return &SFTPError{Code: code, Message: msg}
}

// SFTPError is a protocol-level error returned by the remote server.
type SFTPError struct {
	Code    uint32
	Message string
}

func (e *SFTPError) Error() string {
	switch e.Code {
	case sftpNoSuchFile:
		return "no such file or directory"
	case sftpPermDenied:
		return "permission denied"
	case sftpEOF:
		return "end of file"
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("sftp error code %d", e.Code)
}

func (s *SFTP) sendStrReq(pktType byte, path string) (byte, []byte, error) {
	return s.request(pktType, appendSFTPString(nil, path))
}

// RealPath resolves a path (including relative and ~ paths) on the remote side.
func (s *SFTP) RealPath(path string) (string, error) {
	t, body, err := s.sendStrReq(sftpRealpath, path)
	if err != nil {
		return "", err
	}
	if t == sftpStatus {
		return "", s.expectStatus(t, body)
	}
	if t != sftpName {
		return "", fmt.Errorf("sftp realpath unexpected type %d", t)
	}
	r := &sfptReader{buf: body}
	entries, err := parseNames(r)
	if err != nil || len(entries) == 0 {
		if err != nil {
			return "", err
		}
		return "", errors.New("sftp realpath returned no entries")
	}
	// SSH_FXP_NAME in a REALPATH response carries the resolved path in the name field.
	if entries[0].Path != "" {
		return entries[0].Path, nil
	}
	return entries[0].Name, nil
}

// ReadDir lists a remote directory.
func (s *SFTP) ReadDir(path string) ([]FileEntry, error) {
	t, body, err := s.sendStrReq(sftpOpendir, path)
	if err != nil {
		return nil, err
	}
	if t == sftpStatus {
		return nil, s.expectStatus(t, body)
	}
	if t != sftpHandle {
		return nil, fmt.Errorf("sftp opendir unexpected type %d", t)
	}
	r := &sfptReader{buf: body}
	handle, _ := r.bytes()
	if handle == nil {
		return nil, errors.New("sftp opendir missing handle")
	}
	defer s.closeHandle(handle)

	var out []FileEntry
	for {
		t2, b2, err := s.request(sftpReaddir, appendSFTPBytes(nil, handle))
		if err != nil {
			return nil, err
		}
		if t2 == sftpStatus {
			if err := s.expectStatus(t2, b2); err != nil {
				var se *SFTPError
				if errors.As(err, &se) && se.Code == sftpEOF {
					break
				}
				return nil, err
			}
			break
		}
		if t2 != sftpName {
			return nil, fmt.Errorf("sftp readdir unexpected type %d", t2)
		}
		entries, err := parseNames(&sfptReader{buf: b2})
		if err != nil {
			return nil, err
		}
		out = append(out, entries...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Stat returns metadata for a remote path.
func (s *SFTP) Stat(path string) (FileEntry, error) {
	t, body, err := s.sendStrReq(sftpStat, path)
	if err != nil {
		return FileEntry{}, err
	}
	if t == sftpStatus {
		return FileEntry{}, s.expectStatus(t, body)
	}
	if t != sftpAttrs {
		return FileEntry{}, fmt.Errorf("sftp stat unexpected type %d", t)
	}
	return parseAttrs(&sfptReader{buf: body})
}

func (s *SFTP) Mkdir(path string) error {
	t, body, err := s.sendStrReq(sftpMkdir, path)
	if err != nil {
		return err
	}
	return s.expectStatus(t, body)
}

func (s *SFTP) Remove(path string) error {
	t, body, err := s.sendStrReq(sftpRemove, path)
	if err != nil {
		return err
	}
	return s.expectStatus(t, body)
}

func (s *SFTP) Rmdir(path string) error {
	t, body, err := s.sendStrReq(sftpRmdir, path)
	if err != nil {
		return err
	}
	return s.expectStatus(t, body)
}

func (s *SFTP) Rename(oldPath, newPath string) error {
	body := appendSFTPString(nil, oldPath)
	body = appendSFTPString(body, newPath)
	t, resp, err := s.request(sftpRename, body)
	if err != nil {
		return err
	}
	return s.expectStatus(t, resp)
}

func (s *SFTP) openFile(path string, flags uint32) ([]byte, error) {
	body := appendSFTPString(nil, path)
	body = binary.BigEndian.AppendUint32(body, flags)
	body = binary.BigEndian.AppendUint32(body, 0) // empty attrs
	t, resp, err := s.request(sftpOpen, body)
	if err != nil {
		return nil, err
	}
	if t == sftpStatus {
		return nil, s.expectStatus(t, resp)
	}
	if t != sftpHandle {
		return nil, fmt.Errorf("sftp open unexpected type %d", t)
	}
	r := &sfptReader{buf: resp}
	h, _ := r.bytes()
	if h == nil {
		return nil, errors.New("sftp open missing handle")
	}
	return h, nil
}

func (s *SFTP) closeHandle(h []byte) {
	_, _, _ = s.request(sftpClose, appendSFTPBytes(nil, h))
}

// Download streams a remote file to w.
func (s *SFTP) Download(path string, w io.Writer) error {
	h, err := s.openFile(path, flagRead)
	if err != nil {
		return err
	}
	defer s.closeHandle(h)

	const chunk = 64 * 1024
	var offset uint64
	for {
		body := appendSFTPBytes(nil, h)
		body = binary.BigEndian.AppendUint64(body, offset)
		body = binary.BigEndian.AppendUint32(body, chunk)
		t, resp, err := s.request(sftpRead, body)
		if err != nil {
			return err
		}
		if t == sftpStatus {
			serr := s.expectStatus(t, resp)
			var se *SFTPError
			if errors.As(serr, &se) && se.Code == sftpEOF {
				return nil
			}
			return serr
		}
		if t != sftpData {
			return fmt.Errorf("sftp read unexpected type %d", t)
		}
		r := &sfptReader{buf: resp}
		data, _ := r.bytes()
		if len(data) == 0 {
			return nil
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		offset += uint64(len(data))
	}
}

// Upload streams r into a remote file (creating/truncating it).
func (s *SFTP) Upload(path string, r io.Reader) error {
	h, err := s.openFile(path, flagWrite|flagCreat|flagTrunc)
	if err != nil {
		return err
	}
	defer s.closeHandle(h)

	buf := make([]byte, 64*1024)
	var offset uint64
	for {
		n, rErr := r.Read(buf)
		if n > 0 {
			body := appendSFTPBytes(nil, h)
			body = binary.BigEndian.AppendUint64(body, offset)
			body = appendSFTPBytes(body, buf[:n])
			t, resp, err := s.request(sftpWrite, body)
			if err != nil {
				return err
			}
			if err := s.expectStatus(t, resp); err != nil {
				return err
			}
			offset += uint64(n)
		}
		if rErr == io.EOF {
			return nil
		}
		if rErr != nil {
			return rErr
		}
	}
}

// --- wire helpers ---

func appendSFTPString(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	return append(b, s...)
}

func appendSFTPBytes(b, data []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

type sfptReader struct {
	buf []byte
}

func (r *sfptReader) u32() (uint32, bool) {
	if len(r.buf) < 4 {
		return 0, false
	}
	v := binary.BigEndian.Uint32(r.buf[:4])
	r.buf = r.buf[4:]
	return v, true
}

func (r *sfptReader) u64() (uint64, bool) {
	if len(r.buf) < 8 {
		return 0, false
	}
	v := binary.BigEndian.Uint64(r.buf[:8])
	r.buf = r.buf[8:]
	return v, true
}

func (r *sfptReader) bytes() ([]byte, bool) {
	n, ok := r.u32()
	if !ok || uint32(len(r.buf)) < n {
		return nil, false
	}
	out := r.buf[:n]
	r.buf = r.buf[n:]
	return out, true
}

func (r *sfptReader) str() (string, bool) {
	b, ok := r.bytes()
	return string(b), ok
}

func parseNames(r *sfptReader) ([]FileEntry, error) {
	count, ok := r.u32()
	if !ok {
		return nil, errors.New("sftp malformed names")
	}
	out := make([]FileEntry, 0, count)
	for i := uint32(0); i < count; i++ {
		name, ok1 := r.str()
		_, ok2 := r.str() // longname
		if !ok1 || !ok2 {
			return nil, errors.New("sftp malformed name entry")
		}
		attrs, err := parseAttrs(r)
		if err != nil {
			return nil, err
		}
		attrs.Name = name
		out = append(out, attrs)
	}
	return out, nil
}

func parseAttrs(r *sfptReader) (FileEntry, error) {
	flags, ok := r.u32()
	if !ok {
		return FileEntry{}, errors.New("sftp malformed attrs")
	}
	var e FileEntry
	e.Mode = 0644
	if flags&attrSize != 0 {
		v, ok := r.u64()
		if !ok {
			return e, errors.New("sftp malformed size attr")
		}
		e.Size = int64(v)
	}
	if flags&attrUIDGID != 0 {
		if _, ok := r.u32(); !ok {
			return e, errors.New("sftp malformed uid attr")
		}
		if _, ok := r.u32(); !ok {
			return e, errors.New("sftp malformed gid attr")
		}
	}
	if flags&attrPermissions != 0 {
		v, ok := r.u32()
		if !ok {
			return e, errors.New("sftp malformed perms attr")
		}
		e.Mode = v
		e.IsDir = (v & 0170000) == 0040000
	}
	if flags&attrAcModTime != 0 {
		_, _ = r.u32()
		mt, ok := r.u32()
		if !ok {
			return e, errors.New("sftp malformed time attr")
		}
		e.ModTime = int64(mt)
	}
	if flags&attrExtended != 0 {
		n, _ := r.u32()
		for i := uint32(0); i < n; i++ {
			_, _ = r.str()
			_, _ = r.str()
		}
	}
	return e, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var _ = time.Now
