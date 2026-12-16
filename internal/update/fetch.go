package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// ReleasesURL is where every release lives. Nothing else is ever asked for.
const ReleasesURL = "https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/"

// The files of the signed manifest.
const (
	ManifestName  = "hedioum-manifest.json"
	SignatureName = ManifestName + ".minisig"
)

// Error codes, as the app shows them.
const (
	CodeOffline      = "offline"
	CodeBadSignature = "bad_signature"
	CodeNoAsset      = "no_asset"
	CodeFailed       = "failed"
)

// Error carries one of the codes.
type Error struct {
	Code string
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func fail(code string, err error) error { return &Error{code, err} }

// Code is the app's code for err.
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	if errors.Is(err, ErrSignature) {
		return CodeBadSignature
	}
	return CodeFailed
}

// ErrNoManifest means the release has no signed manifest: nothing to trust in it.
var ErrNoManifest = errors.New("the release has no update manifest")

// stallLimit ends a download that has not moved for this long.
const stallLimit = 90 * time.Second

// Source fetches signed releases with Client, which decides the way out: through the
// tunnel or directly. Requests are plain GETs without anything that tells this user apart.
type Source struct {
	Key    Key
	Client *http.Client
	Base   string // ReleasesURL; tests point it elsewhere
}

func (s Source) base() string {
	if s.Base != "" {
		return s.Base
	}
	return ReleasesURL
}

// LatestURL and VersionURL are the folders of the newest release and of one release.
func (s Source) LatestURL() string { return s.base() + "latest/download/" }

func (s Source) VersionURL(v string) string { return s.base() + "download/v" + v + "/" }

func (s Source) client() *http.Client {
	c := *s.Client
	c.Timeout, c.Jar = 0, nil // the context bounds each request; nothing is remembered
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" && s.Base == "" {
			return errors.New("redirected away from https")
		}
		return nil
	}
	return &c
}

func (s Source) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, fail(CodeOffline, err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, fail(CodeFailed, ErrNoManifest)
		}
		return nil, fail(CodeOffline, fmt.Errorf("%s: %s", url, resp.Status))
	}
	return resp, nil
}

func (s Source) small(ctx context.Context, url string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	resp, err := s.get(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fail(CodeOffline, err)
	}
	if int64(len(b)) > limit {
		return nil, fail(CodeBadSignature, fmt.Errorf("%s is too large", url))
	}
	return b, nil
}

// manifest fetches and verifies the manifest in folder.
func (s Source) manifest(ctx context.Context, folder string) (Manifest, error) {
	if s.Key.Pub == nil {
		return Manifest{}, errors.New("no release key")
	}
	body, err := s.small(ctx, folder+ManifestName, maxManifest)
	if err != nil {
		return Manifest{}, err
	}
	sig, err := s.small(ctx, folder+SignatureName, maxSignature)
	if err != nil {
		if errors.Is(err, ErrNoManifest) { // a manifest without its signature: not "nothing new"
			err = fail(CodeBadSignature, errors.New("the manifest has no signature"))
		}
		return Manifest{}, err
	}
	return s.Key.Manifest(body, sig)
}

// Manifest checks a manifest and its signature file, however they were fetched: the
// signature, the manifest's contents, and the version the signer named, which must be
// the manifest's own. Every failure has the code CodeBadSignature.
func (k Key) Manifest(body, sig []byte) (Manifest, error) {
	if k.Pub == nil {
		return Manifest{}, errors.New("no release key")
	}
	trusted, err := k.Verify(body, sig)
	if err != nil {
		return Manifest{}, fail(CodeBadSignature, err)
	}
	m, err := ParseManifest(body)
	if err != nil {
		return Manifest{}, fail(CodeBadSignature, err)
	}
	// The signer names the version too; both must agree.
	if trusted != "hedioum "+m.Version {
		return Manifest{}, fail(CodeBadSignature, fmt.Errorf("the signature is for %q, the manifest for %s", trusted, m.Version))
	}
	return m, nil
}

// Latest is the verified manifest of the newest release.
func (s Source) Latest(ctx context.Context) (Manifest, error) { return s.manifest(ctx, s.LatestURL()) }

// Release is the verified manifest of exactly version v.
func (s Source) Release(ctx context.Context, v string) (Manifest, error) {
	if !ValidVersion(v) {
		return Manifest{}, fmt.Errorf("bad version %q", v)
	}
	m, err := s.manifest(ctx, s.VersionURL(v))
	if err == nil && m.Version != v {
		// A signed manifest of another release, put where this one belongs.
		err = fail(CodeBadSignature, fmt.Errorf("asked for %s, got %s", v, m.Version))
	}
	return m, err
}

// Download fetches the file of platform key in m into dir and returns its path. The file
// appears under its final name only once its size and hash match the manifest; dir must
// be writable by this process alone. progress, if set, gets the bytes so far.
func (s Source) Download(ctx context.Context, m Manifest, key, dir string, progress func(done, total int64)) (string, error) {
	a, ok := m.Assets[key]
	if !ok {
		return "", fail(CodeNoAsset, fmt.Errorf("release %s has nothing for %s", m.Version, key))
	}
	if err := a.check(); err != nil {
		return "", fail(CodeBadSignature, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	resp, err := s.get(ctx, s.VersionURL(m.Version)+a.Name)
	if err != nil {
		if errors.Is(err, ErrNoManifest) {
			err = fail(CodeNoAsset, fmt.Errorf("%s is missing from release %s", a.Name, m.Version))
		}
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size {
		return "", fail(CodeBadSignature, fmt.Errorf("%s has %d bytes, the manifest says %d", a.Name, resp.ContentLength, a.Size))
	}
	tmp, err := os.CreateTemp(dir, ".part-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	defer tmp.Close()

	stall := time.AfterFunc(stallLimit, cancel)
	defer stall.Stop()
	h := sha256.New()
	var done int64
	buf := make([]byte, 64<<10)
	body := io.LimitReader(resp.Body, a.Size+1)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			stall.Reset(stallLimit)
			if _, err := tmp.Write(buf[:n]); err != nil {
				return "", err
			}
			h.Write(buf[:n])
			done += int64(n)
			if done > a.Size {
				return "", fail(CodeBadSignature, fmt.Errorf("%s is larger than the manifest says", a.Name))
			}
			if progress != nil {
				progress(done, a.Size)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fail(CodeOffline, rerr)
		}
	}
	if done != a.Size {
		return "", fail(CodeOffline, fmt.Errorf("%s ended after %d of %d bytes", a.Name, done, a.Size))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != a.SHA256 {
		return "", fail(CodeBadSignature, fmt.Errorf("%s does not match the signed checksum", a.Name))
	}
	if err := errors.Join(tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, a.Name)
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", err
	}
	return dst, nil
}

// CheckFile reports whether the file at path still is asset a, byte for byte.
func CheckFile(path string, a Asset) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, a.Size+1))
	if err != nil {
		return err
	}
	want, _ := hex.DecodeString(a.SHA256)
	if n != a.Size || !bytes.Equal(h.Sum(nil), want) {
		return fail(CodeBadSignature, fmt.Errorf("%s changed since it was checked", filepath.Base(path)))
	}
	return nil
}
