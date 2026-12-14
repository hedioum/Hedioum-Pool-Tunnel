package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/persona"
)

const freshServer = "arch x86_64\nsystem Ubuntu 24.04\nsystemd yes\nfetch yes\nss yes\nlisten 0.0.0.0:22\nlisten [::]:22\nlisten 127.0.0.53%lo:53\n"

func TestPlan(t *testing.T) {
	for name, c := range map[string]struct {
		out      string
		sshPort  int
		code     string
		decoy    int
		moves    bool
		webDecoy bool
	}{
		"fresh":           {freshServer, 22, "", 2022, true, true},
		"2022 taken":      {freshServer + "listen *:2022\n", 22, "", 22022, true, true},
		"web on 80":       {freshServer + "listen *:80\n", 22, "", 2022, true, false},
		"web on 443":      {freshServer + "listen *:443\n", 22, CodePortsBusy, 0, false, false},
		"mysql stays":     {freshServer + "listen 127.0.0.1:3306\n", 22, "", 2022, true, true},
		"ssh moved":       {strings.ReplaceAll(freshServer, ":22\n", ":2222\n"), 2222, "", 2222, false, true},
		"ssh on two":      {freshServer + "listen *:2200\n", 2200, CodePortsBusy, 0, false, false},
		"selinux":         {freshServer + "selinux yes\n", 22, CodeUnsupported, 0, false, false},
		"no systemd":      {strings.Replace(freshServer, "systemd yes\n", "", 1), 22, CodeUnsupported, 0, false, false},
		"other processor": {strings.Replace(freshServer, "x86_64", "riscv64", 1), 22, CodeUnsupported, 0, false, false},
	} {
		v, err := parseSurvey(c.out)
		if err != nil {
			t.Fatal(name, err)
		}
		v.sshPort = c.sshPort
		for range 20 {
			p, err := v.plan()
			if c.code != "" {
				if err == nil || ErrorCode(err) != c.code {
					t.Errorf("%s: %v", name, err)
				}
				continue
			}
			if err != nil || p.decoyPort != c.decoy || p.movesSSH != c.moves || p.webDecoy != c.webDecoy {
				t.Errorf("%s: %+v %v", name, p, err)
				continue
			}
			types, _ := persona.Resolve(p.persona, p.key)
			for _, ty := range types {
				if port := pairing.DefaultPorts[ty]; v.busy[port] && !(port == 22 && p.movesSSH) {
					t.Errorf("%s: would take port %d", name, port)
				}
			}
		}
	}
	if _, err := parseSurvey("This account is not available.\n"); err == nil {
		t.Error("a useless answer was accepted")
	}
}

func TestExistingServer(t *testing.T) {
	cfg := func(js string) string {
		return freshServer + "config " + base64.StdEncoding.EncodeToString([]byte(js)) + "\n"
	}
	v, _ := parseSurvey(cfg(`{"role":"foreign","auth_token":"0123456789abcdef0123456789abcdef","mimics":[{"type":"tls","port":4443}]}`))
	tok, err := v.existingToken("203.0.113.1")
	if got, _, derr := pairing.Decode(tok); err != nil || derr != nil || got.Endpoints["tls"] != 4443 {
		t.Error(got, err, derr)
	}
	v, _ = parseSurvey(cfg(`{"role":"iran"}`))
	if _, err := v.existingToken("203.0.113.1"); ErrorCode(err) != CodeIsHub {
		t.Error(err)
	}
}

// A password must never reach a server whose key the user has not accepted.
func TestHostKeyComesFirst(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	key, _ := ssh.NewSignerFromKey(priv)
	var passwords atomic.Int32
	conf := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		passwords.Add(1)
		if string(p) != "right" {
			return nil, ssh.ErrNoAuth
		}
		return nil, nil
	}}
	conf.AddHostKey(key)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _, _, _ = ssh.NewServerConn(c, conf) }()
		}
	}()
	l := ServerLogin{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "root", Password: "right"}
	want := ssh.FingerprintSHA256(key.PublicKey())
	if ev := CheckServer(context.Background(), l); ev.Fingerprint != want || ev.Error != "" {
		t.Errorf("%+v", ev)
	}
	l.HostKey = "SHA256:other"
	if ev := CheckServer(context.Background(), l); ev.Code != CodeHostKey {
		t.Errorf("%+v", ev)
	}
	if n := passwords.Load(); n != 0 {
		t.Fatalf("the password was sent %d times", n)
	}
	l.HostKey = want
	s, _, err := dialServer(context.Background(), l)
	if err != nil {
		t.Fatal(err)
	}
	s.ssh.Close()
	l.Password = "wrong"
	if ev := CheckServer(context.Background(), l); ev.Code != CodeLogin {
		t.Errorf("%+v", ev)
	}
}

func TestOutputHidesSecrets(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	tok := pairing.Encode(pairing.Token{ExitIP: "203.0.113.1", AuthKey: key, Endpoints: map[string]int{"tls": 443}})
	got := withOutput(errors.New("boom"), "port taken\n"+tok+"\nkey: "+key+"\nPass-1", key, "Pass-1").Error()
	if strings.Contains(got, tok[:30]) || strings.Contains(got, key) || strings.Contains(got, "Pass-1") || !strings.Contains(got, "port taken") {
		t.Error(got)
	}
}
