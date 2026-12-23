package pool

import (
	"sync/atomic"
	"time"
)

// Answers tells whether the far end of a pool still answers its streams: how many
// streams in a row closed without one byte back, and since when. A relay whose foreign
// is down keeps its pipes up and closes every stream it cannot carry, so the pipes look
// healthy while nothing works; this is how the client sees it. It costs one atomic
// load per read of a stream and sees nothing of what a stream carries.
type Answers struct {
	silent     atomic.Int64 // streams in a row that closed unanswered
	silentFrom atomic.Int64 // unix nanoseconds of the first of them; 0 when none
}

// got notes a stream that heard back: the run of silent ones ends.
func (a *Answers) got() {
	if a.silent.Load() != 0 {
		a.silent.Store(0)
		a.silentFrom.Store(0)
	}
}

// unanswered notes a stream that closed with nothing back; opened is when it was opened.
// The run begins when its earliest stream was opened, not when the first one gave up: a
// stream through a relay whose foreign is gone waits out the inner layer's handshake
// before it closes, and the run would otherwise start that much late.
func (a *Answers) unanswered(opened time.Time) {
	a.silent.Add(1)
	at := opened.UnixNano()
	for {
		cur := a.silentFrom.Load()
		if cur != 0 && cur <= at || a.silentFrom.CompareAndSwap(cur, at) {
			return
		}
	}
}

// Silence is the run of unanswered streams and when it began (zero when there is none).
func (a *Answers) Silence() (int, time.Time) {
	n, from := a.silent.Load(), a.silentFrom.Load()
	if n == 0 || from == 0 {
		return 0, time.Time{}
	}
	return int(n), time.Unix(0, from)
}

// Silence is the run of streams of the node, on either sub-pool, that closed without an
// answer, and when it began.
func (hm *HubManager) Silence(nodeAlias string) (int, time.Time) {
	np, err := hm.lookup(nodeAlias)
	if err != nil || np.answers == nil {
		return 0, time.Time{}
	}
	return np.answers.Silence()
}
