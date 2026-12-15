// Package update checks and fetches signed releases. Only a small manifest is signed,
// in the minisign format with Ed25519; it names every file of the release with its
// SHA-256, so a file is trusted once its hash matches a verified manifest.
package update

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/blake2b"
)

// PublicKey is the release key in minisign's form: the base64 of "Ed", an 8-byte key id
// and the 32-byte Ed25519 key. Builds set it with
// -ldflags "-X github.com/hedioum/Hedioum-Pool-Tunnel/internal/update.PublicKey=RW...".
// Without it the updater is off: nothing is ever installed unchecked.
var PublicKey = ""

// ErrSignature means the manifest or its signature is not the release key's.
var ErrSignature = errors.New("bad signature")

const maxSignature = 4 << 10

// Key is a parsed minisign public key.
type Key struct {
	ID  [8]byte
	Pub ed25519.PublicKey
}

// ParseKey reads a public key: the base64 line alone, or a whole .pub file.
func ParseKey(s string) (Key, error) {
	var k Key
	s = strings.TrimSpace(s)
	if lines := strings.Split(s, "\n"); len(lines) == 2 && strings.HasPrefix(lines[0], "untrusted comment:") {
		s = strings.TrimSpace(lines[1])
	}
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != 2+8+ed25519.PublicKeySize || string(b[:2]) != "Ed" {
		return k, errors.New("not a minisign Ed25519 public key")
	}
	copy(k.ID[:], b[2:10])
	k.Pub = ed25519.PublicKey(bytes.Clone(b[10:]))
	return k, nil
}

// Signature is a parsed .minisig file.
type Signature struct {
	Algorithm string // "Ed": over the file itself; "ED": over its BLAKE2b-512 hash
	ID        [8]byte
	Sig       []byte
	Trusted   string // the trusted comment, covered by Global
	Global    []byte
}

// ParseSignature reads a .minisig file: an untrusted comment, the signature, the trusted
// comment and the signature over both.
func ParseSignature(b []byte) (Signature, error) {
	var s Signature
	if len(b) > maxSignature {
		return s, fmt.Errorf("%w: the signature file is too large", ErrSignature)
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "untrusted comment:") {
		return s, fmt.Errorf("%w: not a minisign signature", ErrSignature)
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(lines[1]))
	if err != nil || len(raw) != 2+8+ed25519.SignatureSize {
		return s, fmt.Errorf("%w: damaged signature", ErrSignature)
	}
	s.Algorithm = string(raw[:2])
	if s.Algorithm != "Ed" && s.Algorithm != "ED" {
		return s, fmt.Errorf("%w: unknown algorithm", ErrSignature)
	}
	copy(s.ID[:], raw[2:10])
	s.Sig = raw[10:]
	trusted, ok := strings.CutPrefix(lines[2], "trusted comment: ")
	if !ok {
		return s, fmt.Errorf("%w: no trusted comment", ErrSignature)
	}
	s.Trusted = trusted
	if s.Global, err = base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(lines[3])); err != nil || len(s.Global) != ed25519.SignatureSize {
		return s, fmt.Errorf("%w: damaged signature", ErrSignature)
	}
	return s, nil
}

// Verify checks that sig is k's signature of msg, trusted comment included, and returns
// that comment.
func (k Key) Verify(msg, sigFile []byte) (string, error) {
	s, err := ParseSignature(sigFile)
	if err != nil {
		return "", err
	}
	if s.ID != k.ID {
		return "", fmt.Errorf("%w: signed with another key", ErrSignature)
	}
	signed := msg
	if s.Algorithm == "ED" {
		h := blake2b.Sum512(msg)
		signed = h[:]
	}
	if !ed25519.Verify(k.Pub, signed, s.Sig) {
		return "", ErrSignature
	}
	if !ed25519.Verify(k.Pub, append(bytes.Clone(s.Sig), s.Trusted...), s.Global) {
		return "", fmt.Errorf("%w: the trusted comment was changed", ErrSignature)
	}
	return s.Trusted, nil
}
