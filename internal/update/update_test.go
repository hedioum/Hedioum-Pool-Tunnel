package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/blake2b"
)

// Made by minisign itself (the test vectors of github.com/jedisct1/go-minisign).
const (
	realKey    = "RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3"
	realPure   = "untrusted comment: signature from minisign secret key\nRWQf6LRCGA9i59SLOFxz6NxvASXDJeRtuZykwQepbDEGt87ig1BNpWaVWuNrm73YiIiJbq71Wi+dP9eKL8OC351vwIasSSbXxwA=\ntrusted comment: timestamp:1635442742\tfile:test\n0YteLgV960ia80vnA/fHbvkyjl/IoP/HNOCaZfrF0CdhAlp7ok+Tpkya+VpWPX5C/Is3q8a/kEDSY7fBmmgJCg==\n"
	realHashed = "untrusted comment: signature from minisign secret key\nRUQf6LRCGA9i559r3g7V1qNyJDApGip8MfqcadIgT9CuhV3EMhHoN1mGTkUidF/z7SrlQgXdy8ofjb7bNJJylDOocrCo8KLzZwo=\ntrusted comment: timestamp:1635443258\tfile:test\thashed\n/cj37GK60vryibFn+ftOgbCvW9NKhKYgjVpFFQUcWPAnjO23wrvVDTt7cloNC06maoBli9q6qwZDXXoaxweICQ==\n"
)

func TestRealMinisign(t *testing.T) {
	k, err := ParseKey("untrusted comment: minisign public key\n" + realKey + "\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, sig := range []string{realPure, realHashed} {
		tc, err := k.Verify([]byte("test"), []byte(sig))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(tc, "timestamp:") {
			t.Fatalf("trusted comment %q", tc)
		}
		if _, err := k.Verify([]byte("tesT"), []byte(sig)); err == nil {
			t.Fatal("a changed file passed")
		}
		if _, err := k.Verify([]byte("test"), []byte(strings.Replace(sig, "file:test", "file:tesT", 1))); err == nil {
			t.Fatal("a changed trusted comment passed")
		}
	}
}

// signer makes keys and signatures the way minisign does.
type signer struct {
	id   [8]byte
	priv ed25519.PrivateKey
}

func newSigner(t *testing.T) signer {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := signer{priv: priv}
	_, _ = rand.Read(s.id[:])
	return s
}

func (s signer) pub() string {
	return base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), s.id[:]...), s.priv.Public().(ed25519.PublicKey)...))
}

func (s signer) key(t *testing.T) Key {
	k, err := ParseKey(s.pub())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (s signer) sign(msg []byte, trusted string, hashed bool) []byte {
	alg := "Ed"
	if hashed {
		alg = "ED"
		h := blake2b.Sum512(msg)
		msg = h[:]
	}
	sig := ed25519.Sign(s.priv, msg)
	global := ed25519.Sign(s.priv, append(append([]byte{}, sig...), trusted...))
	return fmt.Appendf(nil, "untrusted comment: signature from minisign secret key\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(append(append([]byte(alg), s.id[:]...), sig...)), trusted, base64.StdEncoding.EncodeToString(global))
}

func TestVerify(t *testing.T) {
	s := newSigner(t)
	k := s.key(t)
	msg := []byte(`{"version":"1.0.0"}`)
	for _, hashed := range []bool{false, true} {
		if tc, err := k.Verify(msg, s.sign(msg, "hedioum 1.0.0", hashed)); err != nil || tc != "hedioum 1.0.0" {
			t.Fatalf("hashed=%v: %q %v", hashed, tc, err)
		}
	}
	other := newSigner(t)
	if _, err := k.Verify(msg, other.sign(msg, "x", false)); err == nil {
		t.Fatal("another key's signature passed")
	}
	same := other
	same.id = s.id // another key under our id
	if _, err := k.Verify(msg, same.sign(msg, "x", false)); err == nil {
		t.Fatal("a forged key id passed")
	}
	if _, err := k.Verify(append(msg, ' '), s.sign(msg, "x", false)); err == nil {
		t.Fatal("a changed message passed")
	}
	bad := [][]byte{nil, []byte("x"), []byte(strings.Repeat("a", 5000)), []byte("untrusted comment: x\nAAAA\ntrusted comment: x\nAAAA\n")}
	for _, b := range bad {
		if _, err := k.Verify(msg, b); err == nil {
			t.Fatalf("%q passed", b)
		}
	}
	for _, p := range []string{"", "RWQ", base64.StdEncoding.EncodeToString(make([]byte, 42))} {
		if _, err := ParseKey(p); err == nil {
			t.Fatalf("key %q accepted", p)
		}
	}
}

func TestCompare(t *testing.T) {
	// semver.org's own order, plus numbers with different lengths.
	order := []string{"0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.2.0", "1.10.0", "10.0.0"}
	for i := range order {
		for j := range order {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := Compare(order[i], order[j]); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", order[i], order[j], got, want)
			}
		}
	}
	if !Newer("0.1.0-beta.7", "0.1.0-beta.6") || Newer("0.1.0-beta.6", "0.1.0-beta.6") || Newer("0.1.0-beta.10", "0.1.0") {
		t.Fatal("Newer")
	}
	for _, v := range []string{"v1.0.0", "1.0", "01.0.0", "1.0.0+build", "1.0.0-", "1.0.0-01", "1.0.0-a..b", " 1.0.0", "1.0.0\n"} {
		if ValidVersion(v) || Newer(v, "0.0.1") {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestParseManifest(t *testing.T) {
	ok := Asset{Name: "hedioum-1.0.0-android-arm64.apk", SHA256: strings.Repeat("ab", 32), Size: 10}
	good := Manifest{Version: "1.0.0", Assets: map[string]Asset{AndroidARM64: ok}}
	b, _ := json.Marshal(good)
	if _, err := ParseManifest(b); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]Asset{
		"slash":    {Name: "../x", SHA256: ok.SHA256, Size: 1},
		"dots":     {Name: "..", SHA256: ok.SHA256, Size: 1},
		"dot":      {Name: ".", SHA256: ok.SHA256, Size: 1},
		"empty":    {Name: "", SHA256: ok.SHA256, Size: 1},
		"space":    {Name: "a b", SHA256: ok.SHA256, Size: 1},
		"hash":     {Name: "a", SHA256: "AB", Size: 1},
		"upper":    {Name: "a", SHA256: strings.Repeat("AB", 32), Size: 1},
		"size":     {Name: "a", SHA256: ok.SHA256, Size: MaxAssetSize + 1},
		"zero":     {Name: "a", SHA256: ok.SHA256},
		"negative": {Name: "a", SHA256: ok.SHA256, Size: -1},
	} {
		m := good
		m.Assets = map[string]Asset{AndroidARM64: a}
		b, _ := json.Marshal(m)
		if _, err := ParseManifest(b); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	m := good
	m.Version = "1.0"
	b, _ = json.Marshal(m)
	if _, err := ParseManifest(b); err == nil {
		t.Error("bad version accepted")
	}
	m = good
	m.Assets = map[string]Asset{"Linux/x": ok}
	b, _ = json.Marshal(m)
	if _, err := ParseManifest(b); err == nil {
		t.Error("bad key accepted")
	}
}

// release serves one signed release the way GitHub does: latest/download redirects.
type release struct {
	s        signer
	version  string
	files    map[string][]byte
	manifest []byte
	sig      []byte
}

func newRelease(t *testing.T, s signer, version string, files map[string][]byte) *release {
	r := &release{s: s, version: version, files: files}
	m := Manifest{Version: version, Assets: map[string]Asset{}}
	for name, b := range files {
		sum := sha256.Sum256(b)
		key := strings.TrimSuffix(name, filepath.Ext(name))
		m.Assets[key] = Asset{Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
	}
	r.manifest, _ = json.Marshal(m)
	r.sig = s.sign(r.manifest, "hedioum "+version, true)
	return r
}

func (r *release) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/latest/download/{file}", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.RawQuery != "" || req.Header.Get("User-Agent") != "Mozilla/5.0" || req.Header.Get("Cookie") != "" {
			http.Error(w, "unexpected request", 400)
			return
		}
		http.Redirect(w, req, "/download/v"+r.version+"/"+req.PathValue("file"), http.StatusFound)
	})
	mux.HandleFunc("/download/{tag}/{file}", func(w http.ResponseWriter, req *http.Request) {
		if req.PathValue("tag") != "v"+r.version {
			http.NotFound(w, req)
			return
		}
		switch f := req.PathValue("file"); f {
		case ManifestName:
			w.Write(r.manifest)
		case SignatureName:
			if r.sig == nil {
				http.NotFound(w, req)
				return
			}
			w.Write(r.sig)
		default:
			b, ok := r.files[f]
			if !ok {
				http.NotFound(w, req)
				return
			}
			w.Write(b)
		}
	})
	return mux
}

func TestSourceDownload(t *testing.T) {
	s := newSigner(t)
	apk := []byte(strings.Repeat("apk", 100000))
	r := newRelease(t, s, "1.2.3", map[string][]byte{"app.apk": apk})
	srv := httptest.NewServer(r.handler())
	defer srv.Close()
	src := Source{Key: s.key(t), Client: srv.Client(), Base: srv.URL + "/"}
	ctx := context.Background()

	m, err := src.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "1.2.3" {
		t.Fatal(m.Version)
	}
	if _, err := src.Release(ctx, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Release(ctx, "1.2.2"); Code(err) != CodeFailed {
		t.Fatalf("missing release: %v", err)
	}
	dir := t.TempDir()
	var last int64
	p, err := src.Download(ctx, m, "app", dir, func(done, total int64) { last = done })
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != string(apk) || last != int64(len(apk)) || filepath.Dir(p) != dir {
		t.Fatal("wrong file")
	}
	if err := CheckFile(p, m.Assets["app"]); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, append(apk[:len(apk)-1], 'x'), 0o600)
	if err := CheckFile(p, m.Assets["app"]); Code(err) != CodeBadSignature {
		t.Fatalf("changed file: %v", err)
	}
	if _, err := src.Download(ctx, m, "nothing", dir, nil); Code(err) != CodeNoAsset {
		t.Fatalf("no asset: %v", err)
	}

	// The server changes the file after signing: nothing is left behind.
	r.files["app.apk"] = append([]byte("evil"), apk[4:]...)
	os.Remove(p)
	if _, err := src.Download(ctx, m, "app", dir, nil); Code(err) != CodeBadSignature {
		t.Fatalf("changed asset: %v", err)
	}
	r.files["app.apk"] = append(apk, 'x')
	if _, err := src.Download(ctx, m, "app", dir, nil); Code(err) != CodeBadSignature {
		t.Fatalf("longer asset: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}

	// Tampered manifests.
	r.manifest = append(r.manifest, ' ')
	if _, err := src.Latest(ctx); Code(err) != CodeBadSignature {
		t.Fatalf("changed manifest: %v", err)
	}
	r.manifest = r.manifest[:len(r.manifest)-1]
	r.sig = s.sign(r.manifest, "hedioum 9.9.9", false)
	if _, err := src.Latest(ctx); Code(err) != CodeBadSignature {
		t.Fatalf("comment of another version: %v", err)
	}
	r.sig = newSigner(t).sign(r.manifest, "hedioum 1.2.3", false)
	if _, err := src.Latest(ctx); Code(err) != CodeBadSignature {
		t.Fatalf("another key: %v", err)
	}
	if _, err := (Source{Client: srv.Client(), Base: srv.URL + "/"}).Latest(ctx); err == nil {
		t.Fatal("no key, yet trusted")
	}

	// A manifest without its signature is not "no manifest".
	r.sig = nil
	if _, err := src.Latest(ctx); Code(err) != CodeBadSignature || errors.Is(err, ErrNoManifest) {
		t.Fatalf("no signature: %v", err)
	}

	// A signed manifest of another release served as this one.
	old := newRelease(t, s, "1.2.2", nil)
	r.manifest, r.sig = old.manifest, old.sig
	if _, err := src.Release(ctx, "1.2.3"); Code(err) != CodeBadSignature {
		t.Fatalf("replayed manifest: %v", err)
	}
}

func TestOffline(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	src := Source{Key: newSigner(t).key(t), Client: http.DefaultClient, Base: srv.URL + "/"}
	if _, err := src.Latest(context.Background()); Code(err) != CodeOffline {
		t.Fatalf("got %v", err)
	}
}
