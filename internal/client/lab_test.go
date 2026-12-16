package client

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// The two halves of scripts/slow-link-lab.sh; without it they do nothing.

func TestLabTarget(t *testing.T) {
	if os.Getenv("HEDIOUM_LAB") != "target" {
		t.Skip("run scripts/slow-link-lab.sh")
	}
	http.HandleFunc("/down", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.FormValue("n"))
		b := make([]byte, 32<<10)
		for ; n > 0; n -= len(b) {
			if _, err := w.Write(b[:min(n, len(b))]); err != nil {
				return
			}
		}
	})
	http.HandleFunc("/up", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	})
	t.Fatal(http.ListenAndServe("9.9.9.9:80", nil))
}

// stuckConn can turn into a pipe that died without a sign, as behind a mobile NAT.
type stuckConn struct {
	net.Conn
	stuck atomic.Bool
	ended chan struct{}
	once  sync.Once
}

func (c *stuckConn) Write(b []byte) (int, error) {
	if c.stuck.Load() {
		return len(b), nil
	}
	return c.Conn.Write(b)
}

func (c *stuckConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.stuck.Load() {
		<-c.ended
		return 0, net.ErrClosed
	}
	return n, err
}

func (c *stuckConn) Close() error {
	c.once.Do(func() { close(c.ended) })
	return c.Conn.Close()
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func TestLabClient(t *testing.T) {
	if os.Getenv("HEDIOUM_LAB") != "client" {
		t.Skip("run scripts/slow-link-lab.sh")
	}
	node, err := ParseToken(pairing.Encode(pairing.Token{ExitIP: "203.0.113.2", AuthKey: os.Getenv("HEDIOUM_LAB_KEY"),
		Endpoints: map[string]int{"tls": 443, "imaps": 993, "smtps": 465}}))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var pipes []*stuckConn
	phys := &Physical{}
	ingress.SetPhysicalDialer(func(addr string, limit time.Duration) (net.Conn, error) {
		c, err := phys.DialPipe(addr, limit)
		if err != nil {
			return nil, err
		}
		s := &stuckConn{Conn: c, ended: make(chan struct{})}
		mu.Lock()
		pipes = append(pipes, s)
		mu.Unlock()
		return s, nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	hub := ingress.StartLocalHub(node, udpMinPipes, udpMaxPipes, ln)
	defer hub.Close()
	web := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		host, port, _ := net.SplitHostPort(addr)
		return dialSocks(ctx, hub.Addr(), host, port)
	}}}
	down := func(ctx context.Context, n int) (int64, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://9.9.9.9/down?n=%d", n), nil)
		resp, err := web.Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return io.Copy(io.Discard, resp.Body)
	}
	for {
		if n, _ := down(context.Background(), 1000); n == 1000 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Printf("first page after        %6.1f s\n", time.Since(start).Seconds())
	time.Sleep(6 * time.Second)

	// pages opens small pages in a row for a while and reports how long each took.
	pages := func(label string, d time.Duration) {
		var took []time.Duration
		failed := 0
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(150 * time.Millisecond) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			t0 := time.Now()
			var bad atomic.Bool
			var wg sync.WaitGroup
			for range 4 { // what one page needs at once
				wg.Add(1)
				go func() {
					defer wg.Done()
					if n, err := down(ctx, 20000); err != nil || n != 20000 {
						bad.Store(true)
					}
				}()
			}
			wg.Wait()
			if bad.Load() {
				failed++
			}
			took = append(took, time.Since(t0))
			cancel()
		}
		slices.Sort(took)
		at := func(q float64) float64 { return took[int(q*float64(len(took)-1))].Seconds() }
		fmt.Printf("%-23s median %5.2f s   90%% %5.2f s   worst %5.2f s   failed %d/%d\n", label, at(.5), at(.9), at(1), failed, len(took))
	}
	// bulk keeps n transfers going while during runs, and reports their speed.
	bulk := func(label string, n int, up bool, d time.Duration, during func()) {
		ctx, cancel := context.WithCancel(context.Background())
		rx0, tx0 := phys.Traffic()
		t0 := time.Now()
		var wg sync.WaitGroup
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for ctx.Err() == nil {
					if up {
						req, _ := http.NewRequestWithContext(ctx, "POST", "http://9.9.9.9/up", io.LimitReader(zeros{}, 1<<30))
						if resp, err := web.Do(req); err == nil {
							resp.Body.Close()
						}
					} else {
						_, _ = down(ctx, 1<<30)
					}
				}
			}()
		}
		if during != nil {
			during()
		}
		time.Sleep(time.Until(t0.Add(d)))
		rx, tx := phys.Traffic()
		moved := rx - rx0
		if up {
			moved = tx - tx0
		}
		fmt.Printf("%-23s %6.1f Mbit/s with %d pipes\n", label, float64(moved)*8/1e6/time.Since(t0).Seconds(), hub.Stats().ActiveConns)
		cancel()
		wg.Wait()
		time.Sleep(3 * time.Second)
	}
	pages("pages, quiet line", 8*time.Second)
	bulk("1 download", 1, false, 15*time.Second, nil)
	bulk("8 downloads", 8, false, 20*time.Second, nil)
	bulk("8 uploads", 8, true, 20*time.Second, nil)
	bulk("  (4 downloads)", 4, false, 0, func() { pages("pages while downloading", 15*time.Second) })
	bulk("  (4 uploads)", 4, true, 0, func() { pages("pages while uploading", 15*time.Second) })
	time.Sleep(5 * time.Second)
	mu.Lock()
	for i, p := range pipes { // half of them
		if i%2 == 0 {
			p.stuck.Store(true)
		}
	}
	mu.Unlock()
	pages("pages after pipes died", 25*time.Second)
}
