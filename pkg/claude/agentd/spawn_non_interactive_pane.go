package agentd

import (
	"bytes"
	"io"
	"os"
	"sync"
	"time"
)

var paneStdout, paneStderr io.Writer = os.Stdout, os.Stderr

// paneCopy shows a one-shot's output in its pane, on a goroutine of its own: a
// pane that is stopped (Ctrl-S) or slow must not hold up reading the command's
// output. What the pane can no longer take is dropped.
type paneCopy struct {
	mu     sync.Mutex
	wake   *sync.Cond
	chunks []paneChunk
	queued int
	closed bool
	done   chan struct{}
}

type paneChunk struct {
	to   io.Writer
	data []byte
}

func startPaneCopy() *paneCopy {
	p := &paneCopy{done: make(chan struct{})}
	p.wake = sync.NewCond(&p.mu)
	go p.run()
	return p
}

func (p *paneCopy) run() {
	defer close(p.done)
	for {
		p.mu.Lock()
		for len(p.chunks) == 0 && !p.closed {
			p.wake.Wait()
		}
		if len(p.chunks) == 0 {
			p.mu.Unlock()
			return
		}
		chunk := p.chunks[0]
		p.chunks = p.chunks[1:]
		p.queued -= len(chunk.data)
		p.mu.Unlock()
		_, _ = chunk.to.Write(chunk.data)
	}
}

// finish waits until the pane has everything, or for limit.
func (p *paneCopy) finish(limit time.Duration) {
	p.mu.Lock()
	p.closed = true
	p.wake.Signal()
	p.mu.Unlock()
	select {
	case <-p.done:
	case <-time.After(limit):
	}
}

func (p *paneCopy) to(w io.Writer) io.Writer { return paneWriter{p, w} }

type paneWriter struct {
	pane *paneCopy
	to   io.Writer
}

func (w paneWriter) Write(data []byte) (int, error) {
	p := w.pane
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.queued+len(data) <= maxNonInteractiveOutputBytes {
		p.queued += len(data)
		p.chunks = append(p.chunks, paneChunk{to: w.to, data: bytes.Clone(data)})
		p.wake.Signal()
	}
	return len(data), nil
}
