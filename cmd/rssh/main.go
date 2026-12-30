package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"rssh/internal/identity"
	"rssh/internal/sshd"
	"rssh/internal/transport"
	"rssh/internal/uiapp"
)

const version = "1.0.0"

func main() {
	if len(os.Args) < 2 {
		runAgent(nil)
		return
	}

	sub := os.Args[1]
	args := os.Args[2:]

	switch sub {
	case "agent", "host", "serve":
		runAgent(args)
	case "dial", "proxy":
		runDial(args)
	case "ssh":
		runSSHWrapper(args)
	case "scp":
		runSCPWrapper(args)
	case "setup", "install-ssh-config":
		runSetup(args)
	case "id", "status", "info":
		runInfo(args)
	case "config":
		runConfig(args)
	case "relay":
		runRelay(args)
	case "ui", "gui", "dashboard":
		runUI(args)
	case "version", "-v", "--version":
		fmt.Printf("rssh v%s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
	case "help", "-h", "--help":
		printUsage()
	default:
		// If first arg starts with "-", run default agent mode with those flags
		if strings.HasPrefix(sub, "-") && sub != "-h" && sub != "--help" {
			runAgent(os.Args[1:])
			return
		}
		fmt.Fprintf(os.Stderr, "Unknown command %q\n\n", sub)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`rssh - IP-less Remote SSH (AnyDesk-style ID over Free Multi-Transport E2EE)

Usage:
  rssh agent [flags]                Start target host agent & embedded SSHv2 server
  rssh ssh [flags] <ID> [cmd...]    Connect to a remote device ID using native ssh
  rssh scp [flags] <src> <dst>      Copy files to/from <ID>.rssh:<path> using native scp
  rssh setup                        Configure ~/.ssh/config so 'ssh user@<ID>.rssh' works directly
  rssh dial [flags] <ID>            OpenSSH ProxyCommand helper (pipes stdin/stdout over E2EE)
  rssh config [flags]               Save Cloudflare URL, Network Key, Alias, or Authorized Keys
  rssh id                           Display this machine's 9-digit Device ID & Access Token
  rssh ui [flags]                   Open the bilingual GUI dashboard (tray + background agent)
  rssh relay --listen :8080         Run optional self-hosted WebSocket relay (Cloudflare-compatible)

Free High-Speed Transports (--transport auto|lan|cf|mqtt|nostr):
  lan    Direct local network / Wi-Fi TCP (< 1ms RTT, Gigabit speed, HMAC UDP discovery)
  cf     Cloudflare Edge Durable Objects Hibernated WSS :443 (~104ms RTT, 100% free private)
  mqtt   Zero-Signup Binary MQTT-over-WSS (~118ms RTT, blinded HMAC topics, works out-of-the-box)
  nostr  Zero-Signup Port-443 Nostr WSS fallback pool (wss://nos.lol)`)
}

func applyOverrides(store *identity.Store, netKey, cfURL, cfToken, mqttURL, alias, password string, persist bool) {
	changed := false
	if netKey != "" && store.Config.NetKey != netKey {
		store.Config.NetKey = netKey
		changed = true
	}
	if cfURL != "" && store.Config.CloudflareURL != cfURL {
		store.Config.CloudflareURL = cfURL
		changed = true
	}
	if cfToken != "" && store.Config.CloudflareTok != cfToken {
		store.Config.CloudflareTok = cfToken
		changed = true
	}
	if mqttURL != "" {
		store.Config.MQTTBrokers = []string{mqttURL}
		changed = true
	}
	if alias != "" && store.Config.Alias != alias {
		store.Config.Alias = identity.NormalizeID(alias)
		changed = true
	}
	if password != "" && store.Config.AccessToken != password {
		store.Config.AccessToken = password
		changed = true
	}
	if persist && changed {
		_ = store.Save()
	}
}

func runAgent(args []string) {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	dir := fs.String("dir", "", "State directory (default ~/.rssh)")
	tp := fs.String("transport", "auto", "Transport engine: auto|lan|cf|mqtt|nostr")
	netKey := fs.String("net-key", "", "Shared network/cluster secret key")
	cfURL := fs.String("cf-url", "", "Cloudflare Worker WSS URL (e.g. wss://rssh.yourname.workers.dev)")
	cfTok := fs.String("cf-token", "", "Optional Cloudflare Worker token")
	mqttURL := fs.String("mqtt-url", "", "Custom MQTT-WSS broker URL")
	alias := fs.String("alias", "", "Optional device alias (e.g. board-lab-01)")
	password := fs.String("password", "", "Override SSH access token/password")
	noAuth := fs.Bool("no-auth", false, "Skip SSH password prompt (rely strictly on Layer-1 --net-key + E2EE)")
	bridge := fs.String("bridge", "", "Bridge decrypted stream to local sshd (e.g. 127.0.0.1:22) instead of embedded SSHv2")
	shell := fs.String("shell", "", "Custom shell executable for embedded SSHv2")
	lanPort := fs.Int("lan-port", 0, "Fixed TCP port for Direct LAN listener")
	_ = fs.Parse(args)

	store, err := identity.LoadOrInit(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading identity: %v\n", err)
		os.Exit(1)
	}
	applyOverrides(store, *netKey, *cfURL, *cfTok, *mqttURL, *alias, *password, true)
	if *lanPort > 0 && store.Config.LANPort != *lanPort {
		store.Config.LANPort = *lanPort
		_ = store.Save()
	}

	sshSrv, err := sshd.NewServer(store, sshd.Options{
		PasswordOverride: *password,
		NoAuthWithNetKey: *noAuth,
		BridgeAddr:       *bridge,
		ShellOverride:    *shell,
		OnSessionLog: func(msg string) {
			fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"), msg)
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error initializing SSH server: %v\n", err)
		os.Exit(1)
	}

	hub, err := transport.StartHostHub(store, transport.HostOptions{
		Transport: *tp,
		LANPort:   store.Config.LANPort,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error starting transports: %v\n", err)
		os.Exit(1)
	}
	defer hub.Close()

	prettyID := identity.FormatID(store.Config.DeviceID)
	rawID := store.Config.DeviceID
	modeDesc := fmt.Sprintf("Embedded SSHv2 (%s/%s)", runtime.GOOS, runtime.GOARCH)
	if *bridge != "" {
		modeDesc = "Local sshd Bridge -> " + *bridge
	}

	fmt.Println("==================================================================")
	fmt.Printf(" RSSH Remote Agent v%s Online\n", version)
	fmt.Println("------------------------------------------------------------------")
	fmt.Printf(" Device ID     : %s   (or %s.rssh)\n", prettyID, rawID)
	if store.Config.Alias != "" {
		fmt.Printf(" Device Alias  : %s.rssh\n", store.Config.Alias)
	}
	if *noAuth {
		fmt.Printf(" Auth Mode     : Passwordless (Protected by NetKey E2EE)\n")
	} else {
		fmt.Printf(" Access Token  : %s   (SSH Password)\n", store.Config.AccessToken)
	}
	fmt.Printf(" Key Fingerpr. : ed25519:%s\n", identity.FingerprintShort(store.PubKey))
	fmt.Printf(" SSH Engine    : %s\n", modeDesc)
	fmt.Println("------------------------------------------------------------------")
	fmt.Printf(" Quick Connect : rssh ssh %s\n", prettyID)
	fmt.Printf(" Native SSH    : ssh rssh@%s.rssh   (after 'rssh setup')\n", prettyID)
	fmt.Printf(" Native SCP    : scp file.txt rssh@%s.rssh:~/\n", prettyID)
	fmt.Println("==================================================================")

	// Print live transport readiness update once connections settle
	go func() {
		time.Sleep(1800 * time.Millisecond)
		fmt.Printf("[%s] Transports -> %s\n", time.Now().Format("15:04:05"), hub.StatusSummary())
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\nShutting down agent...")
		_ = hub.Close()
		os.Exit(0)
	}()

	for {
		encConn, engine, aErr := hub.AcceptE2EE(func(eng string, hErr error) {
			fmt.Printf("[%s] [%s] rejected unauthenticated peer: %v\n", time.Now().Format("15:04:05"), eng, hErr)
		})
		if aErr != nil {
			return
		}
		fmt.Printf("[%s] [%s] E2EE tunnel established with peer ed25519:%s\n",
			time.Now().Format("15:04:05"), engine, identity.FingerprintShort(encConn.PeerPubKey))
		go sshSrv.ServeConn(encConn, engine)
	}
}

func runDial(args []string) {
	fs := flag.NewFlagSet("dial", flag.ExitOnError)
	dir := fs.String("dir", "", "State directory (default ~/.rssh)")
	tp := fs.String("transport", "auto", "Transport: auto|lan|cf|mqtt|nostr")
	netKey := fs.String("net-key", "", "Shared network/cluster secret key")
	cfURL := fs.String("cf-url", "", "Cloudflare Worker WSS URL")
	cfTok := fs.String("cf-token", "", "Cloudflare Worker token")
	mqttURL := fs.String("mqtt-url", "", "Custom MQTT-WSS broker URL")
	quiet := fs.Bool("quiet", false, "Suppress diagnostic line on stderr")
	timeoutSec := fs.Int("timeout", 25, "Connection dial timeout in seconds")
	_ = fs.Parse(reorderFlagsFirst(args, map[string]bool{
		"-dir": true, "--dir": true,
		"-transport": true, "--transport": true,
		"-net-key": true, "--net-key": true,
		"-cf-url": true, "--cf-url": true,
		"-cf-token": true, "--cf-token": true,
		"-mqtt-url": true, "--mqtt-url": true,
		"-timeout": true, "--timeout": true,
	}))

	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: rssh dial [flags] <device-id>")
		os.Exit(1)
	}
	targetID := fs.Arg(0)

	store, err := identity.LoadOrInit(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rssh dial identity error: %v\n", err)
		os.Exit(1)
	}
	applyOverrides(store, *netKey, *cfURL, *cfTok, *mqttURL, "", "", false)

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeoutSec)*time.Second)
	t0 := time.Now()
	encConn, engine, err := transport.DialE2EE(ctx, store, targetID, transport.DialOptions{
		Transport: *tp,
	})
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "rssh dial failed: %v\n", err)
		os.Exit(1)
	}

	if !*quiet {
		fmt.Fprintf(os.Stderr, "[rssh] Connected to %s via %s in %dms (E2EE ChaCha20-Poly1305)\r\n",
			identity.FormatID(targetID), engine, time.Since(t0).Milliseconds())
	}

	// Pipe stdin -> encConn in background; exit immediately when remote closes encConn -> stdout!
	// Avoiding wg.Wait() on os.Stdin prevents Windows Console/Pipe ProxyCommand exit deadlocks.
	go func() {
		_, _ = io.Copy(encConn, os.Stdin)
	}()

	_, _ = io.Copy(os.Stdout, encConn)
	_ = encConn.Close()
	os.Exit(0)
}

func runSSHWrapper(args []string) {
	fs := flag.NewFlagSet("ssh", flag.ContinueOnError)
	dir := fs.String("dir", "", "State directory")
	tp := fs.String("transport", "auto", "Transport: auto|lan|cf|mqtt|nostr")
	netKey := fs.String("net-key", "", "Shared network key")
	cfURL := fs.String("cf-url", "", "Cloudflare Worker WSS URL")

	// Extract known rssh flags while forwarding everything else (`-L`, `-R`, `user@id`, remote cmd) to native `ssh`
	var sshArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--dir", "-dir":
			if i+1 < len(args) {
				*dir = args[i+1]
				i++
			}
		case "--transport", "-transport":
			if i+1 < len(args) {
				*tp = args[i+1]
				i++
			}
		case "--net-key", "-net-key":
			if i+1 < len(args) {
				*netKey = args[i+1]
				i++
			}
		case "--cf-url", "-cf-url":
			if i+1 < len(args) {
				*cfURL = args[i+1]
				i++
			}
		default:
			sshArgs = append(sshArgs, a)
		}
	}
	_ = fs

	if len(sshArgs) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: rssh ssh [--transport auto|lan|cf|mqtt|nostr] [ssh-options] <[user@]device-id> [command...]")
		os.Exit(1)
	}

	exePath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot resolve executable path: %v\n", err)
		os.Exit(1)
	}
	exeSlash := filepath.ToSlash(exePath)

	var proxyParts []string
	proxyParts = append(proxyParts, fmt.Sprintf("\"%s\" dial", exeSlash))
	if *dir != "" {
		proxyParts = append(proxyParts, fmt.Sprintf("--dir \"%s\"", filepath.ToSlash(*dir)))
	}
	if *tp != "" {
		proxyParts = append(proxyParts, "--transport "+*tp)
	}
	if *netKey != "" {
		proxyParts = append(proxyParts, fmt.Sprintf("--net-key \"%s\"", *netKey))
	}
	if *cfURL != "" {
		proxyParts = append(proxyParts, fmt.Sprintf("--cf-url \"%s\"", *cfURL))
	}
	proxyParts = append(proxyParts, "%h")
	proxyCmd := strings.Join(proxyParts, " ")

	// Default username to "rssh" if none specified on target host token
	targetIdx := findSSHTargetIndex(sshArgs)
	hostAlias := "rssh-target"
	if targetIdx >= 0 {
		t := sshArgs[targetIdx]
		hostPart := t
		if at := strings.LastIndexByte(t, '@'); at >= 0 {
			hostPart = t[at+1:]
		} else {
			sshArgs[targetIdx] = "rssh@" + t
		}
		hostAlias = "rssh-" + identity.NormalizeID(hostPart)
	}

	finalArgs := []string{
		"-o", "ProxyCommand=" + proxyCmd,
		"-o", "HostKeyAlias=" + hostAlias,
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ServerAliveInterval=20",
	}
	finalArgs = append(finalArgs, sshArgs...)

	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		fmt.Fprintln(os.Stderr, "OpenSSH client ('ssh') not found in PATH")
		os.Exit(1)
	}

	cmd := exec.Command(sshBin, finalArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		os.Exit(1)
	}
}

func runSCPWrapper(args []string) {
	var dir, tp, netKey, cfURL string
	tp = "auto"
	var scpArgs []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--dir", "-dir":
			if i+1 < len(args) {
				dir = args[i+1]
				i++
			}
		case "--transport", "-transport":
			if i+1 < len(args) {
				tp = args[i+1]
				i++
			}
		case "--net-key", "-net-key":
			if i+1 < len(args) {
				netKey = args[i+1]
				i++
			}
		case "--cf-url", "-cf-url":
			if i+1 < len(args) {
				cfURL = args[i+1]
				i++
			}
		default:
			scpArgs = append(scpArgs, args[i])
		}
	}

	if len(scpArgs) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: rssh scp [--transport auto|lan|cf|mqtt|nostr] [scp-flags] <src> <dst>")
		os.Exit(1)
	}
	exePath, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	exeSlash := filepath.ToSlash(exePath)

	var proxyParts []string
	proxyParts = append(proxyParts, fmt.Sprintf("\"%s\" dial", exeSlash))
	if dir != "" {
		proxyParts = append(proxyParts, fmt.Sprintf("--dir \"%s\"", filepath.ToSlash(dir)))
	}
	if tp != "" {
		proxyParts = append(proxyParts, "--transport "+tp)
	}
	if netKey != "" {
		proxyParts = append(proxyParts, fmt.Sprintf("--net-key \"%s\"", netKey))
	}
	if cfURL != "" {
		proxyParts = append(proxyParts, fmt.Sprintf("--cf-url \"%s\"", cfURL))
	}
	proxyParts = append(proxyParts, "%h")
	proxyCmd := strings.Join(proxyParts, " ")

	// Write an ephemeral SSH config file so Windows OpenSSH scp.exe never mangles quotes in paths containing spaces.
	tmpCfg, err := os.CreateTemp("", "rssh-scp-*.conf")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed creating temp ssh config: %v\n", err)
		os.Exit(1)
	}
	tmpCfgPath := tmpCfg.Name()
	defer os.Remove(tmpCfgPath)

	var cfgBuilder strings.Builder
	if home, hErr := os.UserHomeDir(); hErr == nil {
		userCfg := filepath.Join(home, ".ssh", "config")
		if _, sErr := os.Stat(userCfg); sErr == nil {
			fmt.Fprintf(&cfgBuilder, "Include \"%s\"\n\n", filepath.ToSlash(userCfg))
		}
	}
	fmt.Fprintf(&cfgBuilder, "Host *\n    User rssh\n    ProxyCommand %s\n    StrictHostKeyChecking accept-new\n", proxyCmd)
	_, _ = tmpCfg.WriteString(cfgBuilder.String())
	_ = tmpCfg.Close()

	scpBin, err := exec.LookPath("scp")
	if err != nil {
		fmt.Fprintln(os.Stderr, "OpenSSH 'scp' not found in PATH")
		os.Exit(1)
	}
	finalArgs := []string{"-F", tmpCfgPath}
	finalArgs = append(finalArgs, scpArgs...)
	cmd := exec.Command(scpBin, finalArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		os.Exit(1)
	}
}

func runSetup(args []string) {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	_ = fs.Parse(args)

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot determine home directory: %v\n", err)
		os.Exit(1)
	}
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0700); err != nil {
		fmt.Fprintf(os.Stderr, "Cannot create %s: %v\n", sshDir, err)
		os.Exit(1)
	}

	exePath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot determine rssh binary path: %v\n", err)
		os.Exit(1)
	}
	exeSlash := filepath.ToSlash(exePath)

	const startMark = "# >>> RSSH MANAGED BLOCK >>>"
	const endMark = "# <<< RSSH MANAGED BLOCK <<<"

	block := fmt.Sprintf(`%s
Host *.rssh
    User rssh
    ProxyCommand "%s" dial %%h
    HostKeyAlias rssh-%%h
    StrictHostKeyChecking accept-new
    ServerAliveInterval 20
    ServerAliveCountMax 3
%s`, startMark, exeSlash, endMark)

	cfgPath := filepath.Join(sshDir, "config")
	existing, _ := os.ReadFile(cfgPath)
	content := string(existing)

	if sIdx := strings.Index(content, startMark); sIdx >= 0 {
		if eIdx := strings.Index(content[sIdx:], endMark); eIdx >= 0 {
			endPos := sIdx + eIdx + len(endMark)
			content = content[:sIdx] + block + content[endPos:]
		} else {
			content = content + "\n\n" + block + "\n"
		}
	} else {
		if len(strings.TrimSpace(content)) > 0 {
			content = strings.TrimRight(content, "\r\n") + "\n\n" + block + "\n"
		} else {
			content = block + "\n"
		}
	}

	if err := os.WriteFile(cfgPath, []byte(content), 0600); err != nil {
		fmt.Fprintf(os.Stderr, "Failed writing %s: %v\n", cfgPath, err)
		os.Exit(1)
	}

	fmt.Printf("Configured OpenSSH ProxyCommand in: %s\n", cfgPath)
	fmt.Println("You can now use standard OpenSSH tools & VS Code Remote-SSH directly:")
	fmt.Println("  ssh 482-910-334.rssh")
	fmt.Println("  scp myfile.bin 482-910-334.rssh:~/")
	fmt.Println("  sftp 482-910-334.rssh")
}

func runInfo(args []string) {
	fs := flag.NewFlagSet("id", flag.ExitOnError)
	dir := fs.String("dir", "", "State directory")
	_ = fs.Parse(args)

	store, err := identity.LoadOrInit(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Config Dir    : %s\n", store.Dir)
	fmt.Printf("Device ID     : %s  (%s.rssh)\n", identity.FormatID(store.Config.DeviceID), store.Config.DeviceID)
	if store.Config.Alias != "" {
		fmt.Printf("Alias         : %s.rssh\n", store.Config.Alias)
	}
	fmt.Printf("Access Token  : %s\n", store.Config.AccessToken)
	fmt.Printf("Ed25519 Key   : %s\n", store.Config.PublicKeyHex)
	fmt.Printf("Cloudflare WSS: %s\n", emptyDefault(store.Config.CloudflareURL, "(not set - using LAN + Zero-Signup MQTT/Nostr WSS)"))
	fmt.Printf("MQTT Broker   : %s\n", strings.Join(store.Config.MQTTBrokers, ", "))
}

func runConfig(args []string) {
	fs := flag.NewFlagSet("config", flag.ExitOnError)
	dir := fs.String("dir", "", "State directory")
	netKey := fs.String("net-key", "", "Set shared network/cluster secret key")
	cfURL := fs.String("cf-url", "", "Set Cloudflare Worker WSS URL (use 'none' to clear)")
	cfTok := fs.String("cf-token", "", "Set Cloudflare Worker auth token")
	mqttURL := fs.String("mqtt-url", "", "Set custom MQTT-WSS broker URL")
	alias := fs.String("alias", "", "Set device alias")
	password := fs.String("password", "", "Set SSH access token/password")
	addKey := fs.String("add-key", "", "Append an SSH public key (string or .pub file path) to ~/.rssh/authorized_keys")
	_ = fs.Parse(args)

	store, err := identity.LoadOrInit(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	if *cfURL == "none" {
		store.Config.CloudflareURL = ""
		*cfURL = ""
	}
	applyOverrides(store, *netKey, *cfURL, *cfTok, *mqttURL, *alias, *password, true)
	_ = store.Save()

	if *addKey != "" {
		keyText := strings.TrimSpace(*addKey)
		if b, rErr := os.ReadFile(keyText); rErr == nil {
			keyText = strings.TrimSpace(string(b))
		}
		akPath := store.AuthorizedKeysPath()
		f, oErr := os.OpenFile(akPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if oErr != nil {
			fmt.Fprintf(os.Stderr, "Failed opening %s: %v\n", akPath, oErr)
			os.Exit(1)
		}
		_, _ = fmt.Fprintln(f, keyText)
		_ = f.Close()
		fmt.Printf("Added authorized SSH public key to %s\n", akPath)
	}

	runInfo([]string{"--dir", store.Dir})
}

func runUI(args []string) {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	dir := fs.String("dir", "", "State directory (default ~/.rssh)")
	tp := fs.String("transport", "auto", "Agent transport engine: auto|lan|cf|mqtt|nostr")
	noAuth := fs.Bool("no-auth", false, "Agent skips SSH password auth (rely strictly on NetKey + E2EE)")
	listen := fs.String("listen", "127.0.0.1:0", "Local dashboard listen address (loopback only)")
	noTray := fs.Bool("no-tray", false, "Do not run the system tray icon")
	noBrowser := fs.Bool("no-browser", false, "Do not open the dashboard in the default browser")
	minimized := fs.Bool("minimized", false, "Start in the background without opening the browser")
	_ = fs.Parse(args)

	store, err := identity.LoadOrInit(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading identity: %v\n", err)
		os.Exit(1)
	}
	if err := uiapp.Run(uiapp.Options{
		Store:         store,
		Version:       version,
		Transport:     *tp,
		NoAuth:        *noAuth,
		Listen:        *listen,
		NoTray:        *noTray,
		NoBrowser:     *noBrowser,
		Minimized:     *minimized,
		AutostartArgs: []string{"ui"},
	}); err != nil {
		fmt.Fprintf(os.Stderr, "RSSH UI error: %v\n", err)
		os.Exit(1)
	}
}

func runRelay(args []string) {
	fs := flag.NewFlagSet("relay", flag.ExitOnError)
	listen := fs.String("listen", ":8080", "HTTP/WebSocket listen address")
	token := fs.String("token", "", "Optional required X-Rssh-Token")
	_ = fs.Parse(args)

	fmt.Printf("RSSH Blind WebSocket Relay listening on %s (Cloudflare-compatible protocol)\n", *listen)
	if *token == "" {
		fmt.Println("WARNING: no --token set; anyone who knows a Device ID can register as host or connect through this relay.")
	}
	if err := transport.ServeRelay(context.Background(), *listen, *token); err != nil {
		fmt.Fprintf(os.Stderr, "Relay error: %v\n", err)
		os.Exit(1)
	}
}

func reorderFlagsFirst(args []string, valueFlags map[string]bool) []string {
	var flagsPart, posPart []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flagsPart = append(flagsPart, a)
			if !strings.Contains(a, "=") && valueFlags[a] && i+1 < len(args) {
				flagsPart = append(flagsPart, args[i+1])
				i++
			}
		} else {
			posPart = append(posPart, a)
		}
	}
	return append(flagsPart, posPart...)
}

func findSSHTargetIndex(args []string) int {
	optsWithArg := map[string]bool{
		"-b": true, "-c": true, "-D": true, "-E": true, "-e": true, "-F": true,
		"-I": true, "-i": true, "-J": true, "-L": true, "-l": true, "-m": true,
		"-O": true, "-o": true, "-p": true, "-Q": true, "-R": true, "-S": true,
		"-W": true, "-w": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			if optsWithArg[a] {
				i++
			}
			continue
		}
		return i
	}
	return -1
}

func emptyDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
