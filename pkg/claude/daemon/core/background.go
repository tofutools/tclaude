package core

import (
	"sync"
)

// Bg tracks fire-and-forget goroutines launched by post-init paths
// (spawn rename+welcome, clone rename, etc.) that touch shared state
// — sqlite, tmux, the agent_messages table — long after the HTTP
// handler that launched them has returned.
//
// Production never drains it; the daemon runs forever. It exists so
// flow tests can drain it in cleanup and guarantee no orphaned
// goroutine is still scribbling into the per-test $HOME/.tclaude/ when
// t.TempDir's RemoveAll fires, or racing the next test's
// db.ResetForTest inside db.Open's sync.Once.
//
// Not a sync.WaitGroup: a background goroutine may launch another (or a
// still-running handler may) while a drain is waking up, and a WaitGroup
// panics on an Add that races a returning Wait ("WaitGroup is reused
// before previous Wait has returned"). A counter under a cond simply
// keeps waiting.
var Bg = func() *bgCounter {
	c := &bgCounter{}
	c.Cond = sync.NewCond(&c.Mu)
	return c
}()

type bgCounter struct {
	Mu   sync.Mutex
	Cond *sync.Cond
	N    int
}

// GoBackground replaces a bare `go f()` for post-init work that
// outlives its HTTP handler. Wraps the launch with the bookkeeping
// WaitForBackgroundForTest drains.
func GoBackground(f func()) {
	Bg.Mu.Lock()
	Bg.N++
	Bg.Mu.Unlock()
	go func() {
		defer func() {
			Bg.Mu.Lock()
			Bg.N--
			if Bg.N == 0 {
				Bg.Cond.Broadcast()
			}
			Bg.Mu.Unlock()
		}()
		f()
	}()
}
