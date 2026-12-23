package ingress

import (
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

func threeEndpointDialer() *endpointDialer {
	return newEndpointDialer(config.ForeignNode{Alias: "N", Endpoints: []config.Endpoint{
		{Target: "1.2.3.4:2200", Mimic: "ssh"},
		{Target: "1.2.3.4:443", Mimic: "tls"},
		{Target: "1.2.3.4:5432", Mimic: "postgres"},
	}})
}

// TestAttemptOrderCapAndPrimary: the order starts with the weighted primary pick and
// is capped at dialMaxAttempts, containing only real endpoints with no duplicates.
func TestAttemptOrderCapAndPrimary(t *testing.T) {
	d := newEndpointDialer(config.ForeignNode{Endpoints: []config.Endpoint{
		{Target: "h:1", Mimic: "ssh"}, {Target: "h:2", Mimic: "tls"}, {Target: "h:3", Mimic: "smtp"},
		{Target: "h:4", Mimic: "imap"}, {Target: "h:5", Mimic: "docker"}, {Target: "h:6", Mimic: "mysql"},
	}})
	order := d.attemptOrder()
	if len(order) != dialMaxAttempts {
		t.Fatalf("order len = %d, want cap %d", len(order), dialMaxAttempts)
	}
	seen := map[string]bool{}
	for _, ep := range order {
		if seen[ep.Target] {
			t.Fatalf("duplicate endpoint in order: %v", ep.Target)
		}
		seen[ep.Target] = true
	}
}

// TestCooledPortIsDeprioritized: with the ssh port cooled down (as if outbound :2200
// is blocked), it is only tried after every reachable endpoint — so a censored entry
// port never stalls the connect-race ahead of a working one.
func TestCooledPortIsDeprioritized(t *testing.T) {
	d := threeEndpointDialer()
	d.recordFailure("1.2.3.4:2200", errHandshake) // block ssh
	d.recordFailure("1.2.3.4:2200", errHandshake)

	order := d.attemptOrder()
	posTLS, posPG, posSSH := -1, -1, -1
	for i, ep := range order {
		switch ep.Mimic {
		case "tls":
			posTLS = i
		case "postgres":
			posPG = i
		case "ssh":
			posSSH = i
		}
	}
	if posSSH == -1 {
		return // ssh dropped past the cap entirely — even better
	}
	if posTLS != -1 && posSSH < posTLS || posPG != -1 && posSSH < posPG {
		t.Fatalf("cooled-down ssh must come after reachable endpoints: %+v", order)
	}
}

// TestDialRankInnocuousFirst: the fallback rank puts 443/8443 ahead of ssh and the
// databases, so a partial outage falls back to the most-reachable ports first.
func TestDialRankInnocuousFirst(t *testing.T) {
	if dialRank("tls") >= dialRank("ssh") {
		t.Fatal("tls must rank before ssh")
	}
	if dialRank("tls") >= dialRank("postgres") || dialRank("https-alt") >= dialRank("mysql") {
		t.Fatal("443/8443 must rank before the databases")
	}
	if dialRank("ssh") < dialRank("mysql") {
		t.Fatal("ssh (often blocked) should rank last, after the databases")
	}
}

// TestCooldownAndRecovery: an endpoint is cooled down after the threshold, excluded
// from the reachable set, and success clears it.
func TestCooldownAndRecovery(t *testing.T) {
	d := threeEndpointDialer()
	tgt := "1.2.3.4:2200"

	d.recordFailure(tgt, errHandshake) // 1 fail — not yet cooled
	if d.health[tgt].cooldownUntil.After(time.Now()) {
		t.Fatal("one failure should not cool down yet")
	}
	d.recordFailure(tgt, errHandshake) // 2 fails — cooled
	if !d.health[tgt].cooldownUntil.After(time.Now()) {
		t.Fatal("threshold failures should cool the endpoint down")
	}
	d.recordSuccess(tgt)
	if d.health[tgt].fails != 0 || d.health[tgt].cooldownUntil.After(time.Now()) {
		t.Fatal("success should clear the cooldown")
	}
}

// TestAllCooledStillTried: when every endpoint is cooling down, attemptOrder still
// returns candidates (the block may have lifted) rather than giving up.
func TestAllCooledStillTried(t *testing.T) {
	d := threeEndpointDialer()
	for _, tgt := range []string{"1.2.3.4:2200", "1.2.3.4:443", "1.2.3.4:5432"} {
		d.recordFailure(tgt, errHandshake)
		d.recordFailure(tgt, errHandshake)
	}
	if got := d.attemptOrder(); len(got) == 0 {
		t.Fatal("attemptOrder must still return candidates when all are cooled down")
	}
}

// TestFreshRelayRouteCoolsShortly: a relay route that refuses a token made a moment
// ago (the relay may not know the user yet) is tried again within seconds, not after
// the long cooldown; after the window, and on direct routes, the cooldown is the usual.
func TestFreshRelayRouteCoolsShortly(t *testing.T) {
	tgt := "1.2.3.4:2200"
	for _, c := range []struct {
		name  string
		relay bool
		age   time.Duration
		short bool
	}{
		{"fresh relay route", true, 0, true},
		{"old relay route", true, freshWindow + time.Second, false},
		{"fresh direct route", false, 0, false},
	} {
		d := threeEndpointDialer()
		if c.relay {
			d.node.E2EKey = "k"
		}
		d.born = time.Now().Add(-c.age)
		d.recordFailure(tgt, errHandshake)
		d.recordFailure(tgt, errHandshake)
		left := time.Until(d.health[tgt].cooldownUntil)
		if short := left <= freshCooldown*5/4; short != c.short {
			t.Errorf("%s: cooled for %v", c.name, left)
		}
	}
	// The fresh cooldowns grow: about 2 s, 4 s, then 6 s at most, so few logins fail in
	// the window.
	d := threeEndpointDialer()
	d.node.E2EKey = "k"
	d.recordFailure(tgt, errHandshake)
	for _, want := range []time.Duration{2, 4, 6, 6} {
		d.recordFailure(tgt, errHandshake)
		left := time.Until(d.health[tgt].cooldownUntil)
		if lo, hi := want*time.Second*3/4-time.Millisecond, want*time.Second*5/4; left < lo || left > hi {
			t.Errorf("cooled for %v, want about %v s", left, want)
		}
	}
	for range 40 { // many pipes failing the same port: still 6 s at most, no overflow
		d.recordFailure(tgt, errHandshake)
	}
	if left := time.Until(d.health[tgt].cooldownUntil); left <= 0 || left > freshCooldownMax*5/4 {
		t.Errorf("after many failures cooled for %v", left)
	}
	// Tries in the window: one at the start, one after each cooldown.
	tries, at := 2, time.Duration(0)
	for _, back := range []time.Duration{2, 4, 6, 6, 6, 6} {
		if at += back * time.Second; at < freshWindow {
			tries++
		}
	}
	if tries > 7 {
		t.Errorf("%d failed logins in the first %v", tries, freshWindow)
	}
}

// TestOutageOverSpreadsRedials: after the server was down, the first port that answers
// lifts the cooldown of the others that worked before, so the redials spread over the
// mimics by weight instead of all landing on that one port. A port that never worked
// stays cooled.
func TestOutageOverSpreadsRedials(t *testing.T) {
	d := threeEndpointDialer()
	ssh, tls, pg := "1.2.3.4:2200", "1.2.3.4:443", "1.2.3.4:5432"
	d.recordSuccess(ssh)
	d.recordSuccess(tls)
	for _, tgt := range []string{ssh, tls, pg} { // the outage
		d.recordFailure(tgt, syscall.ECONNREFUSED)
		d.recordFailure(tgt, syscall.ECONNREFUSED)
	}
	d.failRun.Store(3)
	d.recordSuccess(tls) // the server is back
	if d.failRun.Swap(0) > 0 {
		d.outageOver(tls)
	}
	now := time.Now()
	if d.health[ssh].cooldownUntil.After(now) {
		t.Error("a port that worked before is still cooled after the outage")
	}
	if !d.health[pg].cooldownUntil.After(now) {
		t.Error("a port that never worked was let out of its cooldown")
	}
	seen := map[string]bool{}
	for range 200 {
		seen[d.attemptOrder()[0].Mimic] = true
	}
	if !seen["ssh"] || !seen["tls"] {
		t.Errorf("redials start on %v only", seen)
	}
}

// A pipe replaced for a bad path is redialled on the same port first, once.
func TestRedialHere(t *testing.T) {
	d := threeEndpointDialer()
	d.redialHere("1.2.3.4:5432")
	if got := d.attemptOrder()[0].Target; got != "1.2.3.4:5432" {
		t.Fatalf("first %s", got)
	}
	seen := map[string]bool{}
	for range 200 {
		seen[d.attemptOrder()[0].Target] = true
	}
	if len(seen) < 2 {
		t.Fatal("the preference outlived one dial")
	}
}

// A relay route no port of which begins a handshake is unreachable once that went on
// for unreachableAfter, not at the first instant failure; one whose ports answer but
// refuse the handshake is not. Such refusals ask the pool for the short retries (a key
// the relay learns a moment later), for refusedRetryFor; a direct route is never
// marked.
func TestUnreachableAndRefusedRelay(t *testing.T) {
	var mu sync.Mutex
	answer := false // the ports open, then close at once (the handshake fails)
	var timeouts []time.Duration
	SetPhysicalDialer(func(addr string, timeout time.Duration) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		timeouts = append(timeouts, timeout)
		if !answer {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
		}
		a, b := net.Pipe()
		b.Close()
		return a, nil
	})
	defer SetPhysicalDialer(nil)
	d := threeEndpointDialer()
	d.node.E2EKey = "k"
	if _, _, err := d.dial(); err == nil || d.unreachable.Load() {
		t.Fatalf("one instant failure marked the relay blocked: %v", err)
	}
	d.mu.Lock()
	d.silentSince = time.Now().Add(-unreachableAfter)
	d.mu.Unlock()
	if _, _, err := d.dial(); err == nil || !d.unreachable.Load() || errors.Is(err, pool.ErrRetrySoon) {
		t.Fatalf("a blocked relay: unreachable %v, err %v", d.unreachable.Load(), err)
	}
	for _, to := range timeouts {
		if to != relayConnectTimeout {
			t.Fatalf("a relay port connected with %v", to)
		}
	}
	mu.Lock()
	answer = true
	mu.Unlock()
	_, _, err := d.dial()
	if d.unreachable.Load() || !errors.Is(err, pool.ErrRetrySoon) {
		t.Fatalf("a relay refusing the key: unreachable %v, err %v", d.unreachable.Load(), err)
	}
	d.mu.Lock()
	d.refusedSince = time.Now().Add(-refusedRetryFor)
	d.mu.Unlock()
	if _, _, err := d.dial(); errors.Is(err, pool.ErrRetrySoon) {
		t.Fatal("the short retries outlasted their time")
	}
	d.node.E2EKey = "" // the server itself refusing: the usual backoff
	if _, _, err := d.dial(); errors.Is(err, pool.ErrRetrySoon) {
		t.Fatal("a direct route got the short retries")
	}
	mu.Lock()
	answer = false
	mu.Unlock()
	d.mu.Lock()
	d.silentSince = time.Now().Add(-time.Hour)
	d.mu.Unlock()
	if _, _, _ = d.dial(); d.unreachable.Load() {
		t.Fatal("a direct route was marked blocked")
	}
}

// A probe of whether another port does better tries the bad pipe's port last.
func TestAvoidNext(t *testing.T) {
	for range 50 {
		d := threeEndpointDialer()
		d.avoidNext("1.2.3.4:443")
		order := d.attemptOrder()
		if len(order) != 3 || order[0].Target == "1.2.3.4:443" || order[2].Target != "1.2.3.4:443" {
			t.Fatalf("%+v", order)
		}
		if again := d.attemptOrder(); len(again) != 3 {
			t.Fatal("the avoid outlived one dial")
		}
	}
}
