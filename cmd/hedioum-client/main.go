// Command hedioum-client is the desktop client: the root service, the engine it runs
// and the command line the menu bar app and terminal users talk to.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/client"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

const usage = `Hedioum desktop client

  hedioum-client status [--json]         show the connection
  hedioum-client add [--name NAME]       save a server; the pairing token is read from stdin;
                                         an old 32-character token also needs --host ADDRESS,
                                         a shared text needs --code CODE
  hedioum-client share [--plain] [--own] ID
                                         print a saved server as locked text and its code, to add
                                         it on another device; --plain prints the bare token. A
                                         v0.13+ server makes a new user for it; --own hands on the
                                         server's own token instead (full access)
  hedioum-client server-check            log in to a Linux server and show what setup would do;
                                         the login is JSON on stdin: host, port, user, password,
                                         use_key, key_file, host_key, domain
  hedioum-client server-setup            turn that server into a foreign node, print its token
  hedioum-client server-update           replace Hedioum on a server set up earlier by the version
                                         this client installs ("installed" and "outdated" of
                                         server-check); it goes back by itself if that fails
  hedioum-client server-restart          restart Hedioum on that server, changing nothing; the
                                         login is the same JSON on stdin
  hedioum-client up | down               connect or disconnect
  hedioum-client probe                   test every port of the server while connected
  hedioum-client ping                    measure the round trips; "status" shows them a moment later
  hedioum-client speedtest               measure the speed to the server and through the tunnel;
                                         with --json it only starts the test, and "status" shows it
  hedioum-client speedtest-stop          end a running speed test
  hedioum-client use ID | remove ID      choose or delete a saved server
  hedioum-client route ID [ROUTE]        show the ways to a saved server, or choose one: auto (the
                                         last one that worked, others when it fails), direct (the
                                         server itself) or relay:NAME (only that relay)
  hedioum-client settings [JSON]         show or change the settings
  hedioum-client update-check            look for a new signed release now; "status" shows it
  hedioum-client update-install          download, verify and install it; the service restarts
  hedioum-client update-rollback         go back to the version before the last update
  hedioum-client diag                    print a report to send for support
  hedioum-client version

With sudo:
  hedioum-client install                 install or upgrade the background service
  hedioum-client uninstall               remove it and restore the network
  hedioum-client repair                  restore the network settings after a failure
  hedioum-client run [--mode proxy]      connect in this window without the service;
                                         the pairing token is read from stdin
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	if err := dispatch(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func dispatch(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print the raw answer")
	name := fs.String("name", "", "server name")
	host := fs.String("host", "", "server address, needed with an old 32-character token")
	code := fs.String("code", "", "code that opens a shared server")
	plain := fs.Bool("plain", false, "share the token itself, readable by anyone")
	own := fs.Bool("own", false, "share the server's own token (full access), not a new user")
	setup := fs.Bool("setup", false, "with add: this app just installed the server")
	uid := fs.Int("uid", 0, "user allowed to control the service")
	owner := fs.String("owner", "", "Windows: the SID of the user allowed to control the service")
	mode := fs.String("mode", client.ModeSystem, "system or proxy")
	iran := fs.Bool("bypass-iran", false, "reach Iranian addresses directly")
	_ = fs.Parse(args)
	arg := fs.Arg(0)

	switch cmd {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	case "version":
		fmt.Println(client.Version)
		return nil
	case "ask": // the Linux window's way to the service and to a new server
		return client.AppAsk(os.Stdin, os.Stdout)
	case "qr":
		return qrCode(os.Stdin, os.Stdout)
	case "read-qr":
		return readQR(os.Stdin, os.Stdout)
	case "engine":
		logTo(os.Stderr)
		return client.EngineMain(os.Stdin, os.Stdout)
	case "helper":
		return runHelper()
	case "run":
		return runForeground(*mode, *iran)
	case "install":
		if *uid == 0 {
			*uid, _ = strconv.Atoi(os.Getenv("SUDO_UID"))
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return install(exe, *uid, *owner)
	case "stop-for-upgrade", "take-over":
		return systemCommand(cmd)
	case "uninstall":
		return client.Uninstall()
	case "repair":
		return repair()
	case "login-item":
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return client.SetLoginItem(home, fs.Arg(1), arg == "on")
	case "diag":
		resp, err := client.Call(client.SocketPath, client.Request{Cmd: cmd})
		if err != nil {
			fmt.Print(client.LocalReport(err))
			return nil
		}
		fmt.Print(resp.Text, resp.Error)
		return nil
	case "status", "up", "down", "probe", "ping", "speedtest-stop", "update-check", "update-install", "update-rollback":
		return call(client.Request{Cmd: cmd}, *asJSON)
	case "speedtest":
		if *asJSON {
			return call(client.Request{Cmd: cmd}, true)
		}
		return speedtest()
	case "use", "remove":
		return call(client.Request{Cmd: cmd, ID: arg}, *asJSON)
	case "route":
		if fs.Arg(1) == "" {
			return showRoutes(arg, *asJSON)
		}
		return call(client.Request{Cmd: cmd, ID: arg, Route: fs.Arg(1)}, *asJSON)
	case "server-check", "server-setup", "server-update", "server-restart":
		return setupServer(cmd)
	case "add":
		tok, err := readToken()
		if err != nil {
			return err
		}
		if client.IsShare(tok) {
			var shared string
			if shared, tok, err = client.OpenShare(tok, *code); err != nil {
				return answerError(err, *asJSON)
			}
			if strings.TrimSpace(*name) == "" {
				*name = shared
			}
		} else if *host != "" {
			if tok, err = client.UpgradeToken(context.Background(), tok, *host); err != nil {
				return answerError(err, *asJSON)
			}
		}
		return call(client.Request{Cmd: cmd, Name: *name, Token: tok, Setup: *setup}, *asJSON)
	case "share":
		return share(arg, *plain, *own, *asJSON)
	case "settings":
		if arg == "" {
			resp, err := client.Call(client.SocketPath, client.Request{Cmd: "status"})
			if err != nil || resp.Status == nil {
				return refusedOr(resp, err)
			}
			return json.NewEncoder(os.Stdout).Encode(resp.Status.Settings)
		}
		// Start from the current settings, so a partial JSON changes only what it names.
		resp, err := client.Call(client.SocketPath, client.Request{Cmd: "status"})
		if err != nil || resp.Status == nil {
			return refusedOr(resp, err)
		}
		s := resp.Status.Settings
		if err := json.Unmarshal([]byte(arg), &s); err != nil {
			return err
		}
		return call(client.Request{Cmd: cmd, Settings: &s}, *asJSON)
	}
	return fmt.Errorf("unknown command %q; try: hedioum-client help", cmd)
}

// readToken takes the token from stdin, never from the arguments, where every user of
// the machine could read it.
func readToken() (string, error) {
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprint(os.Stderr, "Paste the pairing token and press Return: ")
		// A terminal in line mode drops what exceeds 1024 characters of one line; tokens
		// are far shorter.
		return bufio.NewReader(os.Stdin).ReadString('\n')
	}
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
	return string(b), err
}

func logTo(w io.Writer) {
	level := slog.LevelInfo
	if os.Getenv("HEDIOUM_LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})))
}

func runHelper() error {
	if !client.Privileged() {
		return fmt.Errorf("the service must run as root")
	}
	log, err := client.OpenLog(client.LogDir)
	if err != nil {
		return err
	}
	// The engine inherits our stderr; route both through the rotating log.
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	os.Stderr = w
	go func() { _, _ = io.Copy(log, r) }()
	logTo(log)
	slog.Info("service started", "version", client.Version)

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	h, err := client.NewHelper(client.InstallDir, client.LogDir, exe)
	if err != nil {
		slog.Error("cannot start", "err", err)
		return err
	}
	ln, err := client.Listen(client.SocketPath)
	if err != nil {
		slog.Error("cannot listen", "err", err)
		return err
	}
	err = serveHelper(func(ctx context.Context) error { return h.Run(ctx, ln) })
	slog.Info("service stopped", "err", err)
	return err
}

// runForeground is the fallback that needs neither the app nor the service.
func runForeground(mode string, bypassIran bool) error {
	if !client.Privileged() {
		return fmt.Errorf("run this with sudo")
	}
	if resp, err := client.Call(client.SocketPath, client.Request{Cmd: "status"}); err == nil &&
		resp.Status != nil && resp.Status.State != client.StateDisconnected {
		return fmt.Errorf("the background service is already connected; run: hedioum-client down")
	}
	logTo(os.Stderr)
	tok, err := readToken()
	if err != nil {
		return err
	}
	dir := client.RunDir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	s := client.DefaultSettings()
	s.Mode, s.BypassIran = mode, bypassIran
	// Only the service owns the firewall lock; here a lost server keeps the routes.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP, os.Interrupt)
	defer stop()
	last := ""
	return client.RunEngine(ctx, client.EngineConfig{Token: tok, Settings: s, StateDir: dir}, func(ev client.Event) {
		if line := strings.TrimSpace(ev.State + " " + ev.ExitIP + " " + ev.Error); line != last {
			last = line
			fmt.Println(time.Now().Format("15:04:05"), line)
		}
	})
}

// repair works with or without the service, and for both places a journal can be.
func repair() error {
	if !client.Privileged() {
		return fmt.Errorf("run this with sudo")
	}
	if resp, err := client.Call(client.SocketPath, client.Request{Cmd: "repair"}); err == nil && !resp.OK {
		fmt.Fprintln(os.Stderr, "service:", resp.Error)
	}
	for _, d := range []string{client.InstallDir, client.RunDir} {
		if err := client.NewSystem(d).Repair(); err != nil {
			return err
		}
	}
	if err := client.NewKillSwitch(client.InstallDir).Open(); err != nil {
		return err
	}
	fmt.Println("network settings restored")
	return nil
}

// setupServer prints one JSON line per step and a last one with the outcome.
func setupServer(cmd string) error {
	l, err := client.ReadServerLogin(os.Stdin)
	if err != nil {
		return err
	}
	out := json.NewEncoder(os.Stdout)
	ctx := context.Background()
	var ev client.SetupEvent
	step := func(step client.SetupEvent) { _ = out.Encode(step) }
	switch cmd {
	case "server-setup":
		ev = client.SetupServer(ctx, l, step)
	case "server-update":
		ev = client.UpdateServer(ctx, l, step)
	case "server-restart":
		ev = client.RestartServer(ctx, l, step)
	default:
		ev = client.CheckServer(ctx, l)
	}
	if err := out.Encode(ev); err != nil {
		return err
	}
	if ev.Error != "" {
		os.Exit(1)
	}
	return nil
}

// share prints a saved server for another device.
func share(id string, plain, own, asJSON bool) error {
	resp, err := client.Call(client.SocketPath, client.Request{Cmd: "share", ID: id, Owner: own})
	if err != nil {
		return notRunning(err)
	}
	out := struct {
		client.Response
		Share    string `json:"share,omitempty"`
		Passcode string `json:"passcode,omitempty"`
	}{Response: resp, Share: resp.Text}
	out.Text = ""
	if resp.OK && !plain {
		name := ""
		for _, s := range resp.Status.Servers {
			if s.ID == id {
				name = s.Name
			}
		}
		if out.Share, out.Passcode, err = client.SealShare(name, resp.Text); err != nil {
			return answerError(err, asJSON)
		}
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Println(out.Share)
	if out.Passcode != "" {
		fmt.Fprintln(os.Stderr, "code:", out.Passcode)
	}
	return nil
}

// answerError reports a failure that happened before the service was asked.
func answerError(err error, asJSON bool) error {
	if !asJSON {
		return err
	}
	resp, callErr := client.Call(client.SocketPath, client.Request{Cmd: "status"})
	if callErr != nil {
		return notRunning(callErr)
	}
	resp.OK, resp.Error, resp.Code = false, err.Error(), client.ErrorCode(err)
	return json.NewEncoder(os.Stdout).Encode(resp)
}

// refusedOr reports the service's own refusal, or that it does not answer.
func refusedOr(resp client.Response, err error) error {
	if err == nil && resp.Error != "" {
		return errors.New(resp.Error)
	}
	return notRunning(err)
}

func notRunning(err error) error {
	return fmt.Errorf("the background service is not running (%v); install it with: %s", err, installHint)
}

func call(req client.Request, asJSON bool) error {
	resp, err := client.Call(client.SocketPath, req)
	if err != nil {
		return notRunning(err)
	}
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(resp)
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	if resp.Text != "" {
		fmt.Print(resp.Text)
		return nil
	}
	if st := resp.Status; st != nil {
		fmt.Printf("state:   %s\n", st.State)
		if st.Error != "" {
			fmt.Printf("problem: %s\n", st.Error)
		}
		if r := st.Route; r != nil {
			fmt.Printf("route:   %s\n", routeText(r.Kind, r.Name, r.Host))
		}
		if st.ExitIP != "" {
			fmt.Printf("exit ip: %s\npipes:   %d\ntraffic: %d KB in, %d KB out\n", st.ExitIP, st.Pipes, st.Rx>>10, st.Tx>>10)
		}
		if p := st.Ping; p != nil {
			fmt.Printf("ping:    %d ms to the server, %d ms to a web site\n", p.Server, p.Real)
		}
		if sp := st.Speed; sp != nil && !sp.Running {
			printSpeed(sp)
		}
		printUpdate(st.Update)
		for _, s := range st.Servers {
			mark := " "
			if s.ID == st.Active {
				mark = "*"
			}
			via := ""
			if s.Route != "" && s.Route != client.RouteAuto || len(s.Routes) > 1 {
				via = fmt.Sprintf("  [route %s, %d known]", s.Route, len(s.Routes))
			}
			fmt.Printf("%s %s  %s  %s%s\n", mark, s.ID, s.Address, s.Name, via)
		}
	}
	return nil
}

// routeText names a route for people.
func routeText(kind, name, host string) string {
	t := "direct"
	if kind == pairing.RouteRelay {
		t = "relay " + name
	}
	if host != "" {
		t += " (" + host + ")"
	}
	return t
}

// showRoutes lists the ways to saved server id and marks the chosen one.
func showRoutes(id string, asJSON bool) error {
	resp, err := client.Call(client.SocketPath, client.Request{Cmd: "status"})
	if err != nil || resp.Status == nil {
		return refusedOr(resp, err)
	}
	for _, s := range resp.Status.Servers {
		if s.ID != id {
			continue
		}
		if asJSON {
			return json.NewEncoder(os.Stdout).Encode(struct {
				Routes []pairing.Route `json:"routes"`
				Route  string          `json:"route"`
			}{s.Routes, s.Route})
		}
		fmt.Printf("route setting: %s\n", s.Route)
		for _, r := range s.Routes {
			key := "direct"
			if r.Kind == pairing.RouteRelay {
				key = "relay:" + r.Name
			}
			fmt.Printf("  %-20s %s\n", key, routeText(r.Kind, r.Name, r.Host))
		}
		return nil
	}
	return errors.New("unknown server")
}

// speedtest runs a speed test and shows it as it goes; Ctrl-C ends it.
func speedtest() error {
	resp, err := client.Call(client.SocketPath, client.Request{Cmd: "speedtest"})
	if err != nil {
		return notRunning(err)
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)
	started := time.Now().Unix()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	fmt.Println("Testing; this takes about half a minute. Ctrl-C ends it.")
	for seen := false; ; {
		select {
		case <-stop:
			_, _ = client.Call(client.SocketPath, client.Request{Cmd: "speedtest-stop"})
			fmt.Println()
			return nil
		case <-tick.C:
		}
		resp, err := client.Call(client.SocketPath, client.Request{Cmd: "status"})
		if err != nil {
			return notRunning(err)
		}
		if resp.Status == nil || resp.Status.State != client.StateConnected {
			return fmt.Errorf("the connection ended")
		}
		sp := resp.Status.Speed
		if sp == nil {
			if seen {
				return fmt.Errorf("the connection changed; the test stopped")
			}
			continue
		}
		seen = true
		if sp.Running {
			fmt.Printf("\r%-60s", speedPhase(sp))
			continue
		}
		if sp.Done >= started {
			fmt.Printf("\r%-60s\r", "")
			printSpeed(sp)
			return nil
		}
	}
}

func speedPhase(sp *client.SpeedTest) string {
	name, v := sp.Phase, 0.0
	switch sp.Phase {
	case client.PhaseLineDown:
		name, v = "line to the server, download", sp.LineDown
	case client.PhaseLineUp:
		name, v = "line to the server, upload", sp.LineUp
	case client.PhaseTunnelDown:
		name, v = "through the tunnel, download", sp.TunnelDown
	case client.PhaseTunnelUp:
		name, v = "through the tunnel, upload", sp.TunnelUp
	}
	return fmt.Sprintf("%s: %.1f Mbit/s", name, v)
}

func printSpeed(sp *client.SpeedTest) {
	mbit := func(v float64) string {
		if v <= 0 {
			return "-"
		}
		return fmt.Sprintf("%.1f", v)
	}
	fmt.Printf("speed:   line to the server  %s down, %s up Mbit/s (one connection, no limits)\n", mbit(sp.LineDown), mbit(sp.LineUp))
	fmt.Printf("         through the tunnel  %s down, %s up Mbit/s (what applications get now)\n", mbit(sp.TunnelDown), mbit(sp.TunnelUp))
	switch sp.Code {
	case client.SpeedCanceled:
		fmt.Println("         (stopped before the end)")
	case "":
	default:
		fmt.Printf("         problem: %s\n", sp.Error)
	}
}

func printUpdate(u client.UpdateStatus) {
	if !u.Enabled {
		return
	}
	line := ""
	switch {
	case u.State == client.UpdateFailed:
		line = fmt.Sprintf("failed (%s): %s", u.Code, u.Error)
	case u.State == client.UpdateDownloading:
		line = fmt.Sprintf("downloading %s, %d%%", u.Version, u.Progress)
	case u.State != "":
		line = strings.TrimSpace(u.State + " " + u.Version)
	case u.Version != "":
		line = u.Version + " is available: hedioum-client update-install"
	}
	if line != "" {
		fmt.Printf("update:  %s\n", line)
	}
	if u.OfferRollback {
		fmt.Printf("         %s has not connected yet; to go back to %s: hedioum-client update-rollback\n", u.Rollback.From, u.Rollback.To)
	}
}
