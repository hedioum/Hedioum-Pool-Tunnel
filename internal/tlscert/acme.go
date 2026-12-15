package tlscert

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

// CertManager decides, per TLS handshake, which certificate the mimic presents:
//
//   - If a Domain is configured, a Let's Encrypt certificate is obtained and renewed
//     via ACME in the background, and served once it exists (from memory).
//   - Otherwise (no domain, no certificate yet, or any ACME failure) the self-signed
//     certificate is served.
//
// The handshake path never talks to Let's Encrypt and never waits for an order:
// it only reads a certificate that is already in memory. Issuance and renewal run
// in a background loop. The only exception is the acme-tls/1 validation handshake,
// whose token certificate autocert keeps in memory.
type CertManager struct {
	selfSigned tls.Certificate
	selfFP     [32]byte
	domain     string

	mgr *autocert.Manager // nil when no domain is configured

	mu   sync.RWMutex
	acme *tls.Certificate // the Let's Encrypt cert served to clients (nil until obtained)

}

// renewBefore is how long before expiry the background loop asks autocert for a
// fresh certificate (autocert itself renews 30 days ahead).
const renewBefore = 30 * 24 * time.Hour

// NewCertManager always loads/creates the self-signed fallback. If domain != "" it
// prepares an ACME manager, serves a cached certificate at once when one exists,
// and starts the background loop that obtains and renews it.
func NewCertManager(dir, domain, email, serverName string) (*CertManager, error) {
	cm, err := newCertManager(dir, domain, email, serverName, "")
	if err != nil {
		return nil, err
	}
	if cm.mgr != nil {
		go cm.activateWhenDNSReady()
	}
	return cm, nil
}

// newCertManager builds the manager without starting the background loop.
// directoryURL overrides the ACME directory (tests); "" means Let's Encrypt.
func newCertManager(dir, domain, email, serverName, directoryURL string) (*CertManager, error) {
	self, err := LoadOrCreate(dir, serverName)
	if err != nil {
		return nil, err
	}
	fp, err := LeafFingerprint(&self)
	if err != nil {
		return nil, err
	}
	cm := &CertManager{selfSigned: self, selfFP: fp, domain: domain}

	if domain == "" {
		slog.Warn("TLS mimic using a self-signed certificate — set a domain for a real Let's Encrypt cert (much harder to fingerprint)")
		return cm, nil
	}

	cm.mgr = &autocert.Manager{
		Cache:      autocert.DirCache(filepath.Join(dir, "acme")),
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(domain),
		Email:      email,
	}
	if directoryURL != "" {
		cm.mgr.Client = &acme.Client{DirectoryURL: directoryURL}
	}
	if c, kind := cm.loadCached(); c != nil {
		cm.setACME(c)
		slog.Info("serving the cached Let's Encrypt certificate", "domain", domain, "key", kind, "not_after", c.Leaf.NotAfter.Format(time.DateOnly))
	}
	return cm, nil
}

// GetCertificate is the tls.Config callback. It never blocks on ACME: an
// acme-tls/1 validation handshake gets autocert's in-memory token cert; every
// other handshake gets the in-memory Let's Encrypt cert when there is a valid one
// for the requested name, otherwise the self-signed cert.
func (cm *CertManager) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if cm.mgr != nil && offersACMEProto(hello) {
		// autocert answers a token-cert request from memory or its disk cache; it
		// does not start an order here.
		if c := cm.tokenCert(hello); c != nil {
			return c, nil
		}
		return &cm.selfSigned, nil
	}
	if c := cm.current(); c != nil {
		// Same rule as before: a hello for another name gets the self-signed cert,
		// one without SNI gets the real one.
		if hello.ServerName == "" || strings.EqualFold(strings.TrimSuffix(hello.ServerName, "."), cm.domain) {
			return c, nil
		}
	}
	return &cm.selfSigned, nil
}

// current returns the in-memory ACME certificate if it is still valid.
func (cm *CertManager) current() *tls.Certificate {
	cm.mu.RLock()
	c := cm.acme
	cm.mu.RUnlock()
	if c == nil || c.Leaf == nil || time.Now().After(c.Leaf.NotAfter) {
		return nil
	}
	return c
}

func (cm *CertManager) setACME(c *tls.Certificate) {
	cm.mu.Lock()
	cm.acme = c
	cm.mu.Unlock()
}

func offersACMEProto(hello *tls.ClientHelloInfo) bool {
	for _, p := range hello.SupportedProtos {
		if p == acme.ALPNProto {
			return true
		}
	}
	return false
}

// SelfSignedFingerprint returns the fallback cert's leaf fingerprint.
func (cm *CertManager) SelfSignedFingerprint() [32]byte { return cm.selfFP }

// ACMEConfigured reports whether a domain-backed ACME manager exists, so callers
// can wire the HTTP-01 handler.
func (cm *CertManager) ACMEConfigured() bool { return cm.mgr != nil }

// NextProtos returns the ALPN protocols every handshake may select: HTTP/1.1 only
// (the decoys speak HTTP/1.1; h2 would break a real browser hitting the decoy).
func (cm *CertManager) NextProtos() []string { return []string{"http/1.1"} }

// ALPNFor returns extra ALPN protocols for one hello: acme-tls/1, but only when
// autocert holds a TLS-ALPN-01 token certificate for the hello's name, that is
// while a validation for it is pending (an order of ours or one of autocert's own
// renewals), so a prober cannot use it to spot an autocert server.
func (cm *CertManager) ALPNFor(hello *tls.ClientHelloInfo) []string {
	if cm.mgr != nil && offersACMEProto(hello) && cm.tokenCert(hello) != nil {
		return []string{acme.ALPNProto}
	}
	return nil
}

// tokenCert returns autocert's TLS-ALPN-01 token certificate for the hello's
// name, or nil. autocert treats a hello as a validation request only when
// acme-tls/1 is its sole protocol; asking with exactly that keeps every other
// hello away from autocert's issuing path (which blocks on the CA).
func (cm *CertManager) tokenCert(hello *tls.ClientHelloInfo) *tls.Certificate {
	if hello.ServerName == "" {
		return nil
	}
	q := &tls.ClientHelloInfo{ServerName: hello.ServerName, SupportedProtos: []string{acme.ALPNProto}}
	c, err := cm.mgr.GetCertificate(q)
	if err != nil {
		return nil
	}
	return c
}

// HTTPChallengeHandler wraps the given fallback with autocert's HTTP-01 handler
// (serving /.well-known/acme-challenge/...). Returns fallback unchanged if no ACME.
func (cm *CertManager) HTTPChallengeHandler(fallback http.Handler) http.Handler {
	if cm.mgr == nil {
		return fallback
	}
	return cm.mgr.HTTPHandler(fallback)
}

// activateWhenDNSReady waits until the domain resolves to this server, then runs
// the obtain/renew loop. This avoids hammering Let's Encrypt's rate limits with
// orders that cannot possibly pass. A cached certificate is served meanwhile.
func (cm *CertManager) activateWhenDNSReady() {
	backoff := 15 * time.Second
	for {
		ok, detail := dnsPointsHere(cm.domain)
		if ok {
			slog.Info("domain resolves to this server; enabling ACME", "domain", cm.domain, "detail", detail)
			cm.warmAndRenew()
			return
		}
		slog.Warn("domain does not point here yet; re-checking (no ACME attempt)", "domain", cm.domain, "detail", detail, "retry_in", backoff.String())
		time.Sleep(backoff)
		if backoff < 10*time.Minute {
			backoff *= 2
		}
	}
}

// warmAndRenew obtains the certificate (with backoff on failure) and then checks
// it twice a day, so renewal happens well before expiry. Failures are logged and
// never affect handshakes: they keep the last good certificate or the
// self-signed one.
func (cm *CertManager) warmAndRenew() {
	rsaKey := cm.preferRSA()
	backoff := 30 * time.Second
	for {
		c, err := cm.obtain(rsaKey)
		if err == nil {
			cm.setACME(c)
			slog.Info("ACME certificate ready", "domain", cm.domain, "key", keyKind(c), "not_after", c.Leaf.NotAfter.Format(time.DateOnly))
			break
		}
		if cm.current() != nil {
			slog.Warn("ACME order failed; the cached certificate is still served", "domain", cm.domain, "err", err, "retry_in", backoff.String())
		} else {
			slog.Warn("ACME order failed; serving the self-signed certificate meanwhile", "domain", cm.domain, "err", err, "retry_in", backoff.String())
		}
		time.Sleep(backoff)
		if backoff < 30*time.Minute {
			backoff *= 2
		}
	}
	ticker := time.NewTicker(12 * time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		c, err := cm.obtain(rsaKey)
		if err != nil {
			slog.Warn("ACME renew check failed; the current certificate is kept until it expires", "domain", cm.domain, "err", err)
			continue
		}
		cm.setACME(c)
	}
}

// obtain asks autocert for the domain certificate of the given key type: it comes
// from autocert's memory or disk cache, or from a new order. It runs only in the
// background loop.
func (cm *CertManager) obtain(rsaKey bool) (*tls.Certificate, error) {
	if cm.mgr == nil {
		return nil, fmt.Errorf("acme manager not configured")
	}
	c, err := cm.mgr.GetCertificate(backgroundHello(cm.domain, rsaKey))
	if err != nil {
		return nil, err
	}
	if c.Leaf == nil {
		if len(c.Certificate) == 0 {
			return nil, fmt.Errorf("acme: empty certificate")
		}
		leaf, err := x509.ParseCertificate(c.Certificate[0])
		if err != nil {
			return nil, err
		}
		c.Leaf = leaf
	}
	return c, nil
}

// backgroundHello is the hello the background loop presents to autocert. autocert
// picks the key type from the hello, so it must describe the type we serve: a
// hello without ECDSA support makes autocert fetch an RSA certificate, which is
// what an earlier version did by mistake (it then ordered the ECDSA one inside a
// client's handshake).
func backgroundHello(domain string, rsaKey bool) *tls.ClientHelloInfo {
	h := &tls.ClientHelloInfo{ServerName: domain, SupportedProtos: []string{"http/1.1"}}
	if rsaKey {
		h.SignatureSchemes = []tls.SignatureScheme{tls.PSSWithSHA256, tls.PKCS1WithSHA256}
		h.CipherSuites = []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}
	} else {
		h.SignatureSchemes = []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256, tls.PSSWithSHA256}
		h.SupportedCurves = []tls.CurveID{tls.X25519, tls.CurveP256}
		h.CipherSuites = []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}
	}
	return h
}

// preferRSA reports whether the cache holds only an RSA certificate. Then that one
// is kept (renewed by autocert) instead of ordering a second, ECDSA certificate.
func (cm *CertManager) preferRSA() bool {
	if _, err := cm.readCache(cm.domain); err == nil {
		return false
	}
	_, err := cm.readCache(cm.domain + "+rsa")
	return err == nil
}

// loadCached returns a still-valid certificate from autocert's disk cache (ECDSA
// first, then RSA) without any network access.
func (cm *CertManager) loadCached() (*tls.Certificate, string) {
	for _, key := range []string{cm.domain, cm.domain + "+rsa"} {
		c, err := cm.readCache(key)
		if err != nil {
			continue
		}
		if time.Now().Before(c.Leaf.NotAfter) {
			return c, keyKind(c)
		}
	}
	return nil, ""
}

// readCache parses one autocert cache entry (private key PEM followed by the
// certificate chain PEM).
func (cm *CertManager) readCache(key string) (*tls.Certificate, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := cm.mgr.Cache.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(data, data)
	if err != nil {
		return nil, err
	}
	if c.Leaf == nil {
		if c.Leaf, err = x509.ParseCertificate(c.Certificate[0]); err != nil {
			return nil, err
		}
	}
	if err := c.Leaf.VerifyHostname(cm.domain); err != nil {
		return nil, err
	}
	return &c, nil
}

func keyKind(c *tls.Certificate) string {
	switch c.PrivateKey.(type) {
	case *ecdsa.PrivateKey:
		return "ecdsa"
	case *rsa.PrivateKey:
		return "rsa"
	}
	return "unknown"
}

// dnsPointsHere reports whether the domain's A/AAAA records include one of this
// server's public IPs. If the server has no determinable public IP (e.g. behind
// NAT) it does not block ACME — it returns true with an explanatory detail.
func dnsPointsHere(domain string) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", domain)
	if err != nil {
		return false, "DNS lookup failed: " + err.Error()
	}
	local := localPublicIPs()
	if len(local) == 0 {
		return true, "could not determine this server's public IP; proceeding without the DNS check"
	}
	for _, dip := range ips {
		for _, lip := range local {
			if dip.Equal(lip) {
				return true, "matched " + dip.String()
			}
		}
	}
	return false, fmt.Sprintf("domain resolves to %v, server public IPs are %v", ips, local)
}

// localPublicIPs returns the machine's globally-routable unicast addresses (IPv4
// and IPv6), used to verify the domain points at us.
func localPublicIPs() []net.IP {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []net.IP
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
			continue
		}
		out = append(out, ip)
	}
	return out
}
