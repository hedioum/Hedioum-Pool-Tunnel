package pool_test

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
)

// TestStallLab plays an Instagram-like session through a phone's pool over an imitated
// line and reports how often videos freeze. It runs for minutes, so only on request:
//
//	HEDIOUM_STALL_LAB=1 go test ./internal/pool -run TestStallLab -v -timeout 60m
//
// HEDIOUM_STALL_LAB_SECONDS sets the length of each session (default 300),
// HEDIOUM_STALL_LAB_LINE picks one line ("fibre" or "mobile"; default both),
// HEDIOUM_STALL_LAB_NOBULK leaves out the download that runs all along, and
// HEDIOUM_STALL_LAB_LOG prints every line the pool logged.
func TestStallLab(t *testing.T) {
	if os.Getenv("HEDIOUM_STALL_LAB") == "" {
		t.Skip("set HEDIOUM_STALL_LAB=1")
	}
	seconds := 300
	if s, err := strconv.Atoi(os.Getenv("HEDIOUM_STALL_LAB_SECONDS")); err == nil && s > 0 {
		seconds = s
	}
	lines := labLines
	if os.Getenv("HEDIOUM_STALL_LAB_REMOTE") != "" {
		lines = []labLine{{name: os.Getenv("HEDIOUM_STALL_LAB_LINE")}}
	}
	for _, line := range lines {
		if want := os.Getenv("HEDIOUM_STALL_LAB_LINE"); want != "" && want != line.name {
			continue
		}
		t.Run(line.name, func(t *testing.T) {
			r := runStallLab(t, line, time.Duration(seconds)*time.Second)
			t.Log("\n" + r)
		})
	}
}

type labLine struct {
	name             string
	downMbit, upMbit float64
	rtt, jitter      time.Duration
	loss             float64
	queue            int // bytes in the bottleneck, each way
}

var labLines = []labLine{
	{name: "fibre", downMbit: 80, upMbit: 20, rtt: 60 * time.Millisecond, jitter: 5 * time.Millisecond, loss: 0.0005, queue: 512 << 10},
	{name: "mobile", downMbit: 40, upMbit: 10, rtt: 120 * time.Millisecond, jitter: 30 * time.Millisecond, loss: 0.01, queue: 1 << 20},
}

func (l labLine) links() (down, up *labLink) {
	rto := l.rtt + 100*time.Millisecond
	mk := func(mbit float64) *labLink {
		return &labLink{rate: mbit * 1e6 / 8, delay: l.rtt / 2, jitter: l.jitter, loss: l.loss, rto: rto, limit: l.queue}
	}
	return mk(l.downMbit), mk(l.upMbit)
}

// labLog counts what the pool reports.
type labLog struct {
	mu     sync.Mutex
	counts map[string]int
	lines  []string
}

func (h *labLog) Enabled(context.Context, slog.Level) bool { return true }
func (h *labLog) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *labLog) WithGroup(string) slog.Handler            { return h }
func (h *labLog) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	key := r.Message
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
		if r.Message == "draining complete: connection closed" && a.Key == "streams" && a.Value.Int64() > 0 {
			key = "closed a draining pipe that still had streams"
		}
		if a.Key == "cause" {
			key = r.Message + ": " + a.Value.String()
		}
		return true
	})
	h.mu.Lock()
	h.counts[key]++
	h.lines = append(h.lines, time.Now().Format("15:04:05.000 ")+b.String())
	h.mu.Unlock()
	return nil
}

// labStats collects the session's outcome.
type labStats struct {
	mu        sync.Mutex
	videos    int
	frozen    int             // videos with at least one visible freeze
	freezes   []time.Duration // every freeze of 200 ms or more
	startups  []time.Duration
	pages     []time.Duration // a batch of thumbnails, all done
	breaks    int             // a kept connection died under a video
	slowStart int             // a request's first byte came after more than a second
	gaps      int             // an answer paused for more than a second
	bulkBytes atomic.Int64
}

func (s *labStats) add(f func()) {
	s.mu.Lock()
	f()
	s.mu.Unlock()
}

// keptConn is a connection an app keeps open for its requests, as HTTP/2 does.
type keptConn struct {
	dial func() (net.Conn, error)
	c    net.Conn
}

func (k *keptConn) get() (net.Conn, error) {
	if k.c == nil {
		c, err := k.dial()
		if err != nil {
			return nil, err
		}
		k.c = c
	}
	return k.c, nil
}

func (k *keptConn) drop() {
	if k.c != nil {
		k.c.Close()
		k.c = nil
	}
}

// fetch asks for size bytes on c and reads them, adding each piece to got as it comes.
func fetch(c net.Conn, size int, got *atomic.Int64, st *labStats) error {
	if err := labRequest(c, size, 15*time.Millisecond); err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	last, first := time.Now(), true
	for size > 0 {
		n, err := c.Read(buf[:min(size, len(buf))])
		if n > 0 {
			if gap := time.Since(last); gap > time.Second {
				st.add(func() {
					if first {
						st.slowStart++
					} else {
						st.gaps++
					}
				})
			}
			first, last = false, time.Now()
			size -= n
			if got != nil {
				got.Add(int64(n))
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

const labKey = "0123456789abcdef0123456789abcdef"

// TestStallLabServer is the server half of scripts/stall-lab.sh, which runs the two
// halves in network namespaces of their own joined by a line the kernel imitates: real
// TCP with its congestion control, on both ends.
func TestStallLabServer(t *testing.T) {
	addr := os.Getenv("HEDIOUM_STALL_LAB_SERVE")
	if addr == "" {
		t.Skip("run scripts/stall-lab.sh")
	}
	startLabServer(t, addr, labKey, 0)
	select {}
}

func runStallLab(t *testing.T, line labLine, length time.Duration) string {
	target := os.Getenv("HEDIOUM_STALL_LAB_REMOTE") // the kernel imitates the line
	if target == "" {
		target = startLabServer(t, "127.0.0.1:0", labKey, 1<<20).Addr()
		down, up := line.links()
		ingress.SetPhysicalDialer(func(addr string, limit time.Duration) (net.Conn, error) {
			c, err := net.DialTimeout("tcp", addr, limit)
			if err != nil {
				return nil, err
			}
			return shape(c, down, up), nil
		})
		defer ingress.SetPhysicalDialer(nil)
	}
	const key = labKey
	logs := &labLog{counts: map[string]int{}}
	old := slog.Default()
	slog.SetDefault(slog.New(logs))
	defer slog.SetDefault(old)

	// What the Android client asks for (internal/client/node.go).
	node := config.ForeignNode{Alias: "server", TargetIP: "127.0.0.1", AuthToken: key,
		MinConnections: 3, MaxConnections: 20, BandwidthLimitMbps: 60, BandwidthJitterMbps: 15,
		Endpoints: []config.Endpoint{{Target: target, Mimic: "tls"}}}
	hub := ingress.StartLocalHub(node, 1, 2, nil)
	defer hub.Close()
	for deadline := time.Now().Add(20 * time.Second); hub.Stats().ActiveConns < 3; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the pool did not come up")
		}
	}
	dial := func() (net.Conn, error) { return hub.DialTCP("cdn.example:443") }

	st := &labStats{}
	ctx, cancel := context.WithTimeout(context.Background(), length)
	defer cancel()
	var pipes atomic.Int64
	go func() {
		<-ctx.Done()
		pipes.Store(int64(hub.Stats().ActiveConns))
		hub.Close() // ends every transfer still waiting
	}()
	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}

	// One download all along, as an app update or a story upload would be.
	run(func() {
		if os.Getenv("HEDIOUM_STALL_LAB_NOBULK") != "" {
			return
		}
		var k keptConn
		k.dial = dial
		for ctx.Err() == nil {
			c, err := k.get()
			if err != nil {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			go func() { <-ctx.Done(); c.Close() }()
			if fetch(c, 64<<20, &st.bulkBytes, st) != nil {
				k.drop()
			}
		}
		k.drop()
	})
	// The app's own connection for its feed and messages: a little now and then.
	run(func() {
		k := keptConn{dial: dial}
		for ctx.Err() == nil {
			if c, err := k.get(); err == nil {
				if fetch(c, 4<<10, nil, st) != nil {
					k.drop()
				}
			}
			sleepCtx(ctx, time.Duration(10+rand.IntN(10))*time.Second)
		}
		k.drop()
	})
	// Thumbnails and pictures: a handful at once, each on a new connection.
	run(func() {
		for ctx.Err() == nil {
			t0 := time.Now()
			var batch sync.WaitGroup
			for range 6 {
				batch.Add(1)
				go func() {
					defer batch.Done()
					c, err := dial()
					if err != nil {
						return
					}
					defer c.Close()
					_ = fetch(c, (30+rand.IntN(120))<<10, nil, st)
				}()
			}
			batch.Wait()
			took := time.Since(t0)
			st.add(func() { st.pages = append(st.pages, took) })
			sleepCtx(ctx, time.Duration(3000+rand.IntN(2000))*time.Millisecond)
		}
	})
	// The feed: videos one after another on two kept connections, the next two fetched
	// ahead on connections of their own.
	run(func() {
		kept := []*keptConn{{dial: dial}, {dial: dial}}
		for i := 0; ctx.Err() == nil; i++ {
			for range 2 {
				go func() {
					c, err := dial()
					if err != nil {
						return
					}
					defer c.Close()
					_ = fetch(c, 1536<<10, nil, st)
				}()
			}
			v := labVideo{rate: (2.5 + 2.5*rand.Float64()) * 1e6 / 8, length: time.Duration(8+rand.IntN(12)) * time.Second}
			v.play(ctx, kept[i%2], st)
		}
		for _, k := range kept {
			k.drop()
		}
	})
	wg.Wait()
	return st.report(line, length, logs, int(pipes.Load()))
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

type labVideo struct {
	rate   float64 // bytes per second
	length time.Duration
}

// play fetches a video a second at a time, up to eight seconds ahead, and plays it as
// a phone would: start after one second is in, freeze when the data runs out, go on
// once half a second is in again.
func (v labVideo) play(ctx context.Context, k *keptConn, st *labStats) {
	total := int64(v.rate * v.length.Seconds())
	var got, played atomic.Int64
	fetched := make(chan struct{})
	go func() {
		defer close(fetched)
		for done := int64(0); done < total && ctx.Err() == nil; {
			if float64(done-played.Load()) > 8*v.rate {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			n := min(int64(v.rate), total-done)
			c, err := k.get()
			if err == nil {
				if err = fetch(c, int(n), &got, st); err != nil {
					k.drop()
				}
			}
			done = got.Load() // what is missing is asked for again
			if err != nil && ctx.Err() == nil {
				st.add(func() { st.breaks++ })
				time.Sleep(100 * time.Millisecond)
			}
		}
	}()
	t0 := time.Now()
	for got.Load() < min(int64(v.rate), total) {
		if ctx.Err() != nil {
			<-fetched
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	startup := time.Since(t0)
	var pos float64
	var freezes []time.Duration
	stalled, since, last := false, time.Time{}, time.Now()
	for pos < float64(total) && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
		now := time.Now()
		dt := now.Sub(last).Seconds()
		last = now
		g := float64(got.Load())
		if stalled {
			if g-pos >= v.rate/2 || g >= float64(total) {
				stalled = false
				if d := now.Sub(since); d >= 200*time.Millisecond {
					freezes = append(freezes, d)
				}
			}
			continue
		}
		if pos+dt*v.rate > g {
			pos, stalled, since = g, true, now
		} else {
			pos += dt * v.rate
		}
		played.Store(int64(pos))
	}
	<-fetched
	if ctx.Err() != nil {
		return // cut short by the end of the session
	}
	for _, f := range freezes {
		slog.Info("lab: a video froze", "for", f.Round(10*time.Millisecond))
	}
	st.add(func() {
		st.videos++
		st.startups = append(st.startups, startup)
		if len(freezes) > 0 {
			st.frozen++
			st.freezes = append(st.freezes, freezes...)
		}
	})
}

func (st *labStats) report(line labLine, length time.Duration, logs *labLog, pipes int) string {
	st.mu.Lock()
	defer st.mu.Unlock()
	q := func(d []time.Duration, p float64) string {
		if len(d) == 0 {
			return "-"
		}
		s := slices.Clone(d)
		slices.Sort(s)
		return fmt.Sprintf("%.2fs", s[int(p*float64(len(s)-1))].Seconds())
	}
	var frozenFor time.Duration
	for _, f := range st.freezes {
		frozenFor += f
	}
	var b strings.Builder
	if line.downMbit > 0 {
		fmt.Fprintf(&b, "line %s: %.0f/%.0f Mbit/s, RTT %v, loss %.2f%%, %v\n", line.name, line.downMbit, line.upMbit, line.rtt, line.loss*100, length)
	} else {
		fmt.Fprintf(&b, "line %s, %v\n", line.name, length)
	}
	fmt.Fprintf(&b, "videos %d, frozen %d (%.0f%%), freezes %d, frozen for %.1fs, worst %s\n",
		st.videos, st.frozen, 100*float64(st.frozen)/float64(max(1, st.videos)), len(st.freezes), frozenFor.Seconds(), q(st.freezes, 1))
	fmt.Fprintf(&b, "video start median %s, 90%% %s; thumbnails median %s, 90%% %s, worst %s\n",
		q(st.startups, .5), q(st.startups, .9), q(st.pages, .5), q(st.pages, .9), q(st.pages, 1))
	fmt.Fprintf(&b, "kept connections broken under a video %d; first byte later than 1s %d; pauses over 1s %d\n", st.breaks, st.slowStart, st.gaps)
	fmt.Fprintf(&b, "download %.1f Mbit/s; pipes at the end %d\n", float64(st.bulkBytes.Load())*8/1e6/length.Seconds(), pipes)
	logs.mu.Lock()
	defer logs.mu.Unlock()
	keys := make([]string, 0, len(logs.counts))
	for k := range logs.counts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "  log %4d x %s\n", logs.counts[k], k)
	}
	if os.Getenv("HEDIOUM_STALL_LAB_LOG") != "" {
		for _, l := range logs.lines {
			if !strings.HasPrefix(l[13:], "pipe established") {
				b.WriteString("    " + l + "\n")
			}
		}
	}
	return b.String()
}
