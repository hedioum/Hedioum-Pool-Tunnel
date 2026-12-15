package tlscert

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadOrCreate(t *testing.T) {
	dir := t.TempDir()

	c1, err := LoadOrCreate(dir, "example-host")
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(c1.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != "example-host" {
		t.Fatalf("CN = %q", leaf.Subject.CommonName)
	}
	// ~10 year validity.
	got := time.Until(leaf.NotAfter)
	if got < 9*365*24*time.Hour || got > 11*365*24*time.Hour {
		t.Fatalf("validity = %v, want ~10y", got)
	}

	// Key file must be 0600.
	info, err := os.Stat(filepath.Join(dir, keyFile))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("key perm = %o, want 0600", perm)
	}

	// Second call loads the SAME cert (idempotent, no regeneration).
	c2, err := LoadOrCreate(dir, "example-host")
	if err != nil {
		t.Fatal(err)
	}
	fp1, _ := LeafFingerprint(&c1)
	fp2, _ := LeafFingerprint(&c2)
	if fp1 != fp2 {
		t.Fatal("cert regenerated on second load (fingerprint changed)")
	}
}

func TestFingerprintDeterministic(t *testing.T) {
	der := []byte("some-der-bytes")
	if Fingerprint(der) != Fingerprint(der) {
		t.Fatal("fingerprint not deterministic")
	}
	if Fingerprint(der) == Fingerprint([]byte("other")) {
		t.Fatal("distinct inputs share a fingerprint")
	}
}

func TestDefaultServerNameIsHostname(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadOrCreate(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	want, _ := os.Hostname()
	if want == "" {
		want = "localhost"
	}
	if leaf.Subject.CommonName != want || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != want {
		t.Fatalf("default CN/SAN = %q/%v, want the hostname %q", leaf.Subject.CommonName, leaf.DNSNames, want)
	}
}

// TestSnakeOilShape (D5): RSA-2048, 3650 days, a 20-byte serial, CN = SAN.
func TestSnakeOilShape(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadOrCreate(dir, "web01.example.net")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	pub, ok := leaf.PublicKey.(*rsa.PublicKey)
	if !ok || pub.N.BitLen() != 2048 {
		t.Fatalf("key = %T, want RSA-2048", leaf.PublicKey)
	}
	if d := leaf.NotAfter.Sub(leaf.NotBefore); d != 3650*24*time.Hour {
		t.Fatalf("lifetime = %v, want 3650 days", d)
	}
	if n := len(leaf.SerialNumber.Bytes()); n < 17 || n > 20 {
		t.Fatalf("serial is %d bytes", n)
	}
	if leaf.Subject.CommonName != "web01.example.net" || leaf.DNSNames[0] != "web01.example.net" {
		t.Fatalf("subject %v, SAN %v", leaf.Subject, leaf.DNSNames)
	}
	// make-ssl-cert's extensions: non-critical CA:FALSE, SAN, SKI; nothing else.
	if leaf.KeyUsage != 0 || len(leaf.ExtKeyUsage) != 0 || len(leaf.AuthorityKeyId) != 0 || len(leaf.SubjectKeyId) != 20 {
		t.Fatalf("extensions: ku=%v eku=%v aki=%x ski=%x", leaf.KeyUsage, leaf.ExtKeyUsage, leaf.AuthorityKeyId, leaf.SubjectKeyId)
	}
	ids := map[string]bool{}
	for _, e := range leaf.Extensions {
		ids[e.Id.String()] = e.Critical
	}
	if len(ids) != 3 {
		t.Fatalf("extensions %v, want basicConstraints, SAN, SKI", ids)
	}
	if crit, ok := ids["2.5.29.19"]; !ok || crit || leaf.IsCA {
		t.Fatalf("basicConstraints present=%v critical=%v ca=%v", ok, crit, leaf.IsCA)
	}
	// Generated once: a second start keeps it.
	again, err := LoadOrCreate(dir, "web01.example.net")
	if err != nil || !bytes.Equal(again.Certificate[0], c.Certificate[0]) {
		t.Fatalf("the new-shape certificate was regenerated: %v", err)
	}
}

// TestRoundOneRSACertReplaced: the Go-shaped RSA certificate of the first
// version is replaced once.
func TestRoundOneRSACertReplaced(t *testing.T) {
	dir := t.TempDir()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	now := time.Now()
	tmpl := x509.Certificate{SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: "h"}, DNSNames: []string{"h"},
		NotBefore: now, NotAfter: now.Add(validFor), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, _ := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	_ = os.WriteFile(filepath.Join(dir, certFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644)
	_ = os.WriteFile(filepath.Join(dir, keyFile), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0600)
	c, err := LoadOrCreate(dir, "h")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(c.Certificate[0], der) {
		t.Fatal("the Go-shaped RSA certificate was kept")
	}
}

// TestLegacyCertReplaced: the ECDSA CN=localhost certificate of v0.11.x is
// replaced; any other existing certificate is kept.
func TestLegacyCertReplaced(t *testing.T) {
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	now := time.Now()
	tmpl := x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(-time.Hour).Add(legacyValidFor)}
	der, _ := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	kder, _ := x509.MarshalECPrivateKey(key)
	_ = os.WriteFile(filepath.Join(dir, certFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644)
	_ = os.WriteFile(filepath.Join(dir, keyFile), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0600)

	c, err := LoadOrCreate(dir, "host.example")
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	if _, ok := leaf.PublicKey.(*rsa.PublicKey); !ok || leaf.Subject.CommonName != "host.example" {
		t.Fatalf("legacy certificate kept: %T %v", leaf.PublicKey, leaf.Subject)
	}

	// A non-legacy ECDSA certificate (e.g. one the operator installed) is kept.
	tmpl.NotAfter = now.Add(90 * 24 * time.Hour)
	der, _ = x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	_ = os.WriteFile(filepath.Join(dir, certFile), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644)
	_ = os.WriteFile(filepath.Join(dir, keyFile), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0600)
	c, err = LoadOrCreate(dir, "host.example")
	if err != nil {
		t.Fatal(err)
	}
	if fp, _ := LeafFingerprint(&c); fp != Fingerprint(der) {
		t.Fatal("an operator's certificate must not be replaced")
	}
}
