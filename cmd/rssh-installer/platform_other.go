//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func showInfo(title, text string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, text)
}

func showError(title, text string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, text)
}

func askLaunch() bool { return false }

func psSingleQuote(s string) string { return strings.ReplaceAll(s, "'", "''") }

func createShortcuts(installDir string) error {
	return nil
}

func registerUninstall(installDir, ver string, installedBytes int64) error {
	return nil
}

func launchInstalled(installDir string) error {
	cmd := exec.Command(filepath.Join(installDir, "rssh-ui"))
	return cmd.Start()
}
