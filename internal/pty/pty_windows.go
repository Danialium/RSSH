//go:build windows

package pty

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	extendedStartupInfoPresent       = 0x00080000
	procThreadAttributePseudoConsole = 0x00020016
)

var (
	kernel32                              = syscall.NewLazyDLL("kernel32.dll")
	procCreatePseudoConsole               = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole               = kernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole                = kernel32.NewProc("ClosePseudoConsole")
	procInitializeProcThreadAttributeList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute         = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttributeList     = kernel32.NewProc("DeleteProcThreadAttributeList")
	procCreateProcessW                    = kernel32.NewProc("CreateProcessW")
)

type startupInfoEx struct {
	StartupInfo   syscall.StartupInfo
	AttributeList uintptr
}

type winConPTY struct {
	hpc       uintptr
	inWrite   *os.File
	outRead   *os.File
	procHnd   syscall.Handle
	threadHnd syscall.Handle
	attrBuf   []byte
	closeOnce sync.Once
}

func DefaultShell() string {
	if ps, err := exec.LookPath("powershell.exe"); err == nil {
		return ps + " -NoLogo"
	}
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

func ExecShellCommand(cmdLine string) *exec.Cmd {
	if ps, err := exec.LookPath("powershell.exe"); err == nil {
		return exec.Command(ps, "-NoLogo", "-NoProfile", "-Command", cmdLine)
	}
	return exec.Command("cmd.exe", "/C", cmdLine)
}

func packCoord(cols, rows uint16) uintptr {
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	return uintptr((uint32(rows) << 16) | uint32(cols))
}

// Start spawns an interactive process attached to a native Windows 10/11 ConPTY.
func Start(commandLine string, cols, rows uint16, env []string, workDir string) (Session, error) {
	if err := procCreatePseudoConsole.Find(); err != nil {
		return nil, fmt.Errorf("Windows ConPTY unavailable on this OS build: %w", err)
	}
	trimmed := strings.TrimSpace(commandLine)
	if trimmed == "" {
		commandLine = DefaultShell()
	} else {
		// CreateProcessW expects an executable as the first token. Run one-shot
		// commands through the platform shell just like the non-PTY exec path.
		cmd := ExecShellCommand(trimmed)
		parts := make([]string, 0, len(cmd.Args))
		for _, a := range cmd.Args {
			parts = append(parts, syscall.EscapeArg(a))
		}
		commandLine = strings.Join(parts, " ")
	}

	var ptyInRead, ptyInWrite syscall.Handle
	if err := syscall.CreatePipe(&ptyInRead, &ptyInWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("CreatePipe(in): %w", err)
	}
	var ptyOutRead, ptyOutWrite syscall.Handle
	if err := syscall.CreatePipe(&ptyOutRead, &ptyOutWrite, nil, 0); err != nil {
		_ = syscall.CloseHandle(ptyInRead)
		_ = syscall.CloseHandle(ptyInWrite)
		return nil, fmt.Errorf("CreatePipe(out): %w", err)
	}

	var hpc uintptr
	hr, _, _ := procCreatePseudoConsole.Call(
		packCoord(cols, rows),
		uintptr(ptyInRead),
		uintptr(ptyOutWrite),
		0,
		uintptr(unsafe.Pointer(&hpc)),
	)
	if hr != 0 {
		_ = syscall.CloseHandle(ptyInRead)
		_ = syscall.CloseHandle(ptyInWrite)
		_ = syscall.CloseHandle(ptyOutRead)
		_ = syscall.CloseHandle(ptyOutWrite)
		return nil, fmt.Errorf("CreatePseudoConsole failed: HRESULT 0x%x", hr)
	}

	var attrSize uintptr
	_, _, _ = procInitializeProcThreadAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	attrBuf := make([]byte, attrSize)
	r1, _, e1 := procInitializeProcThreadAttributeList.Call(
		uintptr(unsafe.Pointer(&attrBuf[0])),
		1,
		0,
		uintptr(unsafe.Pointer(&attrSize)),
	)
	if r1 == 0 {
		_, _, _ = procClosePseudoConsole.Call(hpc)
		_ = syscall.CloseHandle(ptyInRead)
		_ = syscall.CloseHandle(ptyInWrite)
		_ = syscall.CloseHandle(ptyOutRead)
		_ = syscall.CloseHandle(ptyOutWrite)
		return nil, fmt.Errorf("InitializeProcThreadAttributeList: %v", e1)
	}

	// Win32 ConPTY ABI: lpValue MUST be the HPCON value directly (not &hpc).
	r2, _, e2 := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(&attrBuf[0])),
		0,
		procThreadAttributePseudoConsole,
		hpc,
		unsafe.Sizeof(hpc),
		0,
		0,
	)
	if r2 == 0 {
		_, _, _ = procDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&attrBuf[0])))
		_, _, _ = procClosePseudoConsole.Call(hpc)
		_ = syscall.CloseHandle(ptyInRead)
		_ = syscall.CloseHandle(ptyInWrite)
		_ = syscall.CloseHandle(ptyOutRead)
		_ = syscall.CloseHandle(ptyOutWrite)
		return nil, fmt.Errorf("UpdateProcThreadAttribute(PSEUDOCONSOLE): %v", e2)
	}

	var siEx startupInfoEx
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
	// Explicitly clear inherited non-console stdio pipes (critical when agent runs headless/background!)
	// so Windows binds the child process directly to the new ConPTY pseudo-console handles.
	siEx.StartupInfo.Flags = syscall.STARTF_USESTDHANDLES
	siEx.StartupInfo.StdInput = 0
	siEx.StartupInfo.StdOutput = 0
	siEx.StartupInfo.StdErr = 0
	siEx.AttributeList = uintptr(unsafe.Pointer(&attrBuf[0]))

	cmdUTF16, err := syscall.UTF16PtrFromString(commandLine)
	if err != nil {
		_, _, _ = procDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&attrBuf[0])))
		_, _, _ = procClosePseudoConsole.Call(hpc)
		return nil, err
	}

	var dirPtr *uint16
	if workDir != "" {
		dirPtr, _ = syscall.UTF16PtrFromString(workDir)
	}

	var envBlock []uint16
	var envBlockPtr uintptr
	if len(env) > 0 {
		envBlock = encodeUTF16EnvBlock(env)
		envBlockPtr = uintptr(unsafe.Pointer(&envBlock[0]))
	}

	var pi syscall.ProcessInformation
	flags := uintptr(extendedStartupInfoPresent | syscall.CREATE_UNICODE_ENVIRONMENT)
	r3, _, e3 := procCreateProcessW.Call(
		0,
		uintptr(unsafe.Pointer(cmdUTF16)),
		0,
		0,
		0, // bInheritHandles = FALSE
		flags,
		envBlockPtr,
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&siEx)),
		uintptr(unsafe.Pointer(&pi)),
	)
	runtime.KeepAlive(cmdUTF16)
	runtime.KeepAlive(dirPtr)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(&siEx)
	runtime.KeepAlive(attrBuf)

	// Child now owns its ConPTY pipe ends; close parent copies so EOF propagates when child exits.
	_ = syscall.CloseHandle(ptyInRead)
	_ = syscall.CloseHandle(ptyOutWrite)

	if r3 == 0 {
		_, _, _ = procDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&attrBuf[0])))
		_, _, _ = procClosePseudoConsole.Call(hpc)
		_ = syscall.CloseHandle(ptyInWrite)
		_ = syscall.CloseHandle(ptyOutRead)
		return nil, fmt.Errorf("CreateProcessW(%q): %v", commandLine, e3)
	}

	return &winConPTY{
		hpc:       hpc,
		inWrite:   os.NewFile(uintptr(ptyInWrite), "conpty-in"),
		outRead:   os.NewFile(uintptr(ptyOutRead), "conpty-out"),
		procHnd:   pi.Process,
		threadHnd: pi.Thread,
		attrBuf:   attrBuf,
	}, nil
}

func (w *winConPTY) Read(p []byte) (int, error)  { return w.outRead.Read(p) }
func (w *winConPTY) Write(p []byte) (int, error) { return w.inWrite.Write(p) }

func (w *winConPTY) Resize(cols, rows uint16) error {
	hr, _, _ := procResizePseudoConsole.Call(w.hpc, packCoord(cols, rows))
	if hr != 0 {
		return fmt.Errorf("ResizePseudoConsole failed: 0x%x", hr)
	}
	return nil
}

func (w *winConPTY) Wait() int {
	_, _ = syscall.WaitForSingleObject(w.procHnd, syscall.INFINITE)
	var code uint32
	if err := syscall.GetExitCodeProcess(w.procHnd, &code); err != nil {
		return 1
	}
	return int(code)
}

func (w *winConPTY) Close() error {
	w.closeOnce.Do(func() {
		_, _, _ = procClosePseudoConsole.Call(w.hpc)
		if len(w.attrBuf) > 0 {
			_, _, _ = procDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&w.attrBuf[0])))
		}
		_ = w.inWrite.Close()
		_ = w.outRead.Close()
		_ = syscall.TerminateProcess(w.procHnd, 0)
		_ = syscall.CloseHandle(w.threadHnd)
		_ = syscall.CloseHandle(w.procHnd)
	})
	return nil
}

func encodeUTF16EnvBlock(env []string) []uint16 {
	var out []uint16
	for _, e := range env {
		if e == "" {
			continue
		}
		u := utf16.Encode([]rune(e))
		out = append(out, u...)
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}
