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
	last   atomic.Pointer[accountAnswer]
	silent atomic.Bool // the server does not know the question
	busy   atomic.Bool
}

// ask asks once, in the background unless wait; refused gets the error of a key
// that may not be used.
// accountAnswer is an answer and the key of the route it came over.
type accountAnswer struct {
	acct   users.Account
	via    string
	sealed bool // it came inside the inner layer (a relay route): the server's own word
}

// account is the last answer and the route it came over (nil, "" before one).
func (w *accountWatch) account() (*users.Account, string) {
	if a := w.last.Load(); a != nil {
		return &a.acct, a.via
	}
	return nil, ""
}

// sealed reports whether the last answer came inside the inner layer.
func (w *accountWatch) sealed() bool {
	a := w.last.Load()
	return a != nil && a.sealed
}

// via is the key of the route the pool is on when it asks, and epoch moves on whenever
// the pool changes route: an answer that came while it did is dropped, so no answer is
// taken for the server's own that may have come through a relay (Event.AccountVia).
func (w *accountWatch) ask(ctx context.Context, hub *ingress.LocalHub, via string, epoch *atomic.Int64, refused func(error)) {
	w.askSealed(ctx, hub.AccountSealed, via, epoch, refused)
}

// askWith is ask with the question to put (tests give their own).
func (w *accountWatch) askWith(ctx context.Context, question func(context.Context) (users.Account, error), via string, epoch *atomic.Int64, refused func(error)) {
	w.askSealed(ctx, func(ctx context.Context) (users.Account, bool, error) {
		a, err := question(ctx)
		return a, false, err
	}, via, epoch, refused)
}

// askSealed is askWith with a question that says whether its answer came sealed.
func (w *accountWatch) askSealed(ctx context.Context, question func(context.Context) (users.Account, bool, error), via string, epoch *atomic.Int64, refused func(error)) {
	at := epoch.Load()
	if w.silent.Load() || !w.busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer w.busy.Store(false)
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		a, sealed, err := question(ctx)
		if errors.Is(err, ingress.ErrNoAnswer) {
			w.silent.Store(true)
			return
		}
		if err != nil {
			slog.Debug("account question", "err", err)
			return
		}
		if epoch.Load() != at {
			return // the pool changed route meanwhile: whose answer it was is unknown
		}
		w.last.Store(&accountAnswer{acct: a, via: via, sealed: sealed})
		if err := accountError(a); err != nil {
			refused(err)
		}
	}()
}
