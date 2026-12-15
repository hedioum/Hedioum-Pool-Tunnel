package mimic

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	utls "github.com/refraction-networking/utls"
)

// The hello mark lets a server recognize a current tunnel client in its
// ClientHello, before any application data: the 32-byte legacy session ID
// (random in every TLS 1.3 ClientHello) is set to a MAC, under the token, of
// the ClientHello random and the key_share extension. To anyone without the
// token it stays 32 random bytes, and a server of v0.11 or older ignores it.
//
// The key shares bind the mark to this handshake: a party that copies a hub's
// random and session ID must also send the hub's key shares, and then cannot
// finish the handshake (it lacks their private keys); with its own key shares
// the mark no longer verifies and it is treated as a stranger. A whole hello
// replayed later is caught by the server's replay filter (the random of every
// marked hello is remembered), so it is also treated as a stranger.

// helloMarkMinToken is the shortest token the mark is used with. A shorter
// (legacy) token could be searched offline from one captured ClientHello, so
// such a hub sends no mark and is served like a hub of v0.11.
const helloMarkMinToken = 32

// helloMarkReplayPrefix keeps marked randoms apart from auth salts in the
// shared replay filter.
const helloMarkReplayPrefix = "hello-mark\x00"

func helloMark(token string, random, keyShares []byte) []byte {
	k := sha256.Sum256([]byte("hedioum-hello-mark-v2\x00" + token))
	mac := hmac.New(sha256.New, k[:])
	mac.Write(random)
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(keyShares)))
	mac.Write(n[:])
	mac.Write(keyShares)
	return mac.Sum(nil)[:32]
}

// markHello sets the mark on a uTLS client before its handshake.
func markHello(u *utls.UConn, token string, golang bool) error {
	if len(token) < helloMarkMinToken {
		return nil
	}
	if err := u.BuildHandshakeState(); err != nil {
		return err
	}
	h := u.HandshakeState.Hello
	var ks []byte
	if golang {
		// Marshaled from these fields at handshake time.
		ks = keyShareBody(h.KeyShares)
	} else {
		var ok bool
		if _, _, ks, ok = parseClientHello(h.Raw); !ok {
			return errors.New("mark: cannot parse the built ClientHello")
		}
	}
	if len(ks) == 0 {
		return errors.New("mark: ClientHello without key shares")
	}
	h.SessionId = helloMark(token, h.Random, ks)
	if golang {
		return nil
	}
	return u.MarshalClientHello()
}

// keyShareBody encodes key shares as the body of a key_share extension.
func keyShareBody(shares []utls.KeyShare) []byte {
	var list []byte
	for _, s := range shares {
		list = binary.BigEndian.AppendUint16(list, uint16(s.Group))
		list = binary.BigEndian.AppendUint16(list, uint16(len(s.Data)))
		list = append(list, s.Data...)
	}
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(list))), list...)
}

// helloIsMarked reports whether raw (the bytes read from a client up to and
// including its ClientHello record) carries the mark for token. It returns the
// hello's random too, for the replay check.
func helloIsMarked(raw []byte, token string) (bool, []byte) {
	if len(token) < helloMarkMinToken || len(raw) < 5 || raw[0] != 0x16 {
		return false, nil
	}
	random, sid, ks, ok := parseClientHello(raw[5:])
	if !ok || len(sid) != 32 || len(ks) == 0 {
		return false, nil
	}
	return hmac.Equal(sid, helloMark(token, random, ks)), random
}

// parseClientHello returns the random, the session ID and the key_share
// extension body of the ClientHello handshake message at the start of msg.
func parseClientHello(msg []byte) (random, sid, keyShares []byte, ok bool) {
	// type (1) length (3) | version (2) random (32) | sid | suites | compression | extensions
	if len(msg) < 4+2+32+1 || msg[0] != 0x01 {
		return nil, nil, nil, false
	}
	end := 4 + (int(msg[1])<<16 | int(msg[2])<<8 | int(msg[3]))
	if end > len(msg) {
		return nil, nil, nil, false
	}
	b := msg[4:end]
	random = b[2:34]
	b = b[34:]
	take := func(lenBytes int) ([]byte, bool) {
		if len(b) < lenBytes {
			return nil, false
		}
		n := 0
		for i := 0; i < lenBytes; i++ {
			n = n<<8 | int(b[i])
		}
		if len(b) < lenBytes+n {
			return nil, false
		}
		v := b[lenBytes : lenBytes+n]
		b = b[lenBytes+n:]
		return v, true
	}
	var okSID, okSuites, okComp, okExt bool
	sid, okSID = take(1)
	_, okSuites = take(2)
	_, okComp = take(1)
	exts, okExt := take(2)
	if !okSID || !okSuites || !okComp || !okExt || len(sid) > 32 {
		return nil, nil, nil, false
	}
	for len(exts) >= 4 {
		typ := binary.BigEndian.Uint16(exts)
		n := int(binary.BigEndian.Uint16(exts[2:]))
		if len(exts) < 4+n {
			return nil, nil, nil, false
		}
		if typ == 0x0033 { // key_share
			keyShares = exts[4 : 4+n]
		}
		exts = exts[4+n:]
	}
	return random, sid, keyShares, true
}
