package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// AppRequest is a Request from the phone's app, which has no command line tool to do
// the steps around the service.
type AppRequest struct {
	Request
	Code  string       `json:"code,omitempty"`  // opens a shared server
	Host  string       `json:"host,omitempty"`  // completes an old-style token
	Plain bool         `json:"plain,omitempty"` // share the token itself
	Login *ServerLogin `json:"login,omitempty"`
}

// AppResponse adds what the tool would have printed.
type AppResponse struct {
	Response
	Share    string `json:"share,omitempty"`
	Passcode string `json:"passcode,omitempty"`
}

// PhoneApp is the service half of the Android app: the same Helper as on the Mac, with
// the engine inside this process.
type PhoneApp struct {
	h     *Helper
	phone *Phone
}

// NewPhoneApp keeps its state in dir, sealed with the 32-byte key.
func NewPhoneApp(dir string, key []byte, phone *Phone) (*PhoneApp, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	st, err := openStore(dir, aead)
	if err != nil {
		// Restored onto another phone, or the phone lost its keys: start afresh.
		slog.Error("the saved servers cannot be read", "err", err)
		_ = os.Rename(filepath.Join(dir, "state.json"), filepath.Join(dir, "state.json.damaged"))
		if st, err = openStore(dir, aead); err != nil {
			return nil, err
		}
	}
	st.OwnerUID = os.Getuid()
	h := &Helper{dir: dir, logs: dir, store: st, conf: phone, lock: phoneLock{phone}, event: Event{State: StateDisconnected}}
	var live atomic.Pointer[engine]
	h.tunnel = func() *http.Client {
		if e := live.Load(); e != nil {
			c := e.tunnelClient()
			c.Timeout = time.Minute
			return c
		}
		return nil
	}
	h.spawn = func(ctx context.Context, cfg EngineConfig, emit func(Event)) error {
		cfg.System = phone
		probe, ping := make(chan struct{}, 1), make(chan struct{}, 1)
		cfg.Probe, cfg.Ping = probe, ping
		h.mu.Lock()
		h.tell = func(msg string) {
			to := probe
			if msg == "ping" {
				to = ping
			}
			select {
			case to <- struct{}{}:
			default:
			}
		}
		h.mu.Unlock()
		e := newEngine(cfg, emit)
		live.Store(e)
		defer func() {
			live.Store(nil)
			h.mu.Lock()
			h.tell = nil
			h.mu.Unlock()
		}()
		return e.run(ctx)
	}
	last := ""
	h.notify = func(s Status) {
		// The counters change every second; nobody redraws a notification for them.
		if now := fmt.Sprint(s.State, s.Code, s.Active, s.ExitIP, s.Locked); now != last {
			last = now
			phone.show(s)
		}
	}
	return &PhoneApp{h, phone}, nil
}

// Run serves the app on a socket in its private directory until ctx ends.
func (a *PhoneApp) Run(ctx context.Context, socket string) error {
	ln, err := Listen(socket)
	if err != nil {
		return err
	}
	go a.h.refreshIranList(ctx)
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			a.h.down()
			return nil
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go a.serve(c)
	}
}

// serve answers one request. Setting up a server sends a line per step first.
func (a *PhoneApp) serve(c net.Conn) {
	defer c.Close()
	if uid, err := peerUID(c); err != nil || uid != os.Getuid() {
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
	var req AppRequest
	out := json.NewEncoder(c)
	if json.NewDecoder(io.LimitReader(c, maxRequest)).Decode(&req) != nil {
		_ = out.Encode(Response{Error: "bad request"})
		return
	}
	switch {
	case req.Cmd == "server-check" && req.Login != nil:
		_ = out.Encode(CheckServer(context.Background(), *req.Login))
	case req.Cmd == "server-setup" && req.Login != nil:
		_ = out.Encode(SetupServer(context.Background(), *req.Login, func(step SetupEvent) { _ = out.Encode(step) }))
	default:
		_ = out.Encode(a.Do(req))
	}
}

// Do answers one request.
func (a *PhoneApp) Do(req AppRequest) AppResponse {
	fail := func(err error) AppResponse {
		st := a.h.status()
		return AppResponse{Response: Response{Error: err.Error(), Code: ErrorCode(err), Status: &st}}
	}
	if req.Cmd == "add" {
		name, token, err := readServer(req.Token, req.Code, req.Host)
		if err != nil {
			return fail(err)
		}
		if strings.TrimSpace(req.Name) == "" {
			req.Name = name
		}
		req.Token = token
	}
	resp := AppResponse{Response: a.h.handle(req.Request)}
	if req.Cmd == "share" && resp.OK {
		resp.Share, resp.Text = resp.Text, ""
		if !req.Plain {
			name := ""
			for _, s := range resp.Status.Servers {
				if s.ID == req.ID {
					name = s.Name
				}
			}
			var err error
			if resp.Share, resp.Passcode, err = SealShare(name, resp.Share); err != nil {
				return fail(err)
			}
		}
	}
	return resp
}

// readServer understands everything a user may paste: a shared text with its code, an
// old token with the server's address, or a pairing token.
func readServer(text, code, host string) (name, token string, err error) {
	if IsShare(text) {
		return OpenShare(text, code)
	}
	if host != "" {
		token, err = UpgradeToken(context.Background(), text, host)
		return "", token, err
	}
	return "", text, nil
}
