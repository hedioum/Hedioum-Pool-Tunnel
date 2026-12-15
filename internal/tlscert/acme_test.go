package tlscert

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/acme"
)

// TestCertManagerSelfSignedFallback: with no domain, GetCertificate always returns
// the self-signed cert and ACME is not configured.
func TestCertManagerSelfSignedFallback(t *testing.T) {
	cm, err := NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cm.ACMEConfigured() {
		t.Fatal("no domain must mean ACME is not configured")
	}
	c, err := cm.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil || c == nil || len(c.Certificate) == 0 {
		t.Fatalf("expected the self-signed cert, got %v (err %v)", c, err)
	}
	// HTTP/1.1 only (never h2 — the decoys speak HTTP/1.1; h2 would break a browser
	// hitting the decoy).
	if got := cm.NextProtos(); len(got) != 1 || got[0] != "http/1.1" {
		t.Fatalf("NextProtos without ACME = %v, want [http/1.1]", got)
	}
}

// TestCertManagerACMEConfigured: with a domain, the ACME manager exists, ALPN stays
// HTTP/1.1 only, and without a certificate in memory handshakes get the
// self-signed cert (never break).
func TestCertManagerACMEConfigured(t *testing.T) {
	cm, err := newCertManager(t.TempDir(), "example.com", "ops@example.com", "example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if !cm.ACMEConfigured() {
		t.Fatal("a domain must configure ACME")
	}
	if got := cm.NextProtos(); len(got) != 1 || got[0] != "http/1.1" {
		t.Fatalf("NextProtos = %v, want [http/1.1]", got)
	}
	acmeHello := &tls.ClientHelloInfo{ServerName: "example.com", SupportedProtos: []string{acme.ALPNProto}}
	if got := cm.ALPNFor(acmeHello); got != nil {
		t.Fatalf("acme-tls/1 must not be offered while no order runs, got %v", got)
	}
	c, err := cm.GetCertificate(&tls.ClientHelloInfo{ServerName: "example.com"})
	if err != nil || c == nil || len(c.Certificate) == 0 {
		t.Fatalf("pre-activation handshake must fall back to self-signed, got %v (err %v)", c, err)
	}
}

// TestDNSPointsHereUnresolvable: a domain that cannot resolve returns false with an
// explanatory detail (so ACME is not attempted against a dead name).
func TestDNSPointsHereUnresolvable(t *testing.T) {
	ok, detail := dnsPointsHere("nonexistent-host.invalid")
	if ok {
		t.Fatalf("an unresolvable domain must not be treated as pointing here (detail: %s)", detail)
	}
}

// TestLocalPublicIPsExcludesLoopback: the helper must never return loopback or
// private addresses (they would make the DNS check meaningless).
func TestLocalPublicIPsExcludesLoopback(t *testing.T) {
	for _, ip := range localPublicIPs() {
		if ip.IsLoopback() || ip.IsPrivate() || !ip.IsGlobalUnicast() {
			t.Fatalf("localPublicIPs returned a non-public address: %s", ip)
		}
	}
}

// chromeLikeHello is what a browser (or the hub's uTLS client) offers: ECDSA
// support, so autocert would look for the ECDSA certificate.
func chromeLikeHello(sni string) *tls.ClientHelloInfo {
	return &tls.ClientHelloInfo{
		ServerName:       sni,
		SupportedProtos:  []string{"h2", "http/1.1"},
		SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256, tls.PSSWithSHA256, tls.PKCS1WithSHA256},
		SupportedCurves:  []tls.CurveID{tls.X25519, tls.CurveP256},
		CipherSuites:     []uint16{tls.TLS_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
	}
}

// TestHandshakeNeverWaitsOnACME is the live finding L1: with no certificate cached
// and an ACME server that never answers, a handshake must still get a certificate
// at once (the self-signed one), while the background order hangs.
func TestHandshakeNeverWaitsOnACME(t *testing.T) {
	release := make(chan struct{})
	hung := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hung <- struct{}{}:
		default:
		}
		<-release
	}))
	defer srv.Close()
	defer close(release)

	cm, err := newCertManager(t.TempDir(), "example.com", "", "example.com", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = cm.obtain(false) }() // the background order, stuck on the server
	select {
	case <-hung:
	case <-time.After(5 * time.Second):
		t.Fatal("the background order never reached the ACME server")
	}
	start := time.Now()
	c, err := cm.GetCertificate(chromeLikeHello("example.com"))
	if err != nil || c == nil {
		t.Fatalf("GetCertificate: %v %v", c, err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("handshake waited %v on ACME", d)
	}
	if fp, _ := LeafFingerprint(c); fp != cm.selfFP {
		t.Fatal("with no ACME cert in memory the self-signed cert must be served")
	}
}

// writeAutocertEntry stores a certificate for name in autocert's cache format
// (private key PEM, then the certificate PEM) under key.
func writeAutocertEntry(t *testing.T, dir, key, name string, notAfter time.Time, useRSA bool) {
	t.Helper()
	var priv crypto.Signer
	var keyPEM []byte
	if useRSA {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		priv = k
		keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	} else {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		priv = k
		b, _ := x509.MarshalECPrivateKey(k)
		keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: b})
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		t.Fatal(err)
	}
	data := append(keyPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	if err := os.MkdirAll(filepath.Join(dir, "acme"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "acme", key), data, 0600); err != nil {
		t.Fatal(err)
	}
}

// TestCachedCertificateServedAtStart: a valid cached certificate is served from the
// first handshake on, without any ACME traffic; another SNI gets the self-signed one.
func TestCachedCertificateServedAtStart(t *testing.T) {
	for _, useRSA := range []bool{false, true} {
		dir := t.TempDir()
		key := "example.com"
		if useRSA {
			key += "+rsa"
		}
		writeAutocertEntry(t, dir, key, "example.com", time.Now().Add(60*24*time.Hour), useRSA)
		cm, err := newCertManager(dir, "example.com", "", "example.com", "http://127.0.0.1:1/unused")
		if err != nil {
			t.Fatal(err)
		}
		for _, sni := range []string{"example.com", ""} {
			c, _ := cm.GetCertificate(chromeLikeHello(sni))
			if fp, _ := LeafFingerprint(c); fp == cm.selfFP {
				t.Fatalf("rsa=%v sni=%q: the cached certificate must be served", useRSA, sni)
			}
		}
		c, _ := cm.GetCertificate(chromeLikeHello("other.example.org"))
		if fp, _ := LeafFingerprint(c); fp != cm.selfFP {
			t.Fatalf("rsa=%v: another SNI must get the self-signed certificate", useRSA)
		}
		if got := cm.preferRSA(); got != useRSA {
			t.Fatalf("preferRSA = %v with only the rsa=%v entry cached", got, useRSA)
		}
	}
}

// TestExpiredCachedCertificateIgnored: an expired cache entry is never served.
func TestExpiredCachedCertificateIgnored(t *testing.T) {
	dir := t.TempDir()
	writeAutocertEntry(t, dir, "example.com", "example.com", time.Now().Add(-time.Hour), false)
	cm, err := newCertManager(dir, "example.com", "", "example.com", "http://127.0.0.1:1/unused")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cm.GetCertificate(chromeLikeHello("example.com"))
	if fp, _ := LeafFingerprint(c); fp != cm.selfFP {
		t.Fatal("an expired certificate must not be served")
	}
}

// TestBackgroundHelloKeyType: the background hello must ask autocert for the key
// type we intend to serve (an ECDSA-capable hello for ECDSA, none for RSA).
func TestBackgroundHelloKeyType(t *testing.T) {
	hasECDSA := func(h *tls.ClientHelloInfo) bool {
		for _, s := range h.CipherSuites {
			if s == tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256 {
				return true
			}
		}
		return false
	}
	if !hasECDSA(backgroundHello("example.com", false)) {
		t.Fatal("the ECDSA background hello must offer an ECDSA suite")
	}
	if hasECDSA(backgroundHello("example.com", true)) {
		t.Fatal("the RSA background hello must not offer an ECDSA suite")
	}
}

// TestACMEProtoOnlyWithTokenCert: acme-tls/1 is offered exactly when autocert
// holds a token certificate for the name, whoever started the validation (our
// order or autocert's own renewal timer), and refused otherwise.
func TestACMEProtoOnlyWithTokenCert(t *testing.T) {
	dir := t.TempDir()
	cm, err := newCertManager(dir, "example.com", "", "example.com", "http://127.0.0.1:1/dir")
	if err != nil {
		t.Fatal(err)
	}
	hello := &tls.ClientHelloInfo{ServerName: "example.com", SupportedProtos: []string{acme.ALPNProto}}
	if got := cm.ALPNFor(hello); len(got) != 0 {
		t.Fatalf("acme-tls/1 offered with no pending validation: %v", got)
	}
	// A pending validation: autocert keeps the token cert under "<name>+token".
	writeAutocertEntry(t, dir, "example.com+token", "example.com", time.Now().Add(24*time.Hour), false)
	if got := cm.ALPNFor(hello); len(got) != 1 || got[0] != acme.ALPNProto {
		t.Fatalf("acme-tls/1 not offered while a token cert exists: %v", got)
	}
	// A browser-like hello that also lists acme-tls/1 must not reach autocert's
	// issuing path, and still gets the token-less treatment for its name.
	mixed := &tls.ClientHelloInfo{ServerName: "other.example", SupportedProtos: []string{"h2", acme.ALPNProto}}
	if got := cm.ALPNFor(mixed); len(got) != 0 {
		t.Fatalf("acme-tls/1 offered for a name without a token cert: %v", got)
	}
	start := time.Now()
	if c, err := cm.GetCertificate(mixed); err != nil || c == nil {
		t.Fatalf("GetCertificate: %v %v", c, err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("GetCertificate waited %v", d)
	}
}
