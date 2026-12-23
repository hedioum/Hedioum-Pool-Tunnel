package pool

import (
	"net"
	"testing"
	"time"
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
