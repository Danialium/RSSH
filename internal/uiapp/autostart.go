package uiapp

import (
	"fmt"
	"path/filepath"
	"strings"
)

// LaunchAtLoginEnabled reports whether the per-user autostart entry is present.
func LaunchAtLoginEnabled(exe string, args []string) bool {
	if strings.TrimSpace(exe) == "" {
		return false
	}
	return launchAtLoginEnabled(exe, args)
}

// SetLaunchAtLogin creates or removes the per-user autostart entry so RSSH starts minimized at login.
func SetLaunchAtLogin(exe string, args []string, enabled bool) error {
	if strings.TrimSpace(exe) == "" {
		return fmt.Errorf("cannot determine executable path")
	}
	return setLaunchAtLogin(exe, args, enabled)
}

func autostartCommand(exe string, args []string) []string {
	cmd := make([]string, 0, len(args)+2)
	cmd = append(cmd, exe)
	cmd = append(cmd, args...)
	for _, a := range args {
		if a == "--minimized" || a == "-minimized" {
			return cmd
		}
	}
	return append(cmd, "--minimized")
}

func cleanExe(exe string) string {
	exe = strings.TrimSpace(exe)
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	return exe
}
