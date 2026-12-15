package pool

import (
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"golang.org/x/time/rate"
)

// The stall watch tells, in the client's log, why a transfer stood still for a second
// or more. It sees only timings and the state of the pipe, never where a stream goes.
// It costs a clock reading per read and write of a watched stream and sends nothing.
const stallAfter = time.Second

var pipeNumbers atomic.Uint32

// stallLog writes the lines of one pool, at most a few at a time.
type stallLog struct {
	alias, label string
	lines        *rate.Limiter
	unlogged     atomic.Int64
}

func newStallLog(alias, label string) *stallLog {
	return &stallLog{alias: alias, label: label, lines: rate.NewLimiter(rate.Every(5*time.Second), 6)}
}

// stallState is what a watched stream remembers. Times are unix nanoseconds.
type stallState struct {
	owedSince atomic.Int64 // our last write that nothing has come back after; 0 when none
	flowing   atomic.Bool  // the last read filled the reader's buffer: more was on its way
}

// asked notes a write: the far end owes an answer from now on.
func (m *monitoredStream) asked() { m.owedSince.Store(time.Now().UnixNano()) }

// answered notes that data (n bytes, into a buffer of size) or a close arrived on a read
// that began at began, and reports a wait of a second or more.
func (m *monitoredStream) answered(began int64, n, size int) {
	now := time.Now().UnixNano()
	owed := m.owedSince.Swap(0)
	wasFlowing := m.flowing.Swap(n > 0 && n == size)
	ys := m.parent
	switch {
	case owed != 0 && now-owed >= int64(stallAfter):
		ys.watched.write("stream waited for an answer", ys, owed, now-owed)
	case owed == 0 && wasFlowing && n > 0 && now-began >= int64(stallAfter):
		// The reader was ready and data had been streaming in: the stream paused.
		ys.watched.write("stream paused in the middle of a transfer", ys, began, now-began)
	}
}

// farEnded reports a read error that the far end caused, which came over the pipe.
func farEnded(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, yamux.ErrConnectionReset)
}

func (l *stallLog) write(msg string, ys *YamuxSession, since, took int64) {
	if l == nil {
		return // a pool that is not watched
	}
	if !l.lines.Allow() {
		l.unlogged.Add(1)
		return
	}
	args := []any{"node", l.alias, "pool", l.label, "took", time.Duration(took).Round(10 * time.Millisecond)}
	args = append(args, ys.describe(since)...)
	if n := l.unlogged.Swap(0); n > 0 {
		args = append(args, "unlogged", n)
	}
	slog.Info(msg, args...)
}

// describe is the pipe's state for a stall line, with a guess at what held up a
// stream that has waited since then.
func (ys *YamuxSession) describe(since int64) []any {
	state := "active"
	if ys.IsDraining() {
		state = "draining"
	}
	return []any{"pipe", ys.id, "mimic", ys.mimicType, "state", state,
		"age", ys.Age().Round(time.Second), "load_mbps", float64(ys.loadKbps.Load()/100) / 10,
		"cap_mbps", ys.CurrentCap(), "streams", ys.ActiveStreams(), "cause", ys.stallCause(since)}
}

// stallCause guesses why a stream of this pipe heard nothing since then:
//   - closed: the pipe is gone
//   - line: nothing at all came over the pipe meanwhile; the line stood still or lost packets
//   - cap: the pipe is at its speed cap, and the stream waits behind the others on it
//   - queue: the pipe is busy; the stream waits behind the other transfers in it
//   - far-end: the pipe is quiet and answers; the destination or the server was slow
func (ys *YamuxSession) stallCause(since int64) string {
	switch {
	case ys.IsClosed():
		return "closed"
	case ys.lastHeard.Load() <= since:
		return "line"
	case ys.limiter != nil && ys.limiter.Tokens() < 0:
		return "cap"
	case ys.getLoad() >= busyMbps:
		return "queue"
	default:
		return "far-end"
	}
}

// streamOpened reports a stream that took long to open.
func (np *NodePool) streamOpened(ys *YamuxSession, began time.Time) {
	if np.watch == nil {
		return
	}
	if took := time.Since(began); took >= stallAfter {
		np.watch.write("slow stream open", ys, began.UnixNano(), int64(took))
	}
}
