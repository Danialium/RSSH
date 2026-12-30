// Command rssh-installer installs RSSH for the current user on Windows.
// The build script embeds a portable ZIP payload (rssh.exe, rssh-ui.exe, docs)
// into this binary, producing a single self-contained setup executable.
package main

import (
	"archive/zip"
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const version = "1.0.0"

//go:embed payload/*
var payloadFS embed.FS

type options struct {
	silent      bool
	dir         string
	noShortcuts bool
	noRegistry  bool
	noLaunch    bool
	showVersion bool
}

func parseArgs(args []string) (options, error) {
	var o options
	for i := 0; i < len(args); i++ {
		a := strings.TrimSpace(args[i])
		lower := strings.ToLower(a)
		switch {
		case a == "/S" || lower == "--silent" || lower == "-s" || lower == "/silent":
			o.silent = true
		case lower == "--no-shortcuts" || lower == "/noshortcuts":
			o.noShortcuts = true
		case lower == "--no-registry" || lower == "/noregistry":
			o.noRegistry = true
		case lower == "--no-launch" || lower == "/nolaunch":
			o.noLaunch = true
		case lower == "--version" || a == "/V":
			o.showVersion = true
		case strings.HasPrefix(lower, "/d="):
			o.dir = strings.TrimSpace(a[3:])
		case strings.HasPrefix(lower, "--dir="):
			o.dir = strings.TrimSpace(a[len("--dir="):])
		case lower == "--dir":
			if i+1 >= len(args) {
				return o, errors.New("--dir requires a path")
			}
			i++
			o.dir = strings.TrimSpace(args[i])
		default:
			return o, fmt.Errorf("unknown option: %s", a)
		}
	}
	return o, nil
}

func defaultInstallDir() string {
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		return filepath.Join(local, "Programs", "RSSH")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", "RSSH")
	}
	return filepath.Join(home, "AppData", "Local", "Programs", "RSSH")
}

func findPayload() ([]byte, error) {
	matches, err := fs.Glob(payloadFS, "payload/*.zip")
	if err != nil || len(matches) == 0 {
		return nil, errors.New("installer payload is missing; rebuild using build.ps1/build.sh")
	}
	return fs.ReadFile(payloadFS, matches[0])
}

func extractPayload(zipBytes []byte, dest string) (int64, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return 0, fmt.Errorf("open payload: %w", err)
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := filepath.FromSlash(f.Name)
		if filepath.IsAbs(name) {
			continue
		}
		target := filepath.Join(absDest, name)
		if target != absDest && !strings.HasPrefix(target, absDest+string(os.PathSeparator)) {
			return 0, fmt.Errorf("invalid payload path: %s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return 0, err
		}
		rc, err := f.Open()
		if err != nil {
			return 0, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
		if err != nil {
			_ = rc.Close()
			return 0, err
		}
		n, copyErr := io.Copy(out, rc)
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return 0, copyErr
		}
		if closeErr != nil {
			return 0, closeErr
		}
		total += n
	}
	return total, nil
}

func uninstallScript(installDir string) string {
	dir := psSingleQuote(installDir)
	return "$ErrorActionPreference = 'SilentlyContinue'\r\n" +
		"$dir = '" + dir + "'\r\n" +
		"Remove-Item (Join-Path $env:APPDATA 'Microsoft\\Windows\\Start Menu\\Programs\\RSSH') -Recurse -Force\r\n" +
		"Remove-Item (Join-Path ([Environment]::GetFolderPath('Desktop')) 'RSSH.lnk') -Force\r\n" +
		"Remove-Item 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\RSSH' -Recurse -Force\r\n" +
		"Remove-ItemProperty -Path 'HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Run' -Name 'RSSH' -Force\r\n" +
		"Start-Process -FilePath 'cmd.exe' -ArgumentList ('/c timeout /t 1 /nobreak >nul & rmdir /s /q \"' + $dir + '\"') -WindowStyle Hidden\r\n"
}

func install(o options) error {
	dir := o.dir
	if dir == "" {
		dir = defaultInstallDir()
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	zipBytes, err := findPayload()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDir, 0755); err != nil {
		return err
	}
	total, err := extractPayload(zipBytes, absDir)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(absDir, "uninstall.ps1"), []byte(uninstallScript(absDir)), 0644); err != nil {
		return err
	}
	if !o.noShortcuts {
		if err := createShortcuts(absDir); err != nil {
			return fmt.Errorf("create shortcuts: %w", err)
		}
	}
	if !o.noRegistry {
		if err := registerUninstall(absDir, version, total); err != nil {
			return fmt.Errorf("register uninstaller: %w", err)
		}
	}
	if !o.silent {
		if !o.noLaunch && askLaunch() {
			_ = launchInstalled(absDir)
		}
	}
	return nil
}

func main() {
	o, err := parseArgs(os.Args[1:])
	if err != nil {
		showError("RSSH Setup", err.Error())
		os.Exit(1)
	}
	if o.showVersion {
		fmt.Printf("rssh-setup v%s\n", version)
		return
	}
	if err := install(o); err != nil {
		showError("RSSH Setup", "Installation failed:\n\n"+err.Error())
		os.Exit(1)
	}
	if !o.silent {
		showInfo("RSSH Setup", "RSSH was installed successfully.\n\nStart it from the Start Menu or Desktop shortcut. Use the tray icon to open the dashboard.")
	}
}
