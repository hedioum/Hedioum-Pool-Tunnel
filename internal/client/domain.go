package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// A domain gives the server a real Let's Encrypt certificate, which the server obtains
// and renews by itself. Everything here is about not promising one that cannot come.

// Outcomes for the certificate. The tunnel works with either.
const (
	CertReady   = "ready"
	CertPending = "pending" // the server keeps trying
)

var domainForm = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// cleanDomain accepts what people paste (a link, capitals, a final dot) and returns a
// plain host name. The result goes into a root shell script, so the form is strict.
func cleanDomain(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".")
	if s == "" {
		return "", nil
	}
	if len(s) > 253 || !domainForm.MatchString(s) {
		return "", coded(CodeBadDomain, errors.New("not a domain name"))
	}
	return s, nil
}

// lookupScript asks on the server: the answer there is what counts, and the resolver of
// a home line in Iran may lie.
const lookupScript = `
getent ahosts '%s' | awk '{print "points", $1}'
ip -o addr show scope global 2>/dev/null | awk '{sub("/.*", "", $4); print "own", $4}'
true
`

// checkDomain fails unless every address of the domain is this server. One stray IPv6
// address is enough for Let's Encrypt to look in the wrong place.
func (s *server) checkDomain(domain string) error {
	out, err := s.run(25*time.Second, false, fmt.Sprintf(lookupScript, domain))
	if err != nil {
		return fmt.Errorf("%w: %.300s", err, out)
	}
	return domainPoints(out, domain, s.ip)
}

func domainPoints(out, domain, ip string) error {
	own := map[string]bool{ip: true}
	var points []string
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		a, err := netip.ParseAddr(f[1])
		if err != nil {
			continue
		}
		switch addr := a.Unmap().String(); f[0] {
		case "own":
			own[addr] = true
		case "points":
			if !slices.Contains(points, addr) {
				points = append(points, addr)
			}
		}
	}
	if len(points) == 0 {
		return coded(CodeDomainUnset, fmt.Errorf("%s → ?  (%s)", domain, ip))
	}
	for _, p := range points {
		if !own[p] {
			return coded(CodeDomainElsewhere, fmt.Errorf("%s → %s  (%s)", domain, strings.Join(points, ", "), ip))
		}
	}
	return nil
}

// withDomain returns the server's configuration with the domain set and nothing else
// changed, including fields this client does not know.
func withDomain(raw []byte, domain string) ([]byte, error) {
	var typed config.AppConfig
	if err := json.Unmarshal(raw, &typed); err != nil {
		return nil, fmt.Errorf("the server's configuration is damaged: %w", err)
	}
	// Let's Encrypt looks at port 80 or 443 only.
	can := typed.HTTPDecoyPort == 80 || typed.HTTPDecoyPort == 0
	for _, m := range typed.Mimics {
		can = can || m.Port == 443 && m.Type == "tls"
	}
	if !can {
		return nil, coded(CodeNoCertPort, errors.New("the server has neither port 80 nor 443"))
	}
	var cfg map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&cfg); err != nil {
		return nil, err
	}
	cfg["domain"] = domain
	// A name given per port would win over the domain and never match its certificate.
	if mimics, ok := cfg["mimics"].([]any); ok {
		for _, m := range mimics {
			if m, ok := m.(map[string]any); ok && m["server_name"] != nil {
				m["server_name"] = domain
			}
		}
	}
	return json.MarshalIndent(cfg, "", "  ")
}

func (v survey) domain() string {
	var cfg config.AppConfig
	_ = json.Unmarshal(v.config, &cfg)
	return cfg.Domain
}

// setDomain gives a server that is already running a domain. Our SSH session may itself
// run through the tunnel program, so its restart happens after this session has ended,
// and the way back is again a timer on the server.
func (s *server) setDomain(ctx context.Context, l ServerLogin, v survey, emit func(SetupEvent)) SetupEvent {
	if !v.systemd {
		return failed(coded(CodeUnsupported, errors.New("the server does not use systemd")))
	}
	cfg, err := withDomain(v.config, l.Domain)
	if err != nil {
		return failed(err)
	}
	emit(SetupEvent{Step: "configure"})
	part := fmt.Sprintf("CONFIG='%s'\n%s\ndomain\n", base64.StdEncoding.EncodeToString(cfg), setupScript)
	if out, err := s.run(30*time.Second, s.sudo, part); err != nil {
		return failed(withOutput(err, out, l.Password, v.key()))
	}
	emit(SetupEvent{Step: "verify"})
	select { // until the restart is behind us; confirm checks that it really was
	case <-time.After(8 * time.Second):
	case <-ctx.Done():
	}
	ev, err := verify(ctx, l, plan{})
	if err != nil {
		return failed(coded(CodeReverted, fmt.Errorf("%w; the server goes back to its old settings by itself within 3 minutes", err)))
	}
	return ev
}

func (v survey) key() string {
	var cfg config.AppConfig
	_ = json.Unmarshal(v.config, &cfg)
	return cfg.AuthToken
}

// awaitCertificate looks at what the server shows a browser until it is a valid
// certificate for the domain, or gives up waiting.
func awaitCertificate(ctx context.Context, ip string, port int, domain string, limit time.Duration) string {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 8 * time.Second}, Config: &tls.Config{ServerName: domain, MinVersion: tls.VersionTLS12}}
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		if err == nil {
			c.Close()
			return CertReady
		}
		select {
		case <-ctx.Done():
			return CertPending
		case <-time.After(5 * time.Second):
		}
	}
}
