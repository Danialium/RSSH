package sshd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

func isSCPCommand(cmd string) bool {
	fields := splitCommandArgs(cmd)
	if len(fields) < 2 {
		return false
	}
	base := filepath.Base(fields[0])
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	if base != "scp" {
		return false
	}
	for _, f := range fields[1:] {
		if f == "-t" || f == "-f" {
			return true
		}
	}
	return false
}

// handleSCP implements native cross-platform `scp -t` (upload sink) and `scp -f` (download source)
// so OpenSSH 8 (Windows) and `scp -O` (Linux) transfer files across Windows <-> Linux with zero external binaries.
func handleSCP(ch ssh.Channel, cmdLine string, homeDir string) int {
	args := splitCommandArgs(cmdLine)
	var sinkMode, sourceMode, recursive, targetIsDir bool
	var targetPath string

	for i := 1; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			for _, flag := range a[1:] {
				switch flag {
				case 't':
					sinkMode = true
				case 'f':
					sourceMode = true
				case 'r':
					recursive = true
				case 'd':
					targetIsDir = true
				}
			}
		} else {
			targetPath = a
		}
	}

	resolved := resolveCrossOSPath(targetPath, homeDir)
	br := bufio.NewReaderSize(ch, 64*1024)

	if sinkMode {
		return scpSink(ch, br, resolved, targetIsDir)
	}
	if sourceMode {
		return scpSource(ch, br, resolved, recursive)
	}
	return 1
}

func scpWriteOK(w io.Writer) error {
	_, err := w.Write([]byte{0})
	return err
}

func scpWriteErr(w io.Writer, msg string) {
	clean := strings.ReplaceAll(msg, "\n", " ")
	_, _ = fmt.Fprintf(w, "\x01scp: %s\n", clean)
}

func scpWaitAck(r *bufio.Reader) error {
	b, err := r.ReadByte()
	if err != nil {
		return err
	}
	if b == 0 {
		return nil
	}
	line, _ := r.ReadString('\n')
	return fmt.Errorf("scp peer error (%d): %s", b, strings.TrimSpace(line))
}

func scpSink(w io.Writer, br *bufio.Reader, target string, mustBeDir bool) int {
	if mustBeDir {
		st, err := os.Stat(target)
		if err != nil || !st.IsDir() {
			scpWriteErr(w, "target is not a directory: "+target)
			return 1
		}
	}
	if err := scpWriteOK(w); err != nil {
		return 1
	}

	dirStack := []string{target}

	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return 0
			}
			return 1
		}
		line = strings.TrimRight(line, "\r\n")
		if len(line) == 0 {
			continue
		}

		curTarget := dirStack[len(dirStack)-1]

		switch line[0] {
		case 'T': // Modification/access timestamps: acknowledge and continue
			if scpWriteOK(w) != nil {
				return 1
			}

		case 'E': // End of current directory
			if len(dirStack) > 1 {
				dirStack = dirStack[:len(dirStack)-1]
			}
			if scpWriteOK(w) != nil {
				return 1
			}

		case 'D': // Directory header: D0755 0 dirname
			parts := strings.SplitN(line[1:], " ", 3)
			if len(parts) != 3 {
				scpWriteErr(w, "malformed D header")
				return 1
			}
			dirName := filepath.Base(parts[2])
			newDir := curTarget
			if st, sErr := os.Stat(curTarget); sErr == nil && st.IsDir() {
				newDir = filepath.Join(curTarget, dirName)
			}
			if mErr := os.MkdirAll(newDir, 0755); mErr != nil {
				scpWriteErr(w, mErr.Error())
				return 1
			}
			dirStack = append(dirStack, newDir)
			if scpWriteOK(w) != nil {
				return 1
			}

		case 'C': // File header: C0644 <size> <filename>
			parts := strings.SplitN(line[1:], " ", 3)
			if len(parts) != 3 {
				scpWriteErr(w, "malformed C header")
				return 1
			}
			modeVal, _ := strconv.ParseUint(parts[0], 8, 32)
			if modeVal == 0 {
				modeVal = 0644
			}
			size, sErr := strconv.ParseInt(parts[1], 10, 64)
			if sErr != nil || size < 0 {
				scpWriteErr(w, "invalid file size")
				return 1
			}
			fileName := filepath.Base(parts[2])
			destFile := curTarget
			if st, stErr := os.Stat(curTarget); (stErr == nil && st.IsDir()) || len(dirStack) > 1 {
				destFile = filepath.Join(curTarget, fileName)
			}

			f, oErr := os.OpenFile(destFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(modeVal))
			if oErr != nil {
				scpWriteErr(w, oErr.Error())
				return 1
			}
			if scpWriteOK(w) != nil {
				_ = f.Close()
				return 1
			}

			_, cpErr := io.CopyN(f, br, size)
			closeErr := f.Close()
			if errAck := scpWaitAck(br); errAck != nil {
				return 1
			}
			if cpErr != nil {
				scpWriteErr(w, cpErr.Error())
				return 1
			}
			if closeErr != nil {
				scpWriteErr(w, closeErr.Error())
				return 1
			}
			if scpWriteOK(w) != nil {
				return 1
			}
		}
	}
}

func scpSource(w io.Writer, br *bufio.Reader, source string, recursive bool) int {
	if err := scpWaitAck(br); err != nil {
		return 1
	}
	st, err := os.Stat(source)
	if err != nil {
		scpWriteErr(w, err.Error())
		return 1
	}
	if st.IsDir() {
		if !recursive {
			scpWriteErr(w, source+" is a directory (use -r)")
			return 1
		}
		if err := scpSendDir(w, br, source, st); err != nil {
			return 1
		}
		return 0
	}
	if err := scpSendFile(w, br, source, st); err != nil {
		return 1
	}
	return 0
}

func scpSendDir(w io.Writer, br *bufio.Reader, dirPath string, st os.FileInfo) error {
	name := filepath.Base(dirPath)
	if _, err := fmt.Fprintf(w, "D%04o 0 %s\n", st.Mode().Perm(), name); err != nil {
		return err
	}
	if err := scpWaitAck(br); err != nil {
		return err
	}
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		scpWriteErr(w, err.Error())
		return err
	}
	for _, e := range entries {
		child := filepath.Join(dirPath, e.Name())
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		if info.IsDir() {
			if err := scpSendDir(w, br, child, info); err != nil {
				return err
			}
		} else {
			if err := scpSendFile(w, br, child, info); err != nil {
				return err
			}
		}
	}
	if _, err := io.WriteString(w, "E\n"); err != nil {
		return err
	}
	return scpWaitAck(br)
}

func scpSendFile(w io.Writer, br *bufio.Reader, filePath string, st os.FileInfo) error {
	f, err := os.Open(filePath)
	if err != nil {
		scpWriteErr(w, err.Error())
		return err
	}
	defer f.Close()

	perm := st.Mode().Perm()
	if perm == 0 {
		perm = 0644
	}
	if _, err := fmt.Fprintf(w, "C%04o %d %s\n", perm, st.Size(), filepath.Base(filePath)); err != nil {
		return err
	}
	if err := scpWaitAck(br); err != nil {
		return err
	}
	if _, err := io.CopyN(w, f, st.Size()); err != nil {
		return err
	}
	if err := scpWriteOK(w); err != nil {
		return err
	}
	return scpWaitAck(br)
}

func splitCommandArgs(s string) []string {
	var args []string
	var cur strings.Builder
	var quote rune

	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args
}

// resolveCrossOSPath normalizes Linux/Windows remote paths (".", "~", "~/foo", "/C:/foo") safely.
func resolveCrossOSPath(raw string, homeDir string) string {
	p := strings.TrimSpace(raw)
	if p == "" || p == "." || p == "~" {
		if homeDir != "" {
			return homeDir
		}
		return "."
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		if homeDir != "" {
			p = filepath.Join(homeDir, p[2:])
		}
	}
	// Strip leading slash on Windows drive paths like "/C:/Users/..." sent by SFTP/SCP clients
	if filepath.Separator == '\\' && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) && homeDir != "" {
		p = filepath.Join(homeDir, p)
	}
	return filepath.Clean(p)
}
