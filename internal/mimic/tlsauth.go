package mimic

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
)

// Channel-bound token authentication used inside the TLS mimic. TLS provides the
// (single) crypto layer; this proves both peers know the pre-shared token AND are
// talking over the *same* TLS certificate, without ever sending the token.
//
// A MITM presenting its own cert makes the client's HMAC bind to the MITM cert;
// the real server verifies against its own cert -> mismatch -> reject. The MITM
// sees only HMACs (not the token) and cannot forge the server ack (no token). So
// possession of the public cert grants no ability to forge or inject.
//
//	client -> server:  MAGIC(8) ‖ nonce(16) ‖ HMAC(token, certFP ‖ nonce ‖ "C")(32)
//	server -> client:                          HMAC(token, certFP ‖ nonce ‖ "S")(32)
const (
	tlsAuthMagic = "HEDIOTLS"
	tlsNonceLen  = 16
	tlsMACLen    = 32
)

func tlsAuthMAC(token string, certFP [32]byte, nonce []byte, dir byte) []byte {
	h := hmac.New(sha256.New, []byte(token))
	h.Write(certFP[:])
	h.Write(nonce)
	h.Write([]byte{dir})
	return h.Sum(nil)
}

// clientProveTLS runs the client side over an established TLS conn: send the
// channel-bound auth and verify the server's ack.
func clientProveTLS(inner net.Conn, token string, certFP [32]byte) error {
	nonce := make([]byte, tlsNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	msg := make([]byte, 0, len(tlsAuthMagic)+tlsNonceLen+tlsMACLen)
	msg = append(msg, tlsAuthMagic...)
	msg = append(msg, nonce...)
	msg = append(msg, tlsAuthMAC(token, certFP, nonce, 'C')...)
	if _, err := inner.Write(msg); err != nil {
		return err
	}

	ack := make([]byte, tlsMACLen)
	if _, err := io.ReadFull(inner, ack); err != nil {
		return err
	}
	if !hmac.Equal(ack, tlsAuthMAC(token, certFP, nonce, 'S')) {
		return securestream.ErrAuth
	}
	return nil
}

// serverVerifyTLS runs the server side: read + verify the client's auth from r
// (a recorder over the TLS conn, so a non-client's bytes can be replayed to the
// web decoy), then write the ack to w. Returns securestream.ErrAuth on any
// failure. filter rejects replayed nonces (may be nil).
func serverVerifyTLS(w io.Writer, r io.Reader, token string, certFP [32]byte, filter *securestream.ReplayFilter) error {
	_, err := serverVerifyTLSKeys(w, r, []string{token}, certFP, filter, nil)
	return err
}

// serverVerifyTLSKeys is serverVerifyTLS for a set of keys: it returns the key the
// client proved. Every key is checked, so the time taken does not tell which one. When
// a well-formed auth matches none, more (if set) may wait a little for new keys (a
// relay's sync); they are checked once against the same record.
func serverVerifyTLSKeys(w io.Writer, r io.Reader, keys []string, certFP [32]byte, filter *securestream.ReplayFilter, more func() []string) (string, error) {
	magic := make([]byte, len(tlsAuthMagic))
	if _, err := io.ReadFull(r, magic); err != nil {
		return "", securestream.ErrAuth
	}
	if !bytes.Equal(magic, []byte(tlsAuthMagic)) {
		return "", securestream.ErrAuth // not our client (e.g. a browser sending HTTP) -> decoy
	}
	body := make([]byte, tlsNonceLen+tlsMACLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return "", securestream.ErrAuth
	}
	nonce, mac := body[:tlsNonceLen], body[tlsNonceLen:]
	token, found := tlsKeyOf(keys, certFP, nonce, mac)
	if !found && more != nil {
		if keys = more(); len(keys) > 0 {
			token, found = tlsKeyOf(keys, certFP, nonce, mac)
		}
	}
	if !found {
		return "", securestream.ErrAuth // wrong token or MITM (cert fingerprint differs)
	}
	if filter != nil && !filter.Accept(nonce) {
		return "", securestream.ErrAuth // replayed handshake
	}
	if _, err := w.Write(tlsAuthMAC(token, certFP, nonce, 'S')); err != nil {
		return "", err
	}
	return token, nil
}

// tlsKeyOf is the key whose MAC this is. Every key is checked, so the time taken does
// not tell which one.
func tlsKeyOf(keys []string, certFP [32]byte, nonce, mac []byte) (string, bool) {
	token, found := "", false
	for _, k := range keys {
		if hmac.Equal(mac, tlsAuthMAC(k, certFP, nonce, 'C')) && !found {
			token, found = k, true
		}
	}
	return token, found
}

// isTLSClientAuth reports whether b starts with a valid client auth record for
// token over the certificate certFP (offline; no replay filter).
func isTLSClientAuth(b []byte, token string, certFP [32]byte) bool {
	n := len(tlsAuthMagic) + tlsNonceLen + tlsMACLen
	if len(b) < n || string(b[:len(tlsAuthMagic)]) != tlsAuthMagic {
		return false
	}
	nonce := b[len(tlsAuthMagic) : len(tlsAuthMagic)+tlsNonceLen]
	return hmac.Equal(b[len(tlsAuthMagic)+tlsNonceLen:n], tlsAuthMAC(token, certFP, nonce, 'C'))
}
