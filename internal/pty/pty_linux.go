//go:build linux

package pty

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	tiocgptn   = 0x80045430
	tiocsptlck = 0x40045431
	tiocswinsz = 0x5414
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

type linuxPTY struct {
	master    *os.File
	cmd       *exec.Cmd
	closeOnce sync.Once
}

func DefaultShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		if _, err := os.Stat(sh); err == nil {
			return sh
		}
	}
	for _, cand := range []string{"/bin/bash", "/bin/ash", "/bin/sh"} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return "/bin/sh"
}

func ExecShellCommand(cmdLine string) *exec.Cmd {
	sh := DefaultShell()
	return exec.Command(sh, "-c", cmdLine)
}

// Start allocates a native Linux /dev/ptmx pseudo-terminal (zero CGO) and spawns the target command.
func Start(commandLine string, cols, rows uint16, env []string, workDir string) (Session, error) {
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}

	var ptsNum uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), uintptr(tiocgptn), uintptr(unsafe.Pointer(&ptsNum))); errno != 0 {
		_ = ptmx.Close()
		return nil, fmt.Errorf("ioctl TIOCGPTN: %v", errno)
	}

	var unlock int32 = 0
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), uintptr(tiocsptlck), uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		_ = ptmx.Close()
		return nil, fmt.Errorf("ioctl TIOCSPTLCK: %v", errno)
	}

	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	ws := winsize{Row: rows, Col: cols}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), uintptr(tiocswinsz), uintptr(unsafe.Pointer(&ws)))

	slavePath := fmt.Sprintf("/dev/pts/%d", ptsNum)
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("open %s: %w", slavePath, err)
	}

	var cmd *exec.Cmd
	trimmed := strings.TrimSpace(commandLine)
	if trimmed == "" {
		sh := DefaultShell()
		cmd = exec.Command(sh, "-l")
	} else {
		cmd = ExecShellCommand(trimmed)
	}

	if workDir != "" {
		cmd.Dir = workDir
	}
	if len(env) > 0 {
		cmd.Env = env
	} else {
		cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	}
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = ptmx.Close()
		return nil, fmt.Errorf("start shell %s: %w", cmd.Path, err)
	}
	// Parent closes slave FD so EOF reaches master when child shell exits.
	_ = slave.Close()

	return &linuxPTY{
		master: ptmx,
		cmd:    cmd,
	}, nil
}

func (l *linuxPTY) Read(p []byte) (int, error)  { return l.master.Read(p) }
func (l *linuxPTY) Write(p []byte) (int, error) { return l.master.Write(p) }

func (l *linuxPTY) Resize(cols, rows uint16) error {
	ws := winsize{Row: rows, Col: cols}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, l.master.Fd(), uintptr(tiocswinsz), uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return errno
	}
	if l.cmd != nil && l.cmd.Process != nil {
		_ = syscall.Kill(-l.cmd.Process.Pid, syscall.SIGWINCH)
	}
	return nil
}

func (l *linuxPTY) Wait() int {
	if l.cmd == nil {
		return 0
	}
	err := l.cmd.Wait()
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	return 1
}

func (l *linuxPTY) Close() error {
	l.closeOnce.Do(func() {
		_ = l.master.Close()
		if l.cmd != nil && l.cmd.Process != nil {
			_ = syscall.Kill(-l.cmd.Process.Pid, syscall.SIGHUP)
			_ = l.cmd.Process.Kill()
		}
	})
	return nil
}
