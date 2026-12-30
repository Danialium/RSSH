//go:build linux

package uiapp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const desktopFileName = "rssh-ui.desktop"

func autostartDir() string {
	if cfg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); cfg != "" {
		return filepath.Join(cfg, "autostart")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "autostart")
}

func autostartFile() string {
	dir := autostartDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, desktopFileName)
}

func launchAtLoginEnabled(exe string, args []string) bool {
	path := autostartFile()
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func setLaunchAtLogin(exe string, args []string, enabled bool) error {
	path := autostartFile()
	if path == "" {
		return errors.New("cannot resolve user config directory")
	}
	if !enabled {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	exe = cleanExe(exe)
	parts := autostartCommand(exe, args)
	for i := range parts {
		parts[i] = quoteDesktopArg(parts[i])
	}
	content := "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Version=1.0\n" +
		"Name=RSSH\n" +
		"Comment=RSSH Remote dashboard and host agent\n" +
		"Exec=" + strings.Join(parts, " ") + "\n" +
		"Icon=rssh\n" +
		"Terminal=false\n" +
		"Categories=Network;Utility;\n" +
		"X-GNOME-Autostart-enabled=true\n"
	return os.WriteFile(path, []byte(content), 0644)
}

// quoteDesktopArg quotes a single Exec argument per the Desktop Entry specification.
func quoteDesktopArg(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if !strings.ContainsAny(s, " \t\n\"'\\><~|&;$*?#()`") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '`', '$', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}
