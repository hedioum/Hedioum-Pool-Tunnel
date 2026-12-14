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
