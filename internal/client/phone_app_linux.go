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
	"runtime"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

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
	st.ensureDevice()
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
		tell := engineMessages(&cfg)
		h.mu.Lock()
		h.tell = tell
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
	go a.h.upd.run(ctx)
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
	if !req.setUp(out) {
		_ = out.Encode(a.Do(req))
	}
}

// Do answers one request.
func (a *PhoneApp) Do(req AppRequest) AppResponse {
	resp, _ := req.answer(func(r Request) (Response, error) { return a.h.handle(r), nil })
	return resp
}

// Updates turns on the updater, which keeps its files in dir: a folder of the app's own
// that the system installer can be shown. Call it before Run.
func (a *PhoneApp) Updates(dir string) {
	if update.PublicKey != "" {
		a.h.attachUpdater(phoneUpdates(dir))
	}
}

// UpdateFile is where a verified release waits for the user to install it.
func UpdateFile(dir string) string { return filepath.Join(dir, "hedioum.apk") }

// phoneUpdates fetches and verifies a release and leaves it at UpdateFile; only the user
// can install it, through Android's installer.
func phoneUpdates(dir string) updatePlatform {
	p := updatePlatform{dir: dir, ready: UpdateFile(dir)}
	switch runtime.GOARCH {
	case "arm64":
		p.key = update.AndroidARM64
	case "arm":
		p.key = update.AndroidARMv7
	}
	p.apply = func(context.Context, string) error { return errors.New("the system installer installs it") }
	return p
}
