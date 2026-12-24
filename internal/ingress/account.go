package ingress

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/e2e"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// ErrNoAnswer means the server closed the question unanswered: it is older than
// users (before v0.13), or the key may not ask (admin with a user's key).
var ErrNoAnswer = errors.New("the server did not answer")

// Account asks the server about the key this hub uses: whose it is and whether it
// may be used now (expired, out of traffic, too many devices).
func (h *LocalHub) Account(ctx context.Context) (users.Account, error) {
	a, _, err := h.AccountSealed(ctx)
	return a, err
}

// AccountSealed is Account, and whether the answer came inside the inner layer (a relay
// route): the foreign wrote it with the user's own key, so the relay could neither
// read nor forge it.
func (h *LocalHub) AccountSealed(ctx context.Context) (users.Account, bool, error) {
	var a users.Account
	sealed := false
	err := h.ask(ctx, func(s net.Conn) error {
		_, sealed = s.(*e2e.Conn)
		if _, err := s.Write([]byte{tunproto.StreamAccount}); err != nil {
			return err
		}
		return tunproto.ReadJSON(s, &a)
	})
	return a, sealed, err
}

// Admin sends one user-management request; only the server's own key may.
func (h *LocalHub) Admin(ctx context.Context, req users.AdminRequest) (users.AdminReply, error) {
	var r users.AdminReply
	err := h.ask(ctx, func(s net.Conn) error {
		if _, err := s.Write([]byte{tunproto.StreamAdmin}); err != nil {
			return err
		}
		if err := tunproto.WriteJSON(s, req); err != nil {
			return err
		}
		return tunproto.ReadJSON(s, &r)
	})
	if err == nil && r.Error != "" {
		err = errors.New(r.Error)
	}
	return r, err
}

func (h *LocalHub) ask(ctx context.Context, q func(net.Conn) error) error {
	s, err := h.cur.Load().mgr.GetStreamControl(h.node.Alias)
	if err != nil {
		return err
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	_ = s.SetDeadline(time.Now().Add(20 * time.Second))
	err = q(s)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrNoAnswer
	}
	return err
}
