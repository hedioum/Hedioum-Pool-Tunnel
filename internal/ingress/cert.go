package ingress

import (
	"crypto/sha256"
	"crypto/x509"
	"net"
)

// certState is what the pipes learned about the server's certificate. The tunnel does
// not depend on it; it only tells the user whether their domain works.
type certState struct {
	fp    [32]byte
	state string // "valid", "invalid" or "" while unknown
}

// certSeen returns what looks at the certificate of a pipe to a server named domain. It
// costs no connection of its own, which would look different from the pipes.
func (d *endpointDialer) certSeen(domain string) func([]*x509.Certificate) {
	if domain == "" || net.ParseIP(domain) != nil {
		return nil
	}
	return func(chain []*x509.Certificate) {
		fp := sha256.Sum256(chain[0].Raw)
		d.mu.Lock()
		known := d.cert.fp == fp
		d.cert.fp = fp
		d.mu.Unlock()
		if known {
			return
		}
		// The system's verifier may take its time; the pipe does not wait for it.
		go func() {
			inter := x509.NewCertPool()
			for _, c := range chain[1:] {
				inter.AddCert(c)
			}
			state := "valid"
			if _, err := chain[0].Verify(x509.VerifyOptions{DNSName: domain, Intermediates: inter, Roots: certRoots}); err != nil {
				state = "invalid"
			}
			d.mu.Lock()
			if d.cert.fp == fp {
				d.cert.state = state
			}
			d.mu.Unlock()
		}()
	}
}

var certRoots *x509.CertPool // nil: the system's; set by tests

// Cert reports whether the server's certificate is valid for its domain.
func (h *LocalHub) Cert() string {
	d := h.cur.Load().dialer
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cert.state
}
