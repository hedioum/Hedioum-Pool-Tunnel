package mimic

import (
	"crypto/hmac"
	"crypto/sha256"

	utls "github.com/refraction-networking/utls"
)

// The hello mark lets a server recognize a current tunnel client in its
// ClientHello, before any application data: the 32-byte legacy session ID
// (random in every TLS 1.3 ClientHello) is set to a MAC of the ClientHello
// random under the token. To anyone without the token it stays 32 random bytes,
// and a server of v0.11 or older ignores it. A replayed ClientHello carries a
// valid mark, but the replaying party cannot finish the handshake (it lacks the
// key share's private key), so it never reaches the point where the mark
// matters.

func helloMark(token string, random []byte) []byte {
	k := sha256.Sum256([]byte("hedioum-hello-mark-v1\x00" + token))
	mac := hmac.New(sha256.New, k[:])
	mac.Write(random)
	return mac.Sum(nil)[:32]
}

// markHello sets the mark on a uTLS client before its handshake.
func markHello(u *utls.UConn, token string, golang bool) error {
	if err := u.BuildHandshakeState(); err != nil {
		return err
	}
	h := u.HandshakeState.Hello
	h.SessionId = helloMark(token, h.Random)
	if golang {
		return nil // marshaled from the fields at handshake time
	}
	return u.MarshalClientHello()
}

// helloIsMarked reports whether raw (the bytes read from a client up to and
// including its ClientHello record) carries the mark for token.
func helloIsMarked(raw []byte, token string) bool {
	random, sid, ok := parseHelloIDs(raw)
	if !ok || len(sid) != 32 {
		return false
	}
	return hmac.Equal(sid, helloMark(token, random))
}

// parseHelloIDs returns the random and the session ID of the ClientHello at the
// start of raw (one TLS record).
func parseHelloIDs(raw []byte) (random, sid []byte, ok bool) {
	// record header (5) | handshake type (1) length (3) | version (2) random (32) | sid len (1) sid
	if len(raw) < 5+4+2+32+1 || raw[0] != 0x16 || raw[5] != 0x01 {
		return nil, nil, false
	}
	random = raw[11:43]
	n := int(raw[43])
	if n > 32 || len(raw) < 44+n {
		return nil, nil, false
	}
	return random, raw[44 : 44+n], true
}
