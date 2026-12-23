package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// Error codes for a user's key that may not be used now (servers v0.13 and newer).
const (
	CodeAccountDisabled = "account_disabled"
	CodeAccountExpired  = "account_expired"
	CodeAccountQuota    = "account_quota"
	CodeAccountDevices  = "account_devices" // other devices use this key; retried
)

// Account is what the server says about the key in use; the app may show the
// traffic used and the end date. Owner is true for the server's own key.
type Account = users.Account

// accountError turns a refused account into the error the app explains.
func accountError(a users.Account) error {
	code := map[users.Status]string{
		users.Disabled: CodeAccountDisabled, users.Expired: CodeAccountExpired,
		users.Quota: CodeAccountQuota, users.Devices: CodeAccountDevices,
	}[a.State]
	if code == "" {
		return nil
	}
	return coded(code, fmt.Errorf("the server refuses this key for now: %s", a.State))
}

// accountWatch asks the server about the key now and then. A server older than users
// does not answer; it is then left alone.
type accountWatch struct {
	last   atomic.Pointer[users.Account]
	via    atomic.Pointer[string] // the key of the route the last answer came over
	silent atomic.Bool            // the server does not know the question
	busy   atomic.Bool
}

// ask asks once, in the background unless wait; refused gets the error of a key
// that may not be used.
// via is the key of the route the pool is on when it asks: an answer that came through
// a relay may be the relay's own, and names no routes the app takes (Event.AccountVia).
func (w *accountWatch) ask(ctx context.Context, hub *ingress.LocalHub, via string, refused func(error)) {
	if w.silent.Load() || !w.busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer w.busy.Store(false)
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		a, err := hub.Account(ctx)
		if errors.Is(err, ingress.ErrNoAnswer) {
			w.silent.Store(true)
			return
		}
		if err != nil {
			slog.Debug("account question", "err", err)
			return
		}
		w.via.Store(&via)
		w.last.Store(&a)
		if err := accountError(a); err != nil {
			refused(err)
		}
	}()
}
