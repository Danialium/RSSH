//go:build !windows && !linux

package uiapp

import "errors"

func launchAtLoginEnabled(exe string, args []string) bool { return false }

func setLaunchAtLogin(exe string, args []string, enabled bool) error {
	return errors.New("launch at login is only supported on Windows and Linux")
}
