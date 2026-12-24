package relay

import (
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// Key sync timing (tunproto.StreamRelaySync). The relay holds a long poll open on each
// foreign: the foreign answers it when its users change (a user added there is known
// here within a moment) or after the wait, and the relay asks again. Nothing an app or
// a prober does on the relay's ports makes it talk to the foreign: an unknown key goes
// to the decoy at once, like on any server.
const (
	// syncWait is how long (seconds) the foreign may hold a long poll; a little is
	// taken off at random each time, so two relays never share a rhythm.
	syncWait = 50
	// syncEvery is the pause between two polls when the foreign answered a long poll at
	// once with no change (one that does not wait): a plain poll then.
	syncEvery = 2 * time.Minute
	// syncRetry is how soon a sync that failed is tried again.
	syncRetry = 5 * time.Second
	// syncTimeout bounds one sync beyond the time the foreign may hold it.
	syncTimeout = 15 * time.Second
)

// syncTiming is the sync rhythm of one relay (the constants above; tests shorten it).
type syncTiming struct {
	wait         int // seconds the foreign may hold a poll
	every, retry time.Duration
}

var defaultSyncTiming = syncTiming{wait: syncWait, every: syncEvery, retry: syncRetry}

// Run keeps every upstream's list in sync until stop closes.
func (r *Relay) Run(stop <-chan struct{}) {
	for _, u := range r.Upstreams() {
		go r.syncLoop(u, stop)
	}
}

// syncLoop fetches u's whole list at once and after every failure, then holds a long
// poll on it: each answer with changes is applied, and the next poll starts at once.
func (r *Relay) syncLoop(u *Upstream, stop <-chan struct{}) {
	full := true
	for {
		select {
		case <-stop:
			return
		default:
		}
		since, wait := int64(0), 0
		if !full {
			u.mu.Lock()
			since = u.gen
			u.mu.Unlock()
			wait = max(1, r.timing.wait-rand.IntN(max(1, r.timing.wait/5)))
		}
		began := time.Now()
		changed, err := r.sync(u, since, wait)
		if err != nil {
			slog.Debug("relay: sync failed", "upstream", u.Name, "err", err)
			full = true
			if !sleepUnless(stop, r.timing.retry) {
				return
			}
			continue
		}
		full = false
		if wait > 0 && !changed && time.Since(began) < time.Duration(wait)*time.Second/2 {
			// The foreign did not hold the poll: ask again later, not in a loop.
			if !sleepUnless(stop, r.timing.every+time.Duration(rand.Int64N(int64(10*time.Second)))) {
				return
			}
		}
	}
}

func sleepUnless(stop <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-stop:
		return false
	case <-t.C:
		return true
	}
}

// SyncOnce asks u for its whole user list over its pool and applies the answer: the
// keys it no longer lists stop working, and their pipes close.
func (r *Relay) SyncOnce(u *Upstream) error {
	_, err := r.sync(u, 0, 0)
	return err
}

// sync runs one exchange with u: the whole list (since 0), or a long poll from
// generation since held up to wait seconds. changed says the answer carried a list.
func (r *Relay) sync(u *Upstream, since int64, wait int) (changed bool, err error) {
	rep, err := u.fetch(since, wait)
	if err != nil {
		u.mu.Lock()
		u.syncErr = err.Error()
		u.mu.Unlock()
		return false, err
	}
	if !rep.Full {
		// No change since the generation it holds.
		u.mu.Lock()
		u.lastSync, u.syncErr = time.Now(), ""
		u.mu.Unlock()
		return false, nil
	}
	u.mu.Lock()
	before := len(u.users)
	next := applySync(u.users, rep)
	u.mu.Unlock()
	r.setUsers(u, rep.Gen, next)
	if before != len(next) {
		slog.Info("relay: users synced", "upstream", u.Name, "users", len(next), "gen", rep.Gen)
	}
	if u.cachePath != "" {
		if err := saveCache(u.cachePath, rep.Gen, next); err != nil {
			slog.Warn("relay: the user list cannot be cached; a restart while the foreign is down will let nobody in", "path", u.cachePath, "err", err)
		}
	}
	return true, nil
}

// fetch runs one StreamRelaySync exchange: since 0 asks for the full list, so the relay
// never misses a removal whatever it held before; a later poll gets the full list
// again whenever anything changed.
func (u *Upstream) fetch(since int64, wait int) (tunproto.SyncReply, error) {
	var rep tunproto.SyncReply
	st, err := u.open(false, "")
	if err != nil {
		return rep, err
	}
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(time.Duration(wait)*time.Second + syncTimeout))
	if err := tunproto.WriteSyncRequest(st, tunproto.SyncRequest{Since: since, Wait: wait}); err != nil {
		return rep, err
	}
	// The answer comes in frames of a few hundred users: ReadSyncReply joins them.
	if rep, err = tunproto.ReadSyncReply(st); err != nil {
		return rep, err
	}
	if !rep.Full && (rep.Gen == 0 || since == 0 || rep.Gen != since) {
		return rep, errors.New("sync reply without a list for a generation the relay does not hold")
	}
	return rep, nil
}
