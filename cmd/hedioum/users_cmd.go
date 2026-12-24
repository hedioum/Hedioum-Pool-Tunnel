package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/fatih/color"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

const usersHelp = `Users: people who connect with a key of their own (foreign only).

  hedioum-tunnel users [list]
  hedioum-tunnel users add NAME [--quota 50G] [--days 30 | --expires 2027-01-31] [--devices 2] [--routes all|relay|direct] [--relays a,b|all|none] [--public-ip IP]
  hedioum-tunnel users show NAME [--public-ip IP] [--no-qr]   print the user's pairing token and QR code
  hedioum-tunnel users set NAME [--quota 50G|none] [--days N | --expires LAST-DAY|never] [--devices N] [--routes all|relay|direct] [--relays a,b|all|none] [--disable | --enable]
                                              (users edit is the same as users set)
  hedioum-tunnel users remove NAME            the user's token stops working at once
  hedioum-tunnel users reset-key NAME         a new token; the old one stops working
  hedioum-tunnel users reset-usage NAME       start counting the user's traffic from zero

A user's token works in every Hedioum app, like the server's own token, but never
changes how the server looks, and can be limited or removed alone. --quota counts
both directions together (K, M, G, T; 1G = 1024 MiB). --expires names the last day
the user works (UTC). --devices limits how many devices use the user at once. Apps
of v0.13+ name their device, so devices behind one address (a relay, a home router)
count apart; older apps are counted by address (/24 or /64). A device that went
quiet stops counting after a minute. --routes says how the user may reach the server
when it has relays (hedioum-tunnel relays): all (the default: this server and every
relay), relay (only through relays: the token never names this server, and the user's
key does not open it directly) or direct (never through a relay). --relays names the
relays the user may come through: all (the default, relays added later too), none, or
some by name; only those get the user's key and appear in the token. The running server
picks the changes up within seconds, without a restart.
`

func cmdUsers(args []string) {
	op := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		op, args = args[0], args[1:]
	}
	if op == "help" || op == "-h" || op == "--help" {
		fmt.Print(usersHelp)
		return
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fail("cannot read the configuration (run as root): %v", err)
	}
	if cfg.Role != "foreign" {
		fail("users live on a foreign server; this machine is not one")
	}
	book, err := users.LoadBook(cfg.AuthToken)
	if err != nil {
		fail("%v", err)
	}
	if book.Relays, err = config.LoadRelays(); err != nil {
		fail("%v", err)
	}
	switch op {
	case "list", "ls":
		listUsers(book)
	case "add":
		name, fs, lim, pub, noQR := userFlags("add", args)
		u, err := book.Add(name, lim.limits(fs))
		saveBook(book, err)
		color.Green("[✓] User %s added.", u.Name)
		printUserToken(cfg, u, *pub, !*noQR)
	case "show":
		name, _, _, pub, noQR := userFlags("show", args)
		i := config.UserIndex(book.Users, name)
		if i < 0 {
			fail("no user called %q", name)
		}
		printUserToken(cfg, book.Users[i], *pub, !*noQR)
	case "set", "edit":
		name, fs, lim, _, _ := userFlags("set", args)
		u, err := book.Set(name, lim.limits(fs))
		saveBook(book, err)
		color.Green("[✓] User %s: %s.", u.Name, describeLimits(u, book.Relays))
	case "remove", "rm", "delete":
		name, _, _, _, _ := userFlags("remove", args)
		saveBook(book, book.Remove(name))
		color.Green("[✓] User %s removed; their token no longer works.", name)
	case "reset-key":
		name, _, _, pub, noQR := userFlags("reset-key", args)
		u, err := book.ResetKey(name)
		saveBook(book, err)
		color.Green("[✓] User %s has a new key; the old token no longer works.", u.Name)
		printUserToken(cfg, u, *pub, !*noQR)
	case "reset-usage":
		name, _, _, _, _ := userFlags("reset-usage", args)
		_, err := book.ResetUsage(name)
		saveBook(book, err)
		color.Green("[✓] The traffic of %s counts from zero again.", name)
	default:
		color.Red("[x] Unknown users command %q", op)
		fmt.Print(usersHelp)
		os.Exit(2)
	}
}

func saveBook(book *users.Book, err error) {
	if err == nil {
		err = book.Save()
	}
	if err != nil {
		fail("%v", err)
	}
}

// limitFlags are the limit flags as typed; only the ones given change.
type limitFlags struct {
	quota, expires, days *string
	devices              *int
	disable, enable      *bool
	routes               *string
	relays               *string
}

func userFlags(op string, args []string) (name string, fs *flag.FlagSet, lim limitFlags, publicIP *string, noQR *bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fail("users %s needs a user name (see 'hedioum-tunnel users help')", op)
	}
	name, args = args[0], args[1:]
	fs = flag.NewFlagSet("users "+op, flag.ExitOnError)
	lim.quota = fs.String("quota", "", "traffic allowed, both ways together: 50G, 500M, none")
	lim.days = fs.String("days", "", "days from now until the user stops working")
	lim.expires = fs.String("expires", "", "last day the user works (YYYY-MM-DD, UTC), or never")
	lim.devices = fs.Int("devices", -1, "devices (addresses) at once; 0 = no limit")
	lim.disable = fs.Bool("disable", false, "stop the user without removing them")
	lim.enable = fs.Bool("enable", false, "let a disabled user in again")
	lim.routes = fs.String("routes", "", "how the user reaches the server: all, relay (relays only) or direct")
	lim.relays = fs.String("relays", "", "the relays the user may come through: a,b (names), all (later ones too) or none")
	publicIP = fs.String("public-ip", "", "this server's public IP for the token (auto-detected if empty)")
	noQR = fs.Bool("no-qr", false, "print only the token")
	_ = fs.Parse(args)
	if fs.NArg() > 0 {
		fail("unexpected %q (flags go after the name)", strings.Join(fs.Args(), " "))
	}
	return name, fs, lim, publicIP, noQR
}

func (lf limitFlags) limits(fs *flag.FlagSet) users.Limits {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	var l users.Limits
	if set["quota"] {
		q, err := parseQuota(*lf.quota)
		if err != nil {
			fail("--quota: %v", err)
		}
		l.QuotaBytes = &q
	}
	if set["days"] && set["expires"] {
		fail("give --days or --expires, not both")
	}
	if set["days"] {
		d, err := strconv.Atoi(*lf.days)
		if err != nil || d < 1 || d > 36500 {
			fail("--days: a whole number of days, 1 or more")
		}
		t := time.Now().UTC().Add(time.Duration(d) * 24 * time.Hour).Truncate(time.Second)
		l.Expires = &t
	}
	if set["expires"] {
		var t time.Time
		if v := strings.ToLower(*lf.expires); v != "never" && v != "none" {
			var err error
			if t, err = time.Parse("2006-01-02", *lf.expires); err != nil {
				fail("--expires: a date like 2027-01-31, or never")
			}
			t = t.Add(24 * time.Hour) // the user works through that whole day (UTC)
		}
		l.Expires = &t
	}
	if set["devices"] {
		if *lf.devices < 0 {
			fail("--devices cannot be negative")
		}
		l.MaxDevices = lf.devices
	}
	if *lf.disable && *lf.enable {
		fail("give --disable or --enable, not both")
	}
	if *lf.disable || *lf.enable {
		v := *lf.disable
		l.Disabled = &v
	}
	if set["routes"] {
		r, err := parseRoutes(*lf.routes)
		if err != nil {
			fail("--routes: %v", err)
		}
		l.Routes = &r
	}
	if set["relays"] {
		l.Relays, l.AllRelays = parseRelayList(*lf.relays)
	}
	return l
}

// parseRelayList reads --relays: all, none, or a comma list of relay names.
func parseRelayList(s string) (*[]string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "all", "*":
		return nil, true
	case "none", "":
		none := []string{}
		return &none, false
	}
	list := splitList(s)
	return &list, false
}

// relaysLabel is a user's relays as the list shows them.
func relaysLabel(u config.User, relays []config.Relay) string {
	if u.Routes == config.RoutesDirect {
		return "-"
	}
	names, all := users.RelayNames(u, relays)
	if all {
		return "all"
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ",")
}

// noRelayAssigned reports whether u may use relays and the server has some, but none
// is u's (--relays none, or only relays since removed).
func noRelayAssigned(u config.User, relays []config.Relay) bool {
	if u.Routes == config.RoutesDirect || len(relays) == 0 {
		return false
	}
	names, all := users.RelayNames(u, relays)
	return !all && len(names) == 0
}

// parseQuota reads 50G, 500M, 1.5T, 0 or none (binary units).
func parseQuota(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" || s == "0" || s == "NONE" || s == "UNLIMITED" {
		return 0, nil
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "B"), "I")
	mult := map[byte]float64{'K': 1 << 10, 'M': 1 << 20, 'G': 1 << 30, 'T': 1 << 40}
	m, ok := mult[s[len(s)-1]]
	if !ok {
		return 0, errors.New("use a size like 500M, 50G or 1T, or none")
	}
	v, err := strconv.ParseFloat(s[:len(s)-1], 64)
	if err != nil || v <= 0 || v*m > 1<<62 {
		return 0, errors.New("use a size like 500M, 50G or 1T, or none")
	}
	return int64(v * m), nil
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func describeLimits(u config.User, relays []config.Relay) string {
	var parts []string
	if u.Disabled {
		parts = append(parts, "disabled")
	}
	if u.QuotaBytes > 0 {
		parts = append(parts, "quota "+humanBytes(u.QuotaBytes))
	}
	if !u.Expires.IsZero() {
		parts = append(parts, "until "+u.Expires.UTC().Format("2006-01-02 15:04")+" UTC")
	}
	if u.MaxDevices > 0 {
		parts = append(parts, fmt.Sprintf("%d device(s)", u.MaxDevices))
	}
	if u.Routes != config.RoutesAll {
		parts = append(parts, u.Routes+" routes only")
	}
	if len(relays) > 0 && u.Routes != config.RoutesDirect {
		parts = append(parts, "relays: "+relaysLabel(u, relays))
	}
	if len(parts) == 0 {
		return "no limits"
	}
	return strings.Join(parts, ", ")
}

// usageFile reads what the running server last saved (at most a minute old).
func usageFile() map[string]struct {
	Up       int64 `json:"up"`
	Down     int64 `json:"down"`
	LastSeen int64 `json:"last_seen"`
} {
	out := map[string]struct {
		Up       int64 `json:"up"`
		Down     int64 `json:"down"`
		LastSeen int64 `json:"last_seen"`
	}{}
	if b, err := os.ReadFile(filepath.Join(config.UsersDir(), "usage.json")); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func listUsers(book *users.Book) {
	if len(book.Users) == 0 {
		fmt.Println("No users yet. Add one with: hedioum-tunnel users add NAME")
		return
	}
	use := usageFile()
	now := time.Now()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tUSED\tQUOTA\tEXPIRES\tDEVICES\tROUTES\tRELAYS\tLAST SEEN")
	for _, u := range book.Users {
		us := use[u.Name]
		used := us.Up + us.Down
		state := "ok"
		switch {
		case u.Disabled:
			state = "disabled"
		case !u.Expires.IsZero() && !now.Before(u.Expires):
			state = "expired"
		case u.QuotaBytes > 0 && used >= u.QuotaBytes:
			state = "quota used up"
		}
		quota, expires, devices, seen := "-", "-", "-", "never"
		if u.QuotaBytes > 0 {
			quota = humanBytes(u.QuotaBytes)
		}
		if !u.Expires.IsZero() {
			expires = u.Expires.UTC().Format("2006-01-02 15:04")
		}
		if u.MaxDevices > 0 {
			devices = strconv.Itoa(u.MaxDevices)
		}
		if us.LastSeen > 0 {
			seen = time.Unix(us.LastSeen, 0).UTC().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", u.Name, state, humanBytes(used), quota, expires, devices, routesLabel(u.Routes), relaysLabel(u, book.Relays), seen)
	}
	_ = w.Flush()
	fmt.Println("\nUsage is what the server saved last (at most a minute old).")
}

func printUserToken(cfg *config.AppConfig, u config.User, publicIP string, qr bool) {
	relays, err := config.LoadRelays()
	if err != nil {
		fail("%v", err)
	}
	token, err := userToken(cfg, u, publicIPOr(publicIP), relays)
	if err != nil {
		color.Yellow("\n[!] No token for %s yet: %v", u.Name, err)
		return
	}
	fmt.Printf("\nLimits: %s\n", describeLimits(u, relays))
	if noRelayAssigned(u, relays) {
		color.Yellow("[!] This user has no relay assigned: the token names the direct route only (give some with: hedioum-tunnel users set %s --relays NAMES|all).", u.Name)
	}
	fmt.Printf("\nPairing token of %s (paste it in the app, or scan the QR code):\n\n%s\n", u.Name, token)
	if qr {
		if art, err := qrArt(token); err == nil {
			fmt.Println()
			fmt.Print(art)
		}
	}
}

// qrArt draws a QR code with half blocks, two rows of modules per line, dark on light.
func qrArt(text string) (string, error) {
	m, err := qrcode.NewQRCodeWriter().Encode(text, gozxing.BarcodeFormat_QR_CODE, 0, 0,
		map[gozxing.EncodeHintType]any{gozxing.EncodeHintType_MARGIN: 2})
	if err != nil {
		return "", err
	}
	w, h := m.GetWidth(), m.GetHeight()
	var b strings.Builder
	for y := 0; y < h; y += 2 {
		for x := 0; x < w; x++ {
			top := m.Get(x, y)
			bottom := y+1 < h && m.Get(x, y+1)
			switch {
			case top && bottom:
				b.WriteRune(' ')
			case top:
				b.WriteRune('▄')
			case bottom:
				b.WriteRune('▀')
			default:
				b.WriteRune('█')
			}
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}
