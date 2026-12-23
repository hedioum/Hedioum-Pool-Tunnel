package relay

import (
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// Key sync timing (tunproto.StreamRelaySync).
const (
	// syncEvery is how often each foreign is asked for its users.
	syncEvery = 2 * time.Minute
	// syncPokeGap is the shortest time between two syncs a stranger asked for: a
	// failed handshake may be a user the relay does not know yet, or a scanner.
	syncPokeGap = 10 * time.Second
	// syncRetry is how soon a sync that failed is tried again.
	syncRetry = 5 * time.Second
	// syncTimeout bounds one sync.
	syncTimeout = 15 * time.Second
)

// syncTiming is the sync rhythm of one relay (the constants above; tests shorten it).
type syncTiming struct{ every, pokeGap, retry time.Duration }

var defaultSyncTiming = syncTiming{every: syncEvery, pokeGap: syncPokeGap, retry: syncRetry}

// Poke asks every upstream for its users soon, at most once per syncPokeGap each:
// someone failed to authenticate, maybe with a key the relay has not seen yet.
func (r *Relay) Poke() {
	for _, u := range r.Upstreams() {
		select {
		case u.poke <- struct{}{}:
		default:
		}
	}
}

// Run keeps every upstream's list in sync until stop closes.
func (r *Relay) Run(stop <-chan struct{}) {
	for _, u := range r.Upstreams() {
		go r.syncLoop(u, stop)
	}
}

// syncLoop syncs u at once, then every syncEvery (a little jitter, so two relays
// never share a rhythm), sooner after a failure or a poke.
func (r *Relay) syncLoop(u *Upstream, stop <-chan struct{}) {
	var last time.Time
	wait := time.Duration(0)
	for {
		timer := time.NewTimer(wait)
		poked := false
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		case <-u.poke:
			timer.Stop()
			poked = true
		}
		if gap := r.timing.pokeGap - time.Since(last); poked && gap > 0 {
			// Too soon after the last one: sync once the gap is over. That sync
			// answers the pokes that came meanwhile too.
			if !sleepUnless(stop, gap) {
				return
			}
			select {
			case <-u.poke:
			default:
			}
		}
		last = time.Now()
		if err := r.SyncOnce(u); err != nil {
			slog.Debug("relay: sync failed", "upstream", u.Name, "err", err)
			wait = r.timing.retry
			continue
		}
		wait = r.timing.every + time.Duration(rand.Int64N(int64(10*time.Second)))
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

// SyncOnce asks u for its users over its pool and applies the answer: the keys
// it no longer lists stop working, and their pipes close.
func (r *Relay) SyncOnce(u *Upstream) error {
	began := time.Now()
	u.mu.Lock()
	u.syncBegan = began
	u.mu.Unlock()
	defer u.syncEnded(began)
	rep, err := u.fetch()
	if err != nil {
		u.mu.Lock()
		u.syncErr = err.Error()
		u.mu.Unlock()
		return err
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
	return nil
}

// fetch runs one StreamRelaySync exchange. It always asks for the full list: the
// relay then never misses a removal, whatever it held before.
func (u *Upstream) fetch() (tunproto.SyncReply, error) {
	var rep tunproto.SyncReply
	st, err := u.open(false, "")
	if err != nil {
		return rep, err
	}
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(syncTimeout))
	if err := tunproto.WriteSyncRequest(st, tunproto.SyncRequest{}); err != nil {
		return rep, err
	}
	// The answer comes in frames of a few hundred users: ReadSyncReply joins them.
	if rep, err = tunproto.ReadSyncReply(st); err != nil {
		return rep, err
	}
	if !rep.Full && len(rep.Users) == 0 && rep.Gen == 0 {
		return rep, errors.New("empty sync reply")
	}
	return rep, nil
}

// syncEnded wakes the handshakes waiting for a sync (WaitKeys).
func (u *Upstream) syncEnded(began time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.doneBegan = began
	close(u.synced)
	u.synced = make(chan struct{})
}

// keyWaitMin and keyWaitMax bound how long a handshake with an unknown key waits for
// the relay's next sync (a random time between the two each time): a user added on the
// foreign a moment ago gets in on the first try rather than after the next one.
var keyWaitMin, keyWaitMax = 2 * time.Second, 3 * time.Second

// WaitKeys is the mimics' MoreKeys on a relay: a well-formed tunnel login matched no
// key. It asks every upstream for its users at once (Poke) and waits until each one
// that can sync before the deadline has done a sync begun after this call, or until the
// deadline, then returns the keys as they are now (nil when no sync can come in time;
// the login then goes to the decoy at once, as it would on any server).
//
// To a prober this is a server that took a moment to answer, within the bound: the
// wait ends with the sync (a round trip to the foreign) or the jittered deadline.
func (r *Relay) WaitKeys() []string {
	start := time.Now()
	deadline := start.Add(keyWaitMin + rand.N(keyWaitMax-keyWaitMin+1))
	var due []*Upstream
	for _, u := range r.Upstreams() {
		u.mu.Lock()
		// The sync loop leaves pokeGap between the starts of two syncs.
		next := u.syncBegan.Add(r.timing.pokeGap)
		u.mu.Unlock()
		if next.Before(deadline) {
			due = append(due, u)
		}
	}
	if len(due) == 0 {
		return nil
	}
	r.Poke()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for _, u := range due {
		for {
			u.mu.Lock()
			done, ch := !u.doneBegan.Before(start), u.synced
			u.mu.Unlock()
			if done {
				break
			}
			select {
			case <-ch:
				continue
			case <-timer.C:
				return r.Keys()
			}
		}
	}
	return r.Keys()
}
