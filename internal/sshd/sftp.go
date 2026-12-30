package sshd

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
)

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

	sftpStatus = 101
	sftpHandle = 102
	sftpData   = 103
	sftpName   = 104
	sftpAttrs  = 105

	sftpOK          = 0
	sftpEOF         = 1
	sftpNoSuchFile  = 2
	sftpPermDenied  = 3
	sftpFailure     = 4
	sftpOpUnsupport = 8

	sftpFlagRead   = 0x00000001
	sftpFlagWrite  = 0x00000002
	sftpFlagAppend = 0x00000004
	sftpFlagCreat  = 0x00000008
	sftpFlagTrunc  = 0x00000010
	sftpFlagExcl   = 0x00000020

	attrSize        = 0x00000001
	attrPermissions = 0x00000004
	attrAcModTime   = 0x00000008
)

type dirState struct {
	entries []os.DirEntry
	dirPath string
	pos     int
}

// serveSFTP implements a clean, zero-dependency SFTP v3 server subsystem for OpenSSH 9+ scp, sftp, and IDE clients.
func serveSFTP(rw io.ReadWriter, homeDir string) {
	var hndSeq atomic.Uint64
	var mu sync.Mutex
	files := make(map[string]*os.File)
	dirs := make(map[string]*dirState)

	defer func() {
		mu.Lock()
		for _, f := range files {
			_ = f.Close()
		}
		mu.Unlock()
	}()

	for {
		var lenBuf [4]byte
		if _, err := io.ReadFull(rw, lenBuf[:]); err != nil {
			return
		}
		pktLen := binary.BigEndian.Uint32(lenBuf[:])
		if pktLen == 0 || pktLen > 4*1024*1024 {
			return
		}
		pkt := make([]byte, pktLen)
		if _, err := io.ReadFull(rw, pkt); err != nil {
			return
		}

		pType := pkt[0]
		r := &sftpReader{buf: pkt[1:]}

		if pType == sftpInit {
			// Reply SSH_FXP_VERSION (version 3)
			out := make([]byte, 9)
			binary.BigEndian.PutUint32(out[0:4], 5)
			out[4] = sftpVersion
			binary.BigEndian.PutUint32(out[5:9], 3)
			_, _ = rw.Write(out)
			continue
		}

		reqID, ok := r.u32()
		if !ok {
			return
		}

		switch pType {
		case sftpRealpath:
			rawPath, _ := r.str()
			resolved := resolveCrossOSPath(rawPath, homeDir)
			sftpPath := toSFTPPath(resolved)
			info, err := os.Stat(resolved)
			sendSFTPNames(rw, reqID, []sftpNameEntry{{
				Name:     sftpPath,
				LongName: formatLongName(filepath.Base(sftpPath), info),
				Info:     info,
				HasInfo:  err == nil,
			}})

		case sftpStat, sftpLstat:
			rawPath, _ := r.str()
			resolved := resolveCrossOSPath(rawPath, homeDir)
			var info os.FileInfo
			var err error
			if pType == sftpLstat {
				info, err = os.Lstat(resolved)
			} else {
				info, err = os.Stat(resolved)
			}
			if err != nil {
				sendSFTPStatusErr(rw, reqID, err)
			} else {
				sendSFTPAttrs(rw, reqID, info)
			}

		case sftpFstat:
			h, _ := r.str()
			mu.Lock()
			f := files[h]
			mu.Unlock()
			if f == nil {
				sendSFTPStatus(rw, reqID, sftpFailure, "invalid file handle")
				continue
			}
			info, err := f.Stat()
			if err != nil {
				sendSFTPStatusErr(rw, reqID, err)
			} else {
				sendSFTPAttrs(rw, reqID, info)
			}

		case sftpOpen:
			rawPath, _ := r.str()
			pflags, _ := r.u32()
			resolved := resolveCrossOSPath(rawPath, homeDir)

			var osFlags int
			switch {
			case (pflags&sftpFlagRead != 0) && (pflags&sftpFlagWrite != 0):
				osFlags = os.O_RDWR
			case pflags&sftpFlagWrite != 0:
				osFlags = os.O_WRONLY
			default:
				osFlags = os.O_RDONLY
			}
			if pflags&sftpFlagAppend != 0 {
				osFlags |= os.O_APPEND
			}
			if pflags&sftpFlagCreat != 0 {
				osFlags |= os.O_CREATE
			}
			if pflags&sftpFlagTrunc != 0 {
				osFlags |= os.O_TRUNC
			}
			if pflags&sftpFlagExcl != 0 {
				osFlags |= os.O_EXCL
			}

			f, err := os.OpenFile(resolved, osFlags, 0644)
			if err != nil {
				sendSFTPStatusErr(rw, reqID, err)
				continue
			}
			h := "f" + strconv.FormatUint(hndSeq.Add(1), 10)
			mu.Lock()
			files[h] = f
			mu.Unlock()
			sendSFTPHandle(rw, reqID, h)

		case sftpRead:
			h, _ := r.str()
			offset, _ := r.u64()
			length, _ := r.u32()
			if length > 256*1024 {
				length = 256 * 1024
			}
			mu.Lock()
			f := files[h]
			mu.Unlock()
			if f == nil {
				sendSFTPStatus(rw, reqID, sftpFailure, "invalid handle")
				continue
			}
			buf := make([]byte, length)
			n, err := f.ReadAt(buf, int64(offset))
			if n > 0 {
				sendSFTPData(rw, reqID, buf[:n])
			} else if err == io.EOF {
				sendSFTPStatus(rw, reqID, sftpEOF, "EOF")
			} else if err != nil {
				sendSFTPStatusErr(rw, reqID, err)
			} else {
				sendSFTPStatus(rw, reqID, sftpEOF, "EOF")
			}

		case sftpWrite:
			h, _ := r.str()
			offset, _ := r.u64()
			data, ok := r.bytes()
			if !ok {
				sendSFTPStatus(rw, reqID, sftpFailure, "malformed write")
				continue
			}
			mu.Lock()
			f := files[h]
			mu.Unlock()
			if f == nil {
				sendSFTPStatus(rw, reqID, sftpFailure, "invalid handle")
				continue
			}
			if _, err := f.WriteAt(data, int64(offset)); err != nil {
				sendSFTPStatusErr(rw, reqID, err)
			} else {
				sendSFTPStatus(rw, reqID, sftpOK, "OK")
			}

		case sftpClose:
			h, _ := r.str()
			mu.Lock()
			f, isF := files[h]
			if isF {
				delete(files, h)
			}
			_, isD := dirs[h]
			if isD {
				delete(dirs, h)
			}
			mu.Unlock()
			if isF && f != nil {
				_ = f.Close()
			}
			sendSFTPStatus(rw, reqID, sftpOK, "OK")

		case sftpOpendir:
			rawPath, _ := r.str()
			resolved := resolveCrossOSPath(rawPath, homeDir)
			entries, err := os.ReadDir(resolved)
			if err != nil {
				sendSFTPStatusErr(rw, reqID, err)
				continue
			}
			h := "d" + strconv.FormatUint(hndSeq.Add(1), 10)
			mu.Lock()
			dirs[h] = &dirState{entries: entries, dirPath: resolved}
			mu.Unlock()
			sendSFTPHandle(rw, reqID, h)

		case sftpReaddir:
			h, _ := r.str()
			mu.Lock()
			ds := dirs[h]
			mu.Unlock()
			if ds == nil {
				sendSFTPStatus(rw, reqID, sftpFailure, "invalid dir handle")
				continue
			}
			if ds.pos >= len(ds.entries) {
				sendSFTPStatus(rw, reqID, sftpEOF, "EOF")
				continue
			}
			end := ds.pos + 64
			if end > len(ds.entries) {
				end = len(ds.entries)
			}
			batch := ds.entries[ds.pos:end]
			ds.pos = end

			out := make([]sftpNameEntry, 0, len(batch))
			for _, e := range batch {
				info, iErr := e.Info()
				out = append(out, sftpNameEntry{
					Name:     e.Name(),
					LongName: formatLongName(e.Name(), info),
					Info:     info,
					HasInfo:  iErr == nil,
				})
			}
			sendSFTPNames(rw, reqID, out)

		case sftpMkdir:
			rawPath, _ := r.str()
			resolved := resolveCrossOSPath(rawPath, homeDir)
			if err := os.MkdirAll(resolved, 0755); err != nil {
				sendSFTPStatusErr(rw, reqID, err)
			} else {
				sendSFTPStatus(rw, reqID, sftpOK, "OK")
			}

		case sftpRmdir, sftpRemove:
			rawPath, _ := r.str()
			resolved := resolveCrossOSPath(rawPath, homeDir)
			if err := os.Remove(resolved); err != nil {
				sendSFTPStatusErr(rw, reqID, err)
			} else {
				sendSFTPStatus(rw, reqID, sftpOK, "OK")
			}

		case sftpRename:
			oldRaw, _ := r.str()
			newRaw, _ := r.str()
			oldP := resolveCrossOSPath(oldRaw, homeDir)
			newP := resolveCrossOSPath(newRaw, homeDir)
			if err := os.Rename(oldP, newP); err != nil {
				sendSFTPStatusErr(rw, reqID, err)
			} else {
				sendSFTPStatus(rw, reqID, sftpOK, "OK")
			}

		case sftpSetstat, sftpFsetstat:
			sendSFTPStatus(rw, reqID, sftpOK, "OK")

		default:
			sendSFTPStatus(rw, reqID, sftpOpUnsupport, "unsupported operation")
		}
	}
}

func toSFTPPath(p string) string {
	s := filepath.ToSlash(p)
	if len(s) >= 2 && s[1] == ':' {
		return "/" + s
	}
	return s
}

func formatLongName(name string, info os.FileInfo) string {
	if info == nil {
		return "-rw-r--r-- 1 user user 0 Jan 01 00:00 " + name
	}
	return fmt.Sprintf("%s 1 user user %d %s %s",
		info.Mode().String(),
		info.Size(),
		info.ModTime().Format("Jan _2 15:04"),
		name,
	)
}

type sftpNameEntry struct {
	Name     string
	LongName string
	Info     os.FileInfo
	HasInfo  bool
}

func appendFileAttrs(b []byte, info os.FileInfo, ok bool) []byte {
	if !ok || info == nil {
		return binary.BigEndian.AppendUint32(b, 0)
	}
	flags := uint32(attrSize | attrPermissions | attrAcModTime)
	mode := uint32(info.Mode().Perm())
	if info.IsDir() {
		mode |= 0040000
	} else {
		mode |= 0100000
	}
	mtime := uint32(info.ModTime().Unix())
	b = binary.BigEndian.AppendUint32(b, flags)
	b = binary.BigEndian.AppendUint64(b, uint64(info.Size()))
	b = binary.BigEndian.AppendUint32(b, mode)
	b = binary.BigEndian.AppendUint32(b, mtime)
	b = binary.BigEndian.AppendUint32(b, mtime)
	return b
}

func writeSFTPPacket(w io.Writer, pType byte, reqID uint32, body []byte) {
	pktLen := uint32(1 + 4 + len(body))
	buf := make([]byte, 4+1+4, 4+int(pktLen))
	binary.BigEndian.PutUint32(buf[0:4], pktLen)
	buf[4] = pType
	binary.BigEndian.PutUint32(buf[5:9], reqID)
	buf = append(buf, body...)
	_, _ = w.Write(buf)
}

func sendSFTPStatusErr(w io.Writer, reqID uint32, err error) {
	code := uint32(sftpFailure)
	if os.IsNotExist(err) {
		code = sftpNoSuchFile
	} else if os.IsPermission(err) {
		code = sftpPermDenied
	}
	sendSFTPStatus(w, reqID, code, err.Error())
}

func sendSFTPStatus(w io.Writer, reqID, code uint32, msg string) {
	var b []byte
	b = binary.BigEndian.AppendUint32(b, code)
	b = appendSFTPStr(b, msg)
	b = appendSFTPStr(b, "en")
	writeSFTPPacket(w, sftpStatus, reqID, b)
}

func sendSFTPHandle(w io.Writer, reqID uint32, h string) {
	writeSFTPPacket(w, sftpHandle, reqID, appendSFTPStr(nil, h))
}

func sendSFTPData(w io.Writer, reqID uint32, data []byte) {
	b := make([]byte, 4+len(data))
	binary.BigEndian.PutUint32(b[0:4], uint32(len(data)))
	copy(b[4:], data)
	writeSFTPPacket(w, sftpData, reqID, b)
}

func sendSFTPAttrs(w io.Writer, reqID uint32, info os.FileInfo) {
	writeSFTPPacket(w, sftpAttrs, reqID, appendFileAttrs(nil, info, true))
}

func sendSFTPNames(w io.Writer, reqID uint32, entries []sftpNameEntry) {
	var b []byte
	b = binary.BigEndian.AppendUint32(b, uint32(len(entries)))
	for _, e := range entries {
		b = appendSFTPStr(b, e.Name)
		b = appendSFTPStr(b, e.LongName)
		b = appendFileAttrs(b, e.Info, e.HasInfo)
	}
	writeSFTPPacket(w, sftpName, reqID, b)
}

func appendSFTPStr(b []byte, s string) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	return append(b, s...)
}

type sftpReader struct {
	buf []byte
}

func (r *sftpReader) u32() (uint32, bool) {
	if len(r.buf) < 4 {
		return 0, false
	}
	v := binary.BigEndian.Uint32(r.buf[:4])
	r.buf = r.buf[4:]
	return v, true
}

func (r *sftpReader) u64() (uint64, bool) {
	if len(r.buf) < 8 {
		return 0, false
	}
	v := binary.BigEndian.Uint64(r.buf[:8])
	r.buf = r.buf[8:]
	return v, true
}

func (r *sftpReader) bytes() ([]byte, bool) {
	n, ok := r.u32()
	if !ok || uint32(len(r.buf)) < n {
		return nil, false
	}
	out := r.buf[:n]
	r.buf = r.buf[n:]
	return out, true
}

func (r *sftpReader) str() (string, bool) {
	b, ok := r.bytes()
	return string(b), ok
}
