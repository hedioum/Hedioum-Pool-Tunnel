package client

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// installedVersion reads the version out of "hedioum-tunnel version": its second word,
// without the "v". Anything else is "": unknown.
func installedVersion(line string) string {
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != "hedioum-tunnel" {
		return ""
	}
	if v := strings.TrimPrefix(f[1], "v"); update.ValidVersion(v) {
		return v
	}
	return ""
}

// outdated reports whether the server runs an older program than the one this app
// installs. An unknown version is not called old.
func (v survey) outdated() bool {
	return v.installed != "" && update.Newer(targetServerVersion(), v.installed)
}

// UpdateServer replaces the program of a server that is already set up by the one of
// this app's release (or the pinned one, see serverBinaryFor), and restarts it. The server takes the old program back by itself unless this
// app logs in again, finds the tunnel answering and confirms within 3 minutes.
func UpdateServer(ctx context.Context, l ServerLogin, emit func(SetupEvent)) SetupEvent {
	l.Domain = "" // the update keeps the server's settings; verify must not expect another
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
		return failed(coded(CodeReverted, errors.New("an earlier change is being undone; try again in 3 minutes")))
	}
	if v.config == nil {
		return failed(coded(CodeUnsupported, errors.New("Hedioum is not set up on this server")))
	}
	if _, err := v.existingToken(s.ip); err != nil {
		return failed(err)
	}
	_, known := serverAssets[v.arch]
	switch {
	case !known:
		return failed(coded(CodeUnsupported, fmt.Errorf("processor %s", v.arch)))
	case !v.systemd:
		return failed(coded(CodeUnsupported, errors.New("the server does not use systemd")))
	case !v.fetch:
		return failed(coded(CodeUnsupported, errors.New("the server needs curl or wget, and sha256sum")))
	case v.installed == "":
		return failed(errors.New("cannot tell which version the server runs"))
	case !v.outdated():
		return SetupEvent{Done: true, Installed: v.installed}
	}
	hide := func(out string, err error) error { return withOutput(err, out, l.Password, v.key()) }
	emit(SetupEvent{Step: "download"})
	bin, err := s.serverBinaryFor(v.arch)
	if err != nil {
		return failed(err)
	}
	if !update.Newer(bin.version, v.installed) { // this version was never released: the pin is no newer
		return SetupEvent{Done: true, Installed: v.installed}
	}
	part := func(name string) string {
		return fmt.Sprintf("URL='%s'\nSUM='%s'\n%s\n%s\n", bin.url, bin.sum, setupScript, name)
	}
	if out, err := s.run(4*time.Minute, s.sudo, part("download")); err != nil {
		return failed(hide(out, err))
	}
	emit(SetupEvent{Step: "configure"})
	if out, err := s.run(30*time.Second, s.sudo, part("upgrade")); err != nil {
		_, _ = s.run(30*time.Second, s.sudo, part("revert"))
		return failed(hide(out, err))
	}
	emit(SetupEvent{Step: "verify"})
	select { // until the restart is behind us; confirm checks that it really was
	case <-time.After(8 * time.Second):
	case <-ctx.Done():
	}
	ev, err := verify(ctx, l, plan{version: bin.version})
	if err != nil {
		return failed(coded(CodeReverted, fmt.Errorf("%w; the server goes back to its old version by itself within 3 minutes", err)))
	}
	ev.Installed = bin.version
	return ev
}

// RestartServer restarts Hedioum on a server, without changing anything there. The
// restart waits until this SSH session is over (it may run through the tunnel), and
// the app logs in again to see the tunnel answer.
func RestartServer(ctx context.Context, l ServerLogin, emit func(SetupEvent)) SetupEvent {
	l.Domain = ""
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
	switch {
	case v.pending:
		return failed(coded(CodeReverted, errors.New("an earlier change is being undone; try again in 3 minutes")))
	case v.config == nil:
		return failed(coded(CodeUnsupported, errors.New("Hedioum is not set up on this server")))
	case !v.systemd:
		return failed(coded(CodeUnsupported, errors.New("the server does not use systemd")))
	}
	if _, err := v.existingToken(s.ip); err != nil {
		return failed(err)
	}
	emit(SetupEvent{Step: "restart"})
	if out, err := s.run(30*time.Second, s.sudo, plan{}.script(s.ip, "restart")); err != nil {
		return failed(withOutput(err, out, l.Password, v.key()))
	}
	emit(SetupEvent{Step: "verify"})
	select { // until the restart is behind us
	case <-time.After(8 * time.Second):
	case <-ctx.Done():
	}
	ev, err := verify(ctx, l, plan{restart: true})
	if err != nil {
		return failed(err)
	}
	ev.Installed = v.installed
	return ev
}
