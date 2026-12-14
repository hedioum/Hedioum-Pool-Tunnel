package client

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/scrypt"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// A saved server can be handed to another device as text. The token in it is the key to
// the server, and chats are read by others, so the text is encrypted with a code that
// the app makes and the user sends another way. The text carries no product name.
//
// Layout before base64url: version (1), salt (16), ChaCha20-Poly1305 of the JSON.

const (
	shareVersion  = 1
	shareSalt     = 16
	shareAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ" // no I, L, O, U
	shareCodeLen  = 12                                 // 60 bits: guessing offline is hopeless with scrypt
)

// CodeBadCode: the code does not open the shared text, or is missing.
const CodeBadCode = "bad_code"

type sharedServer struct {
	Name  string        `json:"n,omitempty"`
	Token pairing.Token `json:"t"`
}

func shareCipher(code string, salt []byte) (cipher.AEAD, error) {
	key, err := scrypt.Key([]byte(code), salt, 1<<16, 8, 1, chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	return chacha20poly1305.New(key)
}

// SealShare encrypts a server and returns the text and the code that opens it.
func SealShare(name, token string) (text, code string, err error) {
	t, v2, err := pairing.Decode(token)
	if err != nil || !v2 {
		return "", "", errors.New("this server cannot be shared")
	}
	plain, err := json.Marshal(sharedServer{name, *t})
	if err != nil {
		return "", "", err
	}
	random := make([]byte, shareSalt+shareCodeLen)
	if _, err := rand.Read(random); err != nil {
		return "", "", err
	}
	salt := random[:shareSalt]
	var b strings.Builder
	for i, r := range random[shareSalt:] {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(shareAlphabet[r%32])
	}
	code = b.String()
	aead, err := shareCipher(cleanCode(code), salt)
	if err != nil {
		return "", "", err
	}
	head := append([]byte{shareVersion}, salt...)
	// The key is used once, so a fixed nonce is safe.
	out := aead.Seal(head, make([]byte, aead.NonceSize()), plain, head)
	return base64.RawURLEncoding.EncodeToString(out), code, nil
}

// cleanCode forgives lower case, separators and look-alike letters.
func cleanCode(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == 'O':
			return '0'
		case r == 'I' || r == 'L':
			return '1'
		case strings.ContainsRune(shareAlphabet, r):
			return r
		}
		return -1
	}, strings.ToUpper(s))
}

func decodeShare(text string) []byte {
	b, err := base64.RawURLEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
	if err != nil || len(b) <= 1+shareSalt+chacha20poly1305.Overhead || b[0] != shareVersion {
		return nil
	}
	return b
}

// IsShare tells a shared text from a plain token.
func IsShare(text string) bool { return len(text) <= maxTokenSize && decodeShare(text) != nil }

// OpenShare returns the server in a shared text.
func OpenShare(text, code string) (name, token string, err error) {
	b := decodeShare(text)
	if b == nil {
		return "", "", errors.New("this is not a shared server")
	}
	if cleanCode(code) == "" {
		return "", "", coded(CodeBadCode, errors.New("this text is locked; enter the code that came with it"))
	}
	head, body := b[:1+shareSalt], b[1+shareSalt:]
	aead, err := shareCipher(cleanCode(code), head[1:])
	if err != nil {
		return "", "", err
	}
	plain, err := aead.Open(nil, make([]byte, aead.NonceSize()), body, head)
	if err != nil {
		return "", "", coded(CodeBadCode, errors.New("the code does not match this text"))
	}
	var s sharedServer
	if err := json.Unmarshal(plain, &s); err != nil {
		return "", "", err
	}
	return s.Name, pairing.Encode(s.Token), nil // the service validates the token
}
