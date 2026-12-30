package uiapp

import (
	_ "embed"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"fyne.io/systray"

	"rssh/internal/identity"
	"rssh/internal/uiserver"
)

//go:embed assets/icon.ico
var iconICO []byte

//go:embed assets/icon.png
var iconPNG []byte

// Options configures the desktop launcher around the localhost UI server.
type Options struct {
	Store         *identity.Store
	Version       string
	Transport     string
	NoAuth        bool
	AutoStart     bool
	Listen        string
	NoTray        bool
	NoBrowser     bool
	Minimized     bool
	AutostartArgs []string
}

func trayIcon() []byte {
	if runtime.GOOS == "windows" {
		return iconICO
	}
	return iconPNG
}

func trayAvailable() bool {
	if runtime.GOOS != "linux" {
		return true
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return false
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return true
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "bus")); err == nil {
			return true
		}
	}
	return false
}

func resolveExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe
}

// Run starts the localhost UI server, opens the browser and runs the system tray
// until the user quits from the dashboard, the tray menu, or a process signal.
func Run(opts Options) error {
	exe := resolveExecutable()
	autoArgs := append([]string(nil), opts.AutostartArgs...)

	srv, err := uiserver.Start(uiserver.Options{
		Store:            opts.Store,
		Version:          opts.Version,
		Listen:           opts.Listen,
		Transport:        opts.Transport,
		NoAuth:           opts.NoAuth,
		AutoStart:        opts.AutoStart,
		LaunchAtLogin:    func() bool { return LaunchAtLoginEnabled(exe, autoArgs) },
		SetLaunchAtLogin: func(v bool) error { return SetLaunchAtLogin(exe, autoArgs, v) },
	})
	if err != nil {
		return err
	}
	defer srv.Shutdown()

	url := srv.URL()
	fmt.Fprintf(os.Stderr, "RSSH dashboard: %s\n", url)

	if !opts.NoBrowser && !opts.Minimized {
		if bErr := openBrowser(url); bErr != nil {
			fmt.Fprintf(os.Stderr, "could not open browser: %v\n", bErr)
		}
	}

	// Watcher: shutdown requested via dashboard/API or an OS signal.
	shutdownDone := make(chan struct{})
	go func() {
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sigCh)
		select {
		case <-srv.QuitCh():
		case <-sigCh:
			srv.Shutdown()
		}
		close(shutdownDone)
	}()

	useTray := !opts.NoTray && os.Getenv("RSSH_NO_TRAY") == "" && trayAvailable()
	if useTray {
		// Close the systray event loop when the server exits; this also lets the
		// single-process app terminate cleanly when the browser asks /api/quit.
		go func() {
			<-shutdownDone
			systray.Quit()
		}()
		if runTray(srv, url) {
			return nil
		}
		log.Printf("system tray unavailable, continuing without it")
	}

	<-shutdownDone
	return nil
}

// runTray starts the system tray event loop. It must be called from the main goroutine.
// It returns true if the tray loop ran and exited normally, false if it could not start.
func runTray(srv *uiserver.Server, url string) (ran bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("systray error: %v", r)
			ran = false
		}
	}()

	onReady := func() {
		systray.SetIcon(trayIcon())
		systray.SetTitle("RSSH")
		systray.SetTooltip("RSSH Remote — Remote SSH, anywhere")

		mDashboard := systray.AddMenuItem("Open dashboard · داشبورد", "Open the RSSH dashboard in your browser")
		mAgent := systray.AddMenuItem("Start host agent · شروع ایجنت میزبان", "Start or stop the host agent")
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("Quit RSSH · خروج از RSSH", "Stop the host agent and exit")

		go func() {
			syncAgent := func() {
				if srv.AgentRunning() {
					mAgent.SetTitle("Stop host agent · توقف ایجنت میزبان")
				} else {
					mAgent.SetTitle("Start host agent · شروع ایجنت میزبان")
				}
			}
			syncAgent()
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-mDashboard.ClickedCh:
					if err := openBrowser(url); err != nil {
						log.Printf("open browser: %v", err)
					}
				case <-mAgent.ClickedCh:
					if srv.AgentRunning() {
						srv.StopAgent()
					} else if err := srv.StartAgent(); err != nil {
						log.Printf("start agent: %v", err)
					}
					syncAgent()
				case <-mQuit.ClickedCh:
					srv.Shutdown()
					return
				case <-ticker.C:
					syncAgent()
				}
			}
		}()
	}
	onExit := func() {}

	systray.Run(onReady, onExit)
	return true
}
