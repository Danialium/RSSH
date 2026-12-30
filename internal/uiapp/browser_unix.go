//go:build !windows

package uiapp

import (
	"errors"
	"os"
	"os/exec"
)

// openBrowser opens the URL with the desktop's default handler.
func openBrowser(url string) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New("no graphical display detected")
	}
	candidates := [][]string{
		{"xdg-open", url},
		{"gio", "open", url},
		{"sensible-browser", url},
	}
	for _, c := range candidates {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		if err := cmd.Start(); err != nil {
			continue
		}
		go func(cmd *exec.Cmd) { _ = cmd.Wait() }(cmd)
		return nil
	}
	return errors.New("no browser launcher found (install xdg-utils or gio)")
}
