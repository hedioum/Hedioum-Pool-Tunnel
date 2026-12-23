package client

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	var conns, asked atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if asked.Add(1) == 1 {
			time.Sleep(400 * time.Millisecond) // opening costs extra and must not count
		}
		time.Sleep(20 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	s.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			conns.Add(1)
		}
	}
	s.Start()
	defer s.Close()
	d, err := roundTrip(context.Background(), &http.Transport{}, s.URL)
	if err != nil || d < 20*time.Millisecond || d > 300*time.Millisecond || conns.Load() != 1 {
		t.Errorf("%v %v, %d connections", d, err, conns.Load())
	}
	bad := httptest.NewServer(http.NotFoundHandler())
	defer bad.Close()
	if _, err := roundTrip(context.Background(), &http.Transport{}, bad.URL); err == nil {
		t.Error("an error page counts as a ping")
	}
}

// Through a relay the ping to the server is a question the server answers; the first
// one (it may open a stream on the relay's own pool) does not count, and a relay that
// closes it unanswered gives no figure.
func TestServerRoundTrip(t *testing.T) {
	n := 0
	d, err := serverRoundTrip(context.Background(), func(context.Context) (int, string, error) {
		n++
		if n == 1 {
			time.Sleep(300 * time.Millisecond)
		}
		time.Sleep(10 * time.Millisecond)
		return 2, "0.14.0", nil
	})
	if err != nil || d < 10*time.Millisecond || d > 200*time.Millisecond || n != 2 {
		t.Errorf("%v %v after %d questions", d, err, n)
	}
	if _, err := serverRoundTrip(context.Background(), func(context.Context) (int, string, error) { return 1, "", nil }); err == nil {
		t.Error("an unanswered question counts as a ping")
	}
}
