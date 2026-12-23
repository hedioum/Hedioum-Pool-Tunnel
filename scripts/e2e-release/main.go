// Command e2e-release makes test releases for scripts/server-setup-e2e.sh: a throwaway
// minisign key, and releases signed with it in the layout of a GitHub release folder.
// Never for real releases.
//
//	e2e-release key DIR                 makes DIR/.key and prints the public key
//	e2e-release sign DIR VERSION FILE   puts FILE as the server program of VERSION
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "e2e-release:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 2 && args[0] == "key":
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(args[1], 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(args[1], ".key"), priv, 0o600); err != nil {
			return err
		}
		fmt.Println(pub(priv))
		return nil
	case len(args) == 4 && args[0] == "sign":
		return sign(args[1], args[2], args[3])
	}
	return fmt.Errorf("usage: key DIR | sign DIR VERSION FILE")
}

var keyID = [8]byte{'h', 'e', 'd', 'i', 'o', 'u', 'm', 0}

func pub(priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), keyID[:]...), priv.Public().(ed25519.PublicKey)...))
}

func sign(dir, version, file string) error {
	b, err := os.ReadFile(filepath.Join(dir, ".key"))
	if err != nil {
		return err
	}
	priv := ed25519.PrivateKey(b)
	prog, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	out := filepath.Join(dir, "download", "v"+version)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "hedioum-tunnel"), prog, 0o644); err != nil {
		return err
	}
	sum := sha256.Sum256(prog)
	asset := map[string]any{"name": "hedioum-tunnel", "sha256": hex.EncodeToString(sum[:]), "size": len(prog)}
	manifest, err := json.Marshal(map[string]any{"version": version, "date": time.Now().UTC(), "critical": false,
		"assets": map[string]any{"server-linux-amd64": asset, "server-linux-arm64": asset}})
	if err != nil {
		return err
	}
	trusted := "hedioum " + version
	sig := ed25519.Sign(priv, manifest)
	global := ed25519.Sign(priv, append(append([]byte{}, sig...), trusted...))
	minisig := fmt.Sprintf("untrusted comment: test signature\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), keyID[:]...), sig...)), trusted, base64.StdEncoding.EncodeToString(global))
	if err := os.WriteFile(filepath.Join(out, "hedioum-manifest.json"), manifest, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "hedioum-manifest.json.minisig"), []byte(minisig), 0o644)
}
