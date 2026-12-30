//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

var (
	user32          = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW = user32.NewProc("MessageBoxW")
)

const (
	mbOK         = 0x0
	mbYesNo      = 0x4
	mbIconError  = 0x10
	mbIconInfo   = 0x40
	mbSetForegnd = 0x10000
	idYes        = 0x6
)

func messageBox(title, text string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags|mbSetForegnd)
	return int(r)
}

func showInfo(title, text string) {
	messageBox(title, text, mbOK|mbIconInfo)
}

func showError(title, text string) {
	messageBox(title, text, mbOK|mbIconError)
}

func askLaunch() bool {
	return messageBox("RSSH Setup", "RSSH was installed successfully.\n\nLaunch RSSH now?", mbYesNo|mbIconInfo) == idYes
}

func psSingleQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

// PowerShell helpers are used only because Windows shortcuts and shell
// associations are COM/registry based and PowerShell is available everywhere.
func runPowerShell(script string) error {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func createShortcuts(installDir string) error {
	dir := psSingleQuote(installDir)
	script := `$ErrorActionPreference = 'Stop'
$shell = New-Object -ComObject WScript.Shell
$dir = '` + dir + `'
$exe = Join-Path $dir 'rssh-ui.exe'
$sm = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\RSSH'
New-Item -ItemType Directory -Force -Path $sm | Out-Null
$lnk = $shell.CreateShortcut((Join-Path $sm 'RSSH.lnk'))
$lnk.TargetPath = $exe
$lnk.WorkingDirectory = $dir
$lnk.IconLocation = $exe + ',0'
$lnk.Description = 'RSSH Remote'
$lnk.Save()
$un = $shell.CreateShortcut((Join-Path $sm 'Uninstall RSSH.lnk'))
$un.TargetPath = 'powershell.exe'
$un.Arguments = '-NoProfile -ExecutionPolicy Bypass -File "' + (Join-Path $dir 'uninstall.ps1') + '"'
$un.WorkingDirectory = $dir
$un.IconLocation = $exe + ',0'
$un.Description = 'Uninstall RSSH'
$un.Save()
$desktop = [Environment]::GetFolderPath('Desktop')
if ($desktop) {
  $dl = $shell.CreateShortcut((Join-Path $desktop 'RSSH.lnk'))
  $dl.TargetPath = $exe
  $dl.WorkingDirectory = $dir
  $dl.IconLocation = $exe + ',0'
  $dl.Description = 'RSSH Remote'
  $dl.Save()
}`
	return runPowerShell(script)
}

func registerUninstall(installDir, ver string, installedBytes int64) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall\RSSH`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	exe := filepath.Join(installDir, "rssh-ui.exe")
	uninstall := `powershell.exe -NoProfile -ExecutionPolicy Bypass -File "` + filepath.Join(installDir, "uninstall.ps1") + `"`
	_ = k.SetStringValue("DisplayName", "RSSH Remote")
	_ = k.SetStringValue("DisplayVersion", ver)
	_ = k.SetStringValue("Publisher", "RSSH")
	_ = k.SetStringValue("InstallLocation", installDir)
	_ = k.SetStringValue("DisplayIcon", exe)
	_ = k.SetStringValue("UninstallString", uninstall)
	_ = k.SetStringValue("QuietUninstallString", uninstall)
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	sizeKB := uint32(0)
	if installedBytes > 0 {
		sizeKB = uint32(installedBytes / 1024)
	}
	if sizeKB == 0 {
		sizeKB = 1
	}
	_ = k.SetDWordValue("EstimatedSize", sizeKB)
	return nil
}

func launchInstalled(installDir string) error {
	exe := filepath.Join(installDir, "rssh-ui.exe")
	cmd := exec.Command(exe)
	cmd.Dir = installDir
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
