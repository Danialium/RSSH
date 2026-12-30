// Command rssh-ui launches the RSSH GUI dashboard (local web UI + system tray).
// It shares identity and configuration with the rssh CLI (~/.rssh by default).
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"

	"rssh/internal/identity"
	"rssh/internal/uiapp"
)

const version = "1.0.0"

func main() {
	fs := flag.NewFlagSet("rssh-ui", flag.ExitOnError)
	dir := fs.String("dir", "", "State directory (default ~/.rssh)")
	tp := fs.String("transport", "auto", "Agent transport engine: auto|lan|cf|mqtt|nostr")
	noAuth := fs.Bool("no-auth", false, "Agent skips SSH password auth (rely strictly on NetKey + E2EE)")
	listen := fs.String("listen", "127.0.0.1:0", "Local dashboard listen address (loopback only)")
	noTray := fs.Bool("no-tray", false, "Do not run the system tray icon")
	noBrowser := fs.Bool("no-browser", false, "Do not open the dashboard in the default browser")
	minimized := fs.Bool("minimized", false, "Start in the background without opening the browser")
	showVersion := fs.Bool("version", false, "Print version and exit")
	_ = fs.Parse(os.Args[1:])

	if *showVersion {
		fmt.Printf("rssh-ui v%s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return
	}

	store, err := identity.LoadOrInit(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading identity: %v\n", err)
		os.Exit(1)
	}
	if err := uiapp.Run(uiapp.Options{
		Store:     store,
		Version:   version,
		Transport: *tp,
		NoAuth:    *noAuth,
		Listen:    *listen,
		NoTray:    *noTray,
		NoBrowser: *noBrowser,
		Minimized: *minimized,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "RSSH UI error: %v\n", err)
		os.Exit(1)
	}
}
