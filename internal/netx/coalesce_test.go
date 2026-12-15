package netx

import (
	"bytes"
	"io"
	"net"
	"sync"
	"testing"

	"github.com/hashicorp/yamux"
)

// recordingConn records the size of every Write.
type recordingConn struct {
	net.Conn
	mu     sync.Mutex
	writes []int
}

func (r *recordingConn) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.writes = append(r.writes, len(p))
	r.mu.Unlock()
	return r.Conn.Write(p)
}

// TestCoalesceYamux (D15/P2): data headers leave together with their bodies,
// and a peer without the wrapper reads the same stream.
func TestCoalesceYamux(t *testing.T) {
	a, b := net.Pipe()
	rec := &recordingConn{Conn: a}
	cs, err := yamux.Client(CoalesceYamux(rec), nil)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := yamux.Server(b, nil) // plain peer: compatibility
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	defer ss.Close()

	payload := bytes.Repeat([]byte("x"), 1000)
	go func() {
		st, err := cs.Open()
		if err != nil {
			return
		}
		for i := 0; i < 5; i++ {
			_, _ = st.Write(payload)
		}
		st.Close()
	}()
	st, err := ss.Accept()
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(st)
	if err != nil || len(got) != 5000 {
		t.Fatalf("read %d bytes, %v", len(got), err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, n := range rec.writes {
		if n == 1000 {
			t.Fatalf("a data body left without its header: writes %v", rec.writes)
		}
	}
	if !containsInt(rec.writes, 1012) {
		t.Fatalf("no coalesced header+body write: %v", rec.writes)
	}
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
