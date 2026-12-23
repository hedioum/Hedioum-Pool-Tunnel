package client

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/persona"
)

// The server release a build without the release key installs, and the fallback for a
// version that was never released (server_release.go). Pinned with its checksums, so
// neither the network nor a later release changes what runs as root on the user's
// server. A released app installs the server of its own release instead, checked with
// that release's signed manifest; this pin needs no change at each release.
const (
	serverVersion = "0.11.1"
	serverRelease = "https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v" + serverVersion + "/"
)

var serverAssets = map[string][2]string{ // uname -m: file, sha256
	"x86_64":  {"hedioum-tunnel", "993d30635732aac28d2c5ddbb15b3c111e5fb8c9b0bf51bbaf4579438a0f04c0"},
	"aarch64": {"hedioum-tunnel-arm64", "536d751a9f24b514a93deda119e150b569a299689ab0d434549792c9521926fa"},
	"armv7l":  {"hedioum-tunnel-armv7", "796d86abb8cac8d8842a15f0979bc4809f83c553c2cef65dd6c7df13eb8d9af0"},
}

// Reasons a server cannot be set up. The app has a text for each.
const (
	CodeLogin       = "login_failed"
	CodeHostKey     = "host_key_changed"
	CodeNotRoot     = "not_root"
	CodeNewPassword = "password_expired"
	CodeUnsupported = "unsupported_server"
	CodePortsBusy   = "ports_busy"
	CodeIsHub       = "server_is_hub"
	CodeReverted    = "setup_reverted"

	CodeBadDomain       = "bad_domain"
	CodeDomainUnset     = "domain_unset"     // the domain has no address yet
	CodeDomainElsewhere = "domain_elsewhere" // it points to another machine
	CodeNoCertPort      = "no_cert_port"
)

// ServerLogin is what the user types to set up a server. It is used once and never
// stored or logged.
type ServerLogin struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"` // or the key's passphrase
	UseKey   bool   `json:"use_key"`
	KeyFile  string `json:"key_file"` // empty: the SSH agent and the usual files
	Key      string `json:"key"`      // the key itself, from an app that has no file
	HostKey  string `json:"host_key"` // fingerprint the user accepted
	Domain   string `json:"domain"`   // optional; pointed at the server by the user
}

// SetupEvent is one line of the setup's output: a step that began, or the outcome.
type SetupEvent struct {
	Step        string   `json:"step,omitempty"`
	Done        bool     `json:"done,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"` // a server key to accept first
	System      string   `json:"system,omitempty"`
	MovesSSH    int      `json:"moves_ssh,omitempty"` // the port sshd would move to
	Token       string   `json:"token,omitempty"`
	SetsDomain  bool     `json:"sets_domain,omitempty"` // setup would give this existing server the domain
	Cert        string   `json:"cert,omitempty"`        // ready or pending, with a domain
	Closed      []string `json:"closed,omitempty"`      // ports that did not answer from here
	Installed   string   `json:"installed,omitempty"`   // the Hedioum version on a set-up server
	Outdated    bool     `json:"outdated,omitempty"`    // older than the one this app installs
	Code        string   `json:"code,omitempty"`
	Error       string   `json:"error,omitempty"`
}

// server is an SSH connection whose scripts run as root.
type server struct {
	ssh  *ssh.Client
	sudo bool
	ip   string
}

// lockedWriter collects output until stop; a session that overran may still write.
type lockedWriter struct {
	mu  sync.Mutex
	w   *bytes.Buffer
	end bool
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.end && l.w.Len() < 256<<10 {
		l.w.Write(b)
	}
	return len(b), nil
}

func (l *lockedWriter) stop() {
	l.mu.Lock()
	l.end = true
	l.mu.Unlock()
}

var errHostKeyUnknown = errors.New("unknown host key")

func (l ServerLogin) auth() ([]ssh.AuthMethod, func(), error) {
	if !l.UseKey {
		return []ssh.AuthMethod{
			ssh.Password(l.Password),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, echo []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					if !echo[i] {
						answers[i] = l.Password
					}
				}
				return answers, nil
			}),
		}, func() {}, nil
	}
	var signers []ssh.Signer
	done := func() {}
	files := []string{l.KeyFile}
	if l.KeyFile == "" && l.Key == "" {
		home, _ := os.UserHomeDir()
		files = nil
		for _, f := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
			files = append(files, filepath.Join(home, ".ssh", f))
		}
		if c, err := net.Dial("unix", os.Getenv("SSH_AUTH_SOCK")); err == nil {
			done = func() { c.Close() }
			signers, _ = agent.NewClient(c).Signers()
		}
	}
	var lastErr error
	for _, f := range files {
		pem, err := []byte(l.Key), error(nil)
		if l.Key == "" {
			pem, err = os.ReadFile(f)
		}
		if err == nil {
			var s ssh.Signer
			s, err = ssh.ParsePrivateKey(pem)
			var locked *ssh.PassphraseMissingError
			if errors.As(err, &locked) && l.Password != "" {
				s, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(l.Password))
			}
			if err == nil {
				signers = append(signers, s)
			}
		}
		if err != nil && !(l.KeyFile == "" && errors.Is(err, os.ErrNotExist)) {
			lastErr = err
		}
	}
	if len(signers) == 0 {
		done()
		if lastErr == nil {
			lastErr = errors.New("no SSH key found on this computer")
		}
		return nil, nil, coded(CodeLogin, lastErr)
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, done, nil
}

// dialServer logs in. The server's key is checked before any credential is sent; an
// unknown one ends in errHostKeyUnknown together with its fingerprint.
func dialServer(ctx context.Context, l ServerLogin) (*server, string, error) {
	ip, err := lookupIPv4(ctx, l.Host)
	if err != nil {
		return nil, "", err
	}
	auth, done, err := l.auth()
	if err != nil {
		return nil, "", err
	}
	defer done()
	d := net.Dialer{Timeout: 12 * time.Second}
	addr := net.JoinHostPort(ip, strconv.Itoa(l.Port))
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", coded(CodeUnreachable, err)
	}
	_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
	seen, keyErr := "", error(nil)
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: l.User, Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			seen = ssh.FingerprintSHA256(k)
			switch l.HostKey {
			case seen:
			case "":
				keyErr = errHostKeyUnknown
			default:
				keyErr = coded(CodeHostKey, fmt.Errorf("the server's key is now %s", seen))
			}
			return keyErr
		},
	})
	if err != nil {
		conn.Close()
		if keyErr != nil {
			return nil, seen, keyErr
		}
		// Type 51 is a refusal at a point where the library expects a question.
		if strings.Contains(err.Error(), "unable to authenticate") || strings.Contains(err.Error(), "unexpected message type 51") {
			return nil, seen, coded(CodeLogin, err)
		}
		return nil, seen, coded(CodeUnreachable, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return &server{ssh: ssh.NewClient(c, chans, reqs), sudo: l.User != "root", ip: ip}, seen, nil
}

// run executes a shell script. It travels over stdin: an argument would end up in the
// server's process list and sudo log.
func (s *server) run(limit time.Duration, sudo bool, script string) (string, error) {
	sess, err := s.ssh.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var out bytes.Buffer
	w := &lockedWriter{w: &out}
	sess.Stdout, sess.Stderr = w, w
	sess.Stdin = strings.NewReader(script)
	cmd := "LC_ALL=C sh -s"
	if sudo {
		cmd = "sudo -n env LC_ALL=C sh -s"
	}
	if err := sess.Start(cmd); err != nil {
		return "", err
	}
	ended := make(chan error, 1)
	go func() { ended <- sess.Wait() }()
	select {
	case err = <-ended:
	case <-time.After(limit):
		err = errors.New("the server did not finish in time")
	}
	w.stop()
	return out.String(), err
}

// survey is what the setup needs to know about a server before touching it.
type survey struct {
	arch, system string
	systemd      bool
	selinux      bool
	fetch        bool // curl or wget is there
	sshPort      int  // where sshd itself listens; behind a forward not the port we dialed
	busy         map[int]bool
	config       []byte
	pending      bool   // an earlier setup is not confirmed and about to be undone
	installed    string // version of the installed program, without "v"; "" if unknown
}

const surveyScript = `
echo "arch $(uname -m)"
(. /etc/os-release 2>/dev/null && echo "system $PRETTY_NAME")
[ -d /run/systemd/system ] && command -v systemd-run >/dev/null && echo "systemd yes"
[ "$(getenforce 2>/dev/null)" = Enforcing ] && echo "selinux yes"
(command -v curl || command -v wget) >/dev/null && command -v sha256sum >/dev/null && echo "fetch yes"
command -v ss >/dev/null && echo "ss yes"
ss -H -ltn 2>/dev/null | awk '{print "listen", $4}'
{ [ -e /run/hedioum-undo ] || [ -e /var/lib/hedioum-undo/pending ]; } && echo "pending yes"
[ -e /etc/hedioum/hedioum.json ] && echo "config $(base64 </etc/hedioum/hedioum.json | tr -d '\n')"
[ -x /usr/local/bin/hedioum-tunnel ] && echo "installed $(timeout 10 /usr/local/bin/hedioum-tunnel version </dev/null 2>/dev/null | head -n 1)"
true
`

func parseSurvey(out string) (survey, error) {
	v := survey{busy: map[int]bool{}}
	ss := false
	for line := range strings.Lines(out) {
		k, val, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch k {
		case "arch":
			v.arch = val
		case "system":
			v.system = val
		case "systemd":
			v.systemd = true
		case "selinux":
			v.selinux = true
		case "fetch":
			v.fetch = true
		case "pending":
			v.pending = true
		case "installed":
			v.installed = installedVersion(val)
		case "ss":
			ss = true
		case "listen":
			if p, err := strconv.Atoi(val[strings.LastIndex(val, ":")+1:]); err == nil {
				v.busy[p] = true
			}
		case "config":
			b, err := base64.StdEncoding.DecodeString(val)
			if err != nil {
				return v, fmt.Errorf("cannot read the server's configuration: %w", err)
			}
			v.config = b
		}
	}
	if v.arch == "" {
		return v, fmt.Errorf("unexpected answer from the server: %.300s", out)
	}
	if !ss && v.config == nil {
		return v, coded(CodeUnsupported, errors.New("the server has no ss command"))
	}
	return v, nil
}

func (s *server) survey() (survey, error) {
	out, err := s.run(20*time.Second, false, `echo "conn $SSH_CONNECTION"; id -u`)
	if strings.Contains(strings.ToLower(out), "change your password") || strings.Contains(strings.ToLower(out), "password change required") {
		return survey{}, coded(CodeNewPassword, errors.New("the server wants a new password first"))
	}
	if err != nil {
		return survey{}, fmt.Errorf("%w: %.300s", err, out)
	}
	port, root := 0, false
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) == 5 && f[0] == "conn" {
			port, _ = strconv.Atoi(f[4])
		}
		root = root || len(f) == 1 && f[0] == "0"
	}
	s.sudo = !root
	if s.sudo {
		if out, err := s.run(20*time.Second, true, "true"); err != nil {
			return survey{}, coded(CodeNotRoot, fmt.Errorf("sudo without a password is not possible: %.200s", out))
		}
	}
	if port == 0 {
		return survey{}, coded(CodeUnsupported, errors.New("cannot tell which port sshd uses"))
	}
	out, err = s.run(20*time.Second, s.sudo, surveyScript)
	if err != nil {
		return survey{}, fmt.Errorf("%w: %.300s", err, out)
	}
	v, err := parseSurvey(out)
	v.sshPort = port
	return v, err
}

// existingToken rebuilds the pairing token of a server that is already set up.
func (v survey) existingToken(ip string) (string, error) {
	var cfg config.AppConfig
	if err := json.Unmarshal(v.config, &cfg); err != nil {
		return "", fmt.Errorf("the server's configuration is damaged: %w", err)
	}
	if cfg.Role != "foreign" {
		return "", coded(CodeIsHub, errors.New("this server is set up as a hub"))
	}
	tok := pairing.Encode(pairing.FromForeign(&cfg, ip))
	if _, _, err := pairing.Decode(tok); err != nil {
		return "", fmt.Errorf("the server's configuration does not fit a pairing token: %w", err)
	}
	return tok, nil
}

// plan is what the setup will do to a fresh server.
type plan struct {
	key, persona string
	decoyPort    int
	movesSSH     bool
	webDecoy     bool
	domain       string
	version      string // the program must report this version before the change is kept
	restart      bool   // a restart only: nothing to keep, only to see that it happened
	bin          serverBinary
}

func (v survey) plan() (plan, error) {
	var p plan
	switch _, known := serverAssets[v.arch]; {
	case !known:
		return p, coded(CodeUnsupported, fmt.Errorf("processor %s", v.arch))
	case !v.systemd:
		return p, coded(CodeUnsupported, errors.New("the server does not use systemd"))
	case !v.fetch:
		return p, coded(CodeUnsupported, errors.New("the server needs curl or wget, and sha256sum"))
	}
	busy := maps.Clone(v.busy)
	p.decoyPort = v.sshPort
	if v.sshPort == 22 {
		// SSH moves aside for the tunnel, which passes real SSH logins on to it.
		if v.selinux {
			return p, coded(CodeUnsupported, errors.New("SELinux would stop sshd from using another port"))
		}
		p.movesSSH = true
		delete(busy, 22)
		p.decoyPort = 0
		for _, port := range []int{2022, 22022, 22222} {
			if !busy[port] {
				p.decoyPort = port
				break
			}
		}
		if p.decoyPort == 0 {
			return p, coded(CodePortsBusy, errors.New("2022, 22022, 22222"))
		}
	}
	p.webDecoy = !busy[80]
	// Wear a persona whose ports are all free here, so nothing of the user's is replaced.
	conflicts := map[int]bool{}
	for range 40 {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return p, err
		}
		p.key = hex.EncodeToString(raw)
		p.persona = persona.Auto(p.key)
		types, err := persona.Resolve(p.persona, p.key)
		if err != nil {
			return p, err
		}
		free := true
		for _, ty := range types {
			if port := pairing.DefaultPorts[ty]; busy[port] {
				conflicts[port], free = true, false
			}
		}
		if free {
			return p, nil
		}
	}
	list := []string{}
	for _, port := range slices.Sorted(maps.Keys(conflicts)) {
		list = append(list, strconv.Itoa(port))
	}
	return p, coded(CodePortsBusy, errors.New(strings.Join(list, ", ")))
}

//go:embed data/setup-server.sh
var setupScript string

// script fills the two halves of the server side: fetching the program, and the change
// that a timer on the server takes back unless confirm runs in time.
func (p plan) script(ip, part string) string {
	flags := fmt.Sprintf("--public-ip %s --token %s --persona %s --decoy-port %d", ip, p.key, p.persona, p.decoyPort)
	if p.movesSSH {
		flags += " --move-ssh"
	}
	if p.domain != "" {
		flags += " --domain " + p.domain
	}
	if !p.webDecoy {
		flags += " --http-decoy-port 0"
	}
	return fmt.Sprintf("URL='%s'\nSUM='%s'\nFLAGS='%s'\n%s\n%s\n", p.bin.url, p.bin.sum, flags, setupScript, part)
}

// CheckServer logs in and reports what SetupServer would do. It changes nothing.
func CheckServer(ctx context.Context, l ServerLogin) SetupEvent {
	var err error
	if l.Domain, err = cleanDomain(l.Domain); err != nil {
		return failed(err)
	}
	s, seen, err := dialServer(ctx, l)
	if errors.Is(err, errHostKeyUnknown) {
		return SetupEvent{Done: true, Fingerprint: seen}
	}
	if err != nil {
		return failed(err)
	}
	defer s.ssh.Close()
	v, err := s.survey()
	if err != nil {
		return failed(err)
	}
	if v.pending {
		return failed(coded(CodeReverted, errors.New("an earlier setup is being undone; try again in 3 minutes")))
	}
	ev := SetupEvent{Done: true, System: v.system}
	if v.config != nil {
		ev.Installed, ev.Outdated = v.installed, v.outdated()
		if ev.Token, err = v.existingToken(s.ip); err != nil {
			return failed(err)
		}
		ev.SetsDomain = l.Domain != "" && l.Domain != v.domain()
		if ev.SetsDomain {
			if _, err := withDomain(v.config, l.Domain); err != nil {
				return failed(err)
			}
		}
	}
	if l.Domain != "" {
		if err := s.checkDomain(l.Domain); err != nil {
			return failed(err)
		}
	}
	if v.config != nil {
		return ev
	}
	p, err := v.plan()
	if err != nil {
		return failed(err)
	}
	if p.movesSSH {
		ev.MovesSSH = p.decoyPort
	}
	return ev
}

// SetupServer turns a fresh Linux server into a foreign node and returns its token.
func SetupServer(ctx context.Context, l ServerLogin, emit func(SetupEvent)) SetupEvent {
	var err error
	if l.Domain, err = cleanDomain(l.Domain); err != nil {
		return failed(err)
	}
	emit(SetupEvent{Step: "connect"})
	s, _, err := dialServer(ctx, l)
	if err != nil {
		return failed(err)
	}
	defer s.ssh.Close()
	v, err := s.survey()
	if err != nil {
		return failed(err)
	}
	if v.pending {
		return failed(coded(CodeReverted, errors.New("an earlier setup is being undone; try again in 3 minutes")))
	}
	if l.Domain != "" && l.Domain != v.domain() {
		if err := s.checkDomain(l.Domain); err != nil {
			return failed(err)
		}
		if v.config != nil {
			return s.setDomain(ctx, l, v, emit)
		}
	}
	if v.config != nil { // finished earlier, perhaps by a run whose answer got lost
		tok, err := v.existingToken(s.ip)
		if err != nil {
			return failed(err)
		}
		return SetupEvent{Done: true, Token: tok}
	}
	p, err := v.plan()
	if err != nil {
		return failed(err)
	}
	p.domain = l.Domain
	hide := func(out string, err error) error { return withOutput(err, out, p.key, l.Password) }

	emit(SetupEvent{Step: "download"})
	if p.bin, err = s.serverBinaryFor(v.arch); err != nil {
		return failed(err)
	}
	p.version = p.bin.version // what the new server must report before it is kept
	if out, err := s.run(4*time.Minute, s.sudo, p.script(s.ip, "download")); err != nil {
		return failed(hide(out, err))
	}
	emit(SetupEvent{Step: "configure"})
	out, err := s.run(time.Minute, s.sudo, p.script(s.ip, "configure"))
	if err == nil {
		emit(SetupEvent{Step: "verify"})
		var ev SetupEvent
		if ev, err = verify(ctx, l, p); err == nil {
			return ev
		}
	}
	// Undo now over the first connection. Where that one is gone the server's own timer
	// does the same a little later.
	undone, undoErr := s.run(30*time.Second, s.sudo, p.script(s.ip, "revert"))
	if undoErr != nil {
		undone = "the server undoes the change by itself within 3 minutes"
	}
	return failed(coded(CodeReverted, hide(out+"\n"+undone, err)))
}

// verify proves from here that a new SSH login and the tunnel both work, and only then
// makes the change permanent.
func verify(ctx context.Context, l ServerLogin, p plan) (SetupEvent, error) {
	whole := ctx
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	var s *server
	var err error
	for { // the tunnel needs a few seconds to take over the port
		if s, _, err = dialServer(ctx, l); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return SetupEvent{}, fmt.Errorf("logging in again failed: %w", err)
		case <-time.After(3 * time.Second):
		}
	}
	defer s.ssh.Close()
	v, err := s.survey()
	if err != nil {
		return SetupEvent{}, err
	}
	if v.config == nil {
		return SetupEvent{}, errors.New("the server has no configuration")
	}
	if l.Domain != "" && v.domain() != l.Domain {
		return SetupEvent{}, errors.New("the server did not take the domain")
	}
	if p.version != "" && v.installed != p.version {
		return SetupEvent{}, fmt.Errorf("the server reports version %q after the update", v.installed)
	}
	tok, err := v.existingToken(s.ip)
	if err != nil {
		return SetupEvent{}, err
	}
	t, _, err := pairing.Decode(tok)
	if err != nil {
		return SetupEvent{}, err
	}
	probeCtx, stop := context.WithTimeout(ctx, 35*time.Second)
	defer stop()
	open := reachable(probeCtx, *t, slices.Collect(maps.Keys(t.Endpoints)), probeEndpoint)
	if len(open) == 0 {
		return SetupEvent{}, errors.New("no port of the tunnel answers")
	}
	// We just logged in through port 22, so the tunnel must own it; otherwise the old
	// sshd is still there and the move did not work.
	if _, ok := open["ssh"]; p.movesSSH && !ok {
		return SetupEvent{}, errors.New("the tunnel could not take over port 22")
	}
	last := "confirm"
	if p.restart {
		last = "restarted"
	}
	if out, err := s.run(20*time.Second, s.sudo, p.script(s.ip, last)); err != nil {
		return SetupEvent{}, fmt.Errorf("%w: %.300s", err, out)
	}
	ev := SetupEvent{Done: true, Token: tok}
	for _, ty := range slices.Sorted(maps.Keys(t.Endpoints)) {
		if _, ok := open[ty]; !ok {
			ev.Closed = append(ev.Closed, strconv.Itoa(t.Endpoints[ty]))
		}
	}
	// The change is final by now: a certificate that takes longer must not undo it.
	if port := t.Endpoints["tls"]; l.Domain != "" && port != 0 {
		ev.Cert = CertPending
		if _, ok := open["tls"]; ok {
			ev.Cert = awaitCertificate(whole, s.ip, port, l.Domain, 60*time.Second)
		}
	}
	return ev, nil
}

var tokenText = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{20,}`)

// withOutput adds the end of the server's output to err, without the secrets in it. The
// pairing token contains the key in another encoding, so it needs its own pattern.
func withOutput(err error, out string, secrets ...string) error {
	out = tokenText.ReplaceAllString(redact(out, secrets), "<hidden>")
	out = strings.TrimSpace(strings.ToValidUTF8(out, ""))
	return fmt.Errorf("%w: %s", err, strings.ToValidUTF8(out[max(0, len(out)-600):], ""))
}

func failed(err error) SetupEvent {
	return SetupEvent{Done: true, Code: ErrorCode(err), Error: err.Error()}
}

// ReadServerLogin reads the login from stdin as JSON and checks it.
func ReadServerLogin(r io.Reader) (ServerLogin, error) {
	l := ServerLogin{Port: 22, User: "root"}
	if err := json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&l); err != nil {
		return l, fmt.Errorf("cannot read the login: %w", err)
	}
	l.Host, l.User = strings.TrimSpace(l.Host), strings.TrimSpace(l.User)
	if l.Host == "" || l.User == "" || l.Port < 1 || l.Port > 65535 {
		return l, errors.New("the server address, user or port is missing")
	}
	return l, nil
}
