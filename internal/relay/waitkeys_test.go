package relay

import (
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// A login with a key the relay does not know yet waits for a sync: a user added on the
// foreign a moment ago gets in at once. The wait is bounded (and jittered), and ends at
// once when no sync can come in time.
func TestWaitKeys(t *testing.T) {
	oldMin, oldMax := keyWaitMin, keyWaitMax
	keyWaitMin, keyWaitMax = 300*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { keyWaitMin, keyWaitMax = oldMin, oldMax })

	ff := newFakeForeign(t)
	r := New(seedKey)
	r.timing = syncTiming{every: time.Hour, pokeGap: 50 * time.Millisecond, retry: time.Hour}
	o := &opener{sess: link(t, ff.serve)}
	r.AddUpstream("nl", o.open, "", nil)
	stop := make(chan struct{})
	defer close(stop)
	r.Run(stop)
	for range 100 { // the first sync, at start
		if ff.syncs1() == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond) // past the gap

	// Alice is added on the foreign: her first login waits for the sync, not longer.
	ff.setUsers(tunproto.RelayUser{Name: "alice", Key: aliceKey})
	began := time.Now()
	keys := r.WaitKeys()
	if took := time.Since(began); !slices.Contains(keys, aliceKey) || took >= keyWaitMin {
		t.Fatalf("keys %v after %v", keys, took)
	}
	// Strangers' pokes do not hold back the sync a login asks for.
	for range 5 {
		r.Poke()
	}
	ff.setUsers(tunproto.RelayUser{Name: "alice", Key: aliceKey}, tunproto.RelayUser{Name: "bob", Key: bobKey})
	time.Sleep(60 * time.Millisecond) // past the logins' gap
	r.Poke()
	began = time.Now()
	keys = r.WaitKeys()
	if took := time.Since(began); !slices.Contains(keys, bobKey) || took >= keyWaitMin {
		t.Fatalf("keys %v after %v", keys, took)
	}

	// A sync that failed ends the wait too.
	time.Sleep(60 * time.Millisecond)
	ff.mu.Lock()
	ff.down = true
	ff.mu.Unlock()
	began = time.Now()
	if keys := r.WaitKeys(); time.Since(began) >= keyWaitMin || !slices.Contains(keys, aliceKey) {
		t.Fatalf("keys %v after %v with the foreign refusing", keys, time.Since(began))
	}

	// A foreign that never answers: the login waits out the bound, no more.
	hung := New(seedKey)
	hung.timing = syncTiming{every: time.Hour, pokeGap: 50 * time.Millisecond, retry: time.Hour}
	block := make(chan struct{})
	defer close(block)
	hung.AddUpstream("nl", func(bool, string) (net.Conn, error) { <-block; return nil, errors.New("closed") }, "", nil)
	hstop := make(chan struct{})
	defer close(hstop)
	hung.Run(hstop)
	began = time.Now()
	_ = hung.WaitKeys()
	if took := time.Since(began); took < keyWaitMin || took > keyWaitMax+200*time.Millisecond {
		t.Fatalf("waited %v with the foreign silent", took)
	}

	// No sync can start before the deadline (the gap after the last one): no wait.
	idle := New(seedKey)
	idle.timing = syncTiming{every: time.Hour, pokeGap: time.Hour, retry: time.Hour}
	u := idle.AddUpstream("nl", o.open, "", nil)
	u.mu.Lock()
	u.loginBegan = time.Now() // a login's sync a moment ago
	u.mu.Unlock()
	began = time.Now()
	if keys := idle.WaitKeys(); keys != nil || time.Since(began) > 50*time.Millisecond {
		t.Fatalf("keys %v after %v with no sync due", keys, time.Since(began))
	}
}

func (f *fakeForeign) syncs1() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.syncs
}
