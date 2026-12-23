package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/persona"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
)

// mimicFlags are the camouflage flags of the servers apps and hubs dial: setup-foreign
// and setup-relay share them.
type mimicFlags struct {
	ports         map[string]*int // mimic type -> public port
	decoyPort     *int
	tlsServerName *string
	persona       *string
	mimics        *string
	domain        *string
	acmeEmail     *string
	decoyStyle    *string
	moveSSH       *bool
	httpDecoyPort *int
}

// mimicPortFlags names each mimic's port flag and its help, in a stable order.
var mimicPortFlags = []struct{ ty, flag, help string }{
	{"ssh", "listen-port", "SSH mimic public port"},
	{"tls", "tls-port", "TLS mimic public port"},
	{"smtp", "smtp-port", "SMTP (STARTTLS) mimic public port"},
	{"imap", "imap-port", "IMAP (STARTTLS) mimic public port"},
	{"smtps", "smtps-port", "SMTPS (implicit TLS) mimic public port"},
	{"imaps", "imaps-port", "IMAPS (implicit TLS) mimic public port"},
	{"directadmin", "directadmin-port", "DirectAdmin panel mimic port"},
	{"https-alt", "https-alt-port", "alt-HTTPS (implicit TLS) mimic port"},
	{"docker", "docker-port", "Docker Registry (implicit TLS) mimic port"},
	{"grafana", "grafana-port", "Grafana (implicit TLS) mimic port"},
	{"prometheus", "prometheus-port", "Prometheus (implicit TLS) mimic port"},
	{"cpanel", "cpanel-port", "cPanel (implicit TLS) mimic port"},
	{"whm", "whm-port", "WHM (implicit TLS) mimic port"},
	{"webmail", "webmail-port", "Webmail (implicit TLS) mimic port"},
	{"postgres", "postgres-port", "PostgreSQL (STARTTLS) mimic port"},
	{"mysql", "mysql-port", "MySQL/MariaDB (STARTTLS) mimic port"},
}

// checkedUpfront are the ports checked even when their mimic is not chosen (as
// setup-foreign always did).
var checkedUpfront = map[string]bool{"ssh": true, "tls": true, "smtp": true, "imap": true, "smtps": true, "imaps": true}

func addMimicFlags(fs *flag.FlagSet) *mimicFlags {
	f := &mimicFlags{ports: map[string]*int{}}
	for _, p := range mimicPortFlags {
		f.ports[p.ty] = fs.Int(p.flag, pairing.DefaultPorts[p.ty], p.help)
	}
	f.decoyPort = fs.Int("decoy-port", 2022, "local decoy sshd port")
	f.tlsServerName = fs.String("tls-servername", "", "TLS SNI/CN (optional)")
	f.persona = fs.String("persona", "auto", "server persona: auto|cpanel|directadmin|devops (picks a coherent SSH+9 mimic set)")
	f.mimics = fs.String("mimics", "", "explicit camouflage set (overrides --persona): comma list or 'all'")
	f.domain = fs.String("domain", "", "real domain for a Let's Encrypt cert (recommended; empty = self-signed)")
	f.acmeEmail = fs.String("acme-email", "", "Let's Encrypt account email (optional)")
	f.decoyStyle = fs.String("decoy-style", "apache", "camouflage persona: apache|directadmin")
	f.moveSSH = fs.Bool("move-ssh", false, "relocate OpenSSH to --decoy-port")
	f.httpDecoyPort = fs.Int("http-decoy-port", 80, "plaintext web decoy port (0 to disable)")
	return f
}

// flagName is the port flag of a mimic type.
func (f *mimicFlags) flagName(ty string) string {
	for _, p := range mimicPortFlags {
		if p.ty == ty {
			return p.flag
		}
	}
	return ty + "-port"
}

// check validates the flags that do not depend on the chosen mimics.
func (f *mimicFlags) check() {
	switch *f.decoyStyle {
	case "apache", "directadmin":
	default:
		fail("--decoy-style must be apache or directadmin")
	}
	if err := validPort(*f.decoyPort); err != nil {
		fail("--decoy-port: %v", err)
	}
	for _, p := range mimicPortFlags {
		if checkedUpfront[p.ty] {
			if err := validPort(*f.ports[p.ty]); err != nil {
				fail("--%s: %v", p.flag, err)
			}
		}
	}
}

// resolve chooses the mimic set: an explicit --mimics wins (power user); otherwise a
// coherent persona (SSH + 9), seeded from seed so the set is deterministic per
// server and spreads across personas fleet-wide. It returns the listeners, the
// types and the persona ("" for an explicit set).
func (f *mimicFlags) resolve(seed string) ([]config.MimicListener, []string, string) {
	var types []string
	var chosen string
	if *f.mimics != "" {
		var err error
		if types, err = expandMimics(*f.mimics); err != nil {
			fail("--mimics: %v", err)
		}
		if cerr := persona.CheckCoherence(types); cerr != nil {
			color.Yellow("[!] %v (an explicit --mimics set — proceeding anyway).", cerr)
		}
	} else {
		chosen = *f.persona
		if chosen == "auto" || chosen == "" {
			chosen = persona.Auto(seed)
		} else if !persona.Known(chosen) {
			fail("--persona must be auto|%s", strings.Join(persona.Names(), "|"))
		}
		var err error
		if types, err = persona.Resolve(chosen, seed); err != nil {
			fail("--persona: %v", err)
		}
	}
	var list []config.MimicListener
	for _, ty := range types {
		p, ok := f.ports[ty]
		if !ok {
			continue
		}
		if err := validPort(*p); err != nil {
			fail("--%s: %v", f.flagName(ty), err)
		}
		if ty == "ssh" {
			if *p != 22 {
				color.Yellow("[!] SSH mimic on port %d: most convincing on 22.", *p)
			}
			list = append(list, config.MimicListener{Type: "ssh", Port: *p, Decoy: fmt.Sprintf("127.0.0.1:%d", *f.decoyPort)})
			continue
		}
		list = append(list, config.MimicListener{Type: ty, Port: *p, ServerName: *f.tlsServerName})
	}
	return list, types, chosen
}

// httpDecoy is the HTTP decoy port to save: -1 for off (a 0 in the config would be
// defaulted back to 80 on load).
func (f *mimicFlags) httpDecoy() int {
	if *f.httpDecoyPort == 0 {
		return -1
	}
	if err := validPort(*f.httpDecoyPort); err != nil {
		fail("--http-decoy-port: %v", err)
	}
	return *f.httpDecoyPort
}

// relocateSSH moves OpenSSH to the decoy port when --move-ssh is set.
func (f *mimicFlags) relocateSSH() {
	if !*f.moveSSH {
		return
	}
	if err := sysutil.ChangeSSHPort(strconv.Itoa(*f.decoyPort)); err != nil {
		color.Red("[x] Failed to relocate OpenSSH to %d: %v", *f.decoyPort, err)
	} else {
		color.Green("[✓] OpenSSH relocated to %d (decoy).", *f.decoyPort)
	}
}

// reportDomain says which certificate the TLS mimics will present.
func reportDomain(domain string) {
	if domain == "" {
		color.Yellow("[!] No domain set: the TLS mimic will use a SELF-SIGNED certificate.")
		color.Yellow("    For much stronger camouflage, point a domain's A/AAAA record at this")
		color.Yellow("    server and re-run with --domain <name> to get a real Let's Encrypt cert.")
	} else {
		color.Green("[✓] Domain %s: a real Let's Encrypt cert will be obtained once DNS points here.", domain)
	}
}
