package pairing

import "github.com/hedioum/Hedioum-Pool-Tunnel/config"

// DefaultPorts are the public ports setup-foreign gives each mimic unless told otherwise.
var DefaultPorts = map[string]int{
	"ssh": 22, "tls": 443, "https-alt": 8443, "smtp": 587, "imap": 143, "smtps": 465, "imaps": 993,
	"directadmin": 2222, "docker": 5000, "grafana": 3000, "prometheus": 9090,
	"cpanel": 2083, "whm": 2087, "webmail": 2096, "postgres": 5432, "mysql": 3306,
}

// FromForeign rebuilds the pairing token of an already configured foreign node.
func FromForeign(cfg *config.AppConfig, exitIP string) Token {
	t := Token{ExitIP: exitIP, AuthKey: cfg.AuthToken, Persona: cfg.Persona, SNI: cfg.Domain, Endpoints: map[string]int{}}
	for _, m := range cfg.Mimics {
		t.Endpoints[m.Type] = m.Port
		if m.ServerName != "" { // an explicit --tls-servername wins over the domain
			t.SNI = m.ServerName
		}
	}
	if len(t.Endpoints) == 0 { // configs older than v0.7 have a single SSH listener
		port := cfg.ForeignListenPort
		if port == 0 {
			port = DefaultPorts["ssh"]
		}
		t.Endpoints["ssh"] = port
	}
	return t
}
