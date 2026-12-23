package pool

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// A run of streams that close with nothing back is counted until one hears back.
func TestAnswers(t *testing.T) {
	var a Answers
	if n, from := a.Silence(); n != 0 || !from.IsZero() {
		t.Fatal(n, from)
	}
	t0 := time.Unix(1000, 0)
	a.unanswered(t0)
	a.unanswered(t0.Add(time.Second))
	if n, from := a.Silence(); n != 2 || !from.Equal(t0) {
		t.Fatal(n, from)
	}
	a.got()
	if n, _ := a.Silence(); n != 0 {
		t.Fatal(n)
	}
	a.unanswered(t0.Add(5 * time.Second))
	if n, from := a.Silence(); n != 1 || !from.Equal(t0.Add(5*time.Second)) {
		t.Fatal(n, from)
	}
	// A stream opened earlier that gave up later moves the start back to its opening.
	a.unanswered(t0.Add(2 * time.Second))
	if n, from := a.Silence(); n != 2 || !from.Equal(t0.Add(2*time.Second)) {
		t.Fatal(n, from)
	}
}

// A stream that closes without a byte back counts as silent, once however often it
// is closed.
func TestStreamsFeedAnswers(t *testing.T) {
	a := &Answers{}
	ys := &YamuxSession{answers: a}
	c, peer := net.Pipe()
	defer peer.Close()
	m := &monitoredStream{parent: ys, cancel: func() {}, Conn: c}
	m.Close()
	m.Close()
	if n, _ := a.Silence(); n != 1 {
		t.Fatal("silent closes counted", n)
	}
}

// A pipe whose check goes unanswered is kept while its streams move data out (an upload
// hears little back), and closed when nothing moves.
func TestProbeKeepsAnUploadingPipe(t *testing.T) {
	mk := func() (*YamuxSession, net.Conn) {
		a, b := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, b) }() // takes everything, answers nothing
		cli, err := yamux.Client(a, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cli.Close(); b.Close() })
		return NewYamuxSession(cli, 1000, 0, "tls", NewLifecyclePolicy("k")), b
	}
	np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{}), lost: func() {}}
	up, _ := mk()
	st, err := up.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	go func() {
		buf := make([]byte, 1024)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := st.Write(buf); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	idle, _ := mk()
	done := make(chan struct{}, 2)
	up.probing.Store(true)
	idle.probing.Store(true)
	go func() { np.probePipe(up); done <- struct{}{} }()
	go func() { np.probePipe(idle); done <- struct{}{} }()
	<-done
	<-done
	close(stop)
	if up.IsClosed() {
		t.Error("a pipe carrying an upload was closed by its check")
	}
	if !idle.IsClosed() {
		t.Error("a pipe that answers nothing and moves nothing was kept")
	}
}
