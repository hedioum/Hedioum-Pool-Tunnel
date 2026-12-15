package mimic

// Family groups mimic types by how the client connects.
type Family int

const (
	// FamilySSH is the SSH mimic (banner + securestream).
	FamilySSH Family = iota
	// FamilyTLS is implicit TLS from the first byte (web, panels, smtps, imaps).
	FamilyTLS
	// FamilySTARTTLS is a plaintext prologue that upgrades to TLS.
	FamilySTARTTLS
)

// TypeInfo describes one mimic type: the single place the hub, the egress and
// the CLI take a type's client family, default port and dial order from.
type TypeInfo struct {
	Name        string
	Family      Family
	DefaultPort int
	// DialRank orders fallback dials by how likely the port is to be reachable
	// from a censored network: 443/8443 first, ssh last (most often blocked).
	DialRank int
	Hello    HelloProfile
}

var registry = []TypeInfo{
	{"ssh", FamilySSH, 22, 5, HelloBrowser},
	{"tls", FamilyTLS, 443, 0, HelloBrowser},
	{"https-alt", FamilyTLS, 8443, 1, HelloBrowser},
	{"smtp", FamilySTARTTLS, 587, 3, HelloMail},
	{"imap", FamilySTARTTLS, 143, 3, HelloMail},
	{"smtps", FamilyTLS, 465, 2, HelloMail},
	{"imaps", FamilyTLS, 993, 2, HelloMail},
	{"directadmin", FamilyTLS, 2222, 2, HelloBrowser},
	{"docker", FamilyTLS, 5000, 2, HelloBrowser},
	{"grafana", FamilyTLS, 3000, 2, HelloBrowser},
	{"prometheus", FamilyTLS, 9090, 2, HelloBrowser},
	{"cpanel", FamilyTLS, 2083, 2, HelloBrowser},
	{"whm", FamilyTLS, 2087, 2, HelloBrowser},
	{"webmail", FamilyTLS, 2096, 2, HelloBrowser},
	{"postgres", FamilySTARTTLS, 5432, 4, HelloDatabase},
	{"mysql", FamilySTARTTLS, 3306, 4, HelloDatabase},
}

// LookupType returns the description of a mimic type.
func LookupType(name string) (TypeInfo, bool) {
	for _, t := range registry {
		if t.Name == name {
			return t, true
		}
	}
	return TypeInfo{}, false
}

// TypeNames lists every mimic type in the canonical order.
func TypeNames() []string {
	out := make([]string, len(registry))
	for i, t := range registry {
		out[i] = t.Name
	}
	return out
}

// DefaultPorts maps every mimic type to its conventional port.
func DefaultPorts() map[string]int {
	out := make(map[string]int, len(registry))
	for _, t := range registry {
		out[t.Name] = t.DefaultPort
	}
	return out
}
