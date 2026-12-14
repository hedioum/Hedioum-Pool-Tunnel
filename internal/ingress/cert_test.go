package ingress

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"math/big"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

func TestCertState(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"panel.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	certRoots = x509.NewCertPool()
	certRoots.AddCert(leaf)
	defer func() { certRoots = nil }()
	for domain, want := range map[string]string{"panel.example.com": "valid", "other.example.com": "invalid"} {
		d := newEndpointDialer(config.ForeignNode{})
		d.certSeen(domain)([]*x509.Certificate{leaf})
		got := ""
		for range 200 {
			d.mu.Lock()
			got = d.cert.state
			d.mu.Unlock()
			if got != "" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", domain, got, want)
		}
	}
	d := newEndpointDialer(config.ForeignNode{})
	if d.certSeen("") != nil || d.certSeen("203.0.113.1") != nil {
		t.Error("looks at certificates without a domain")
	}
}
