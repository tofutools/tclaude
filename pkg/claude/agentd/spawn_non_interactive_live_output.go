package agentd

import (
	"bytes"
	"io"
	"sync"

	"github.com/tofutools/tclaude/pkg/federation/jobstream"
)

var openJobLiveOutput = func(path string) (io.WriteCloser, error) {
	return openFederationJobLiveWriter(path)
}

// jobLiveOutput writes a remote job's output frames to its live file on a
// goroutine of its own, so a slow disk never holds up reading the command's
// pipes. The runner allows only a short time (nonInteractiveLeftoverTime) between the command's
// exit and the end of its output, and takes longer to mean that a leftover
// process still holds the pipes. Writing the file inside that time turned a
// disk stall into a failed job.
type jobLiveOutput struct {
	mu     sync.Mutex
	wake   *sync.Cond
	chunks []jobLiveChunk
	queued [3]int // bytes accepted, by jobstream channel
	closed bool
	err    error
	done   chan struct{}
}

type jobLiveChunk struct {
	channel byte
	data    []byte
}

func startJobLiveOutput(file io.WriteCloser) *jobLiveOutput {
	l := &jobLiveOutput{done: make(chan struct{})}
	l.wake = sync.NewCond(&l.mu)
	go l.run(file)
	return l
}

func (l *jobLiveOutput) run(file io.WriteCloser) {
	defer close(l.done)
	defer func() { _ = file.Close() }()
	frames := jobstream.NewEncoder(file)
	for {
		l.mu.Lock()
		for len(l.chunks) == 0 && !l.closed {
			l.wake.Wait()
		}
		chunks := l.chunks
		l.chunks = nil
		l.mu.Unlock()
		if len(chunks) == 0 {
			return
		}
		for _, chunk := range chunks {
			if _, err := frames.Write(chunk.channel, chunk.data); err != nil {
				l.mu.Lock()
				l.err, l.chunks = err, nil
				l.mu.Unlock()
				return
			}
		}
	}
}

// finish waits until everything accepted is in the file, and returns the first
// write error. The command must have ended. It waits after a timeout or cancel
// too: a follower takes the end of the file as the end of the output.
func (l *jobLiveOutput) finish() error {
	l.mu.Lock()
	l.closed = true
	l.wake.Signal()
	l.mu.Unlock()
	<-l.done
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (l *jobLiveOutput) channel(c byte) io.Writer { return jobLiveChannel{live: l, channel: c} }

type jobLiveChannel struct {
	live    *jobLiveOutput
	channel byte
}

// Write never blocks on the file. It keeps no more than the encoder would
// write, which bounds the memory a stalled disk can use; a write error reaches
// the command as before, through its next write.
func (w jobLiveChannel) Write(p []byte) (int, error) {
	l := w.live
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return 0, l.err
	}
	keep := p[:min(len(p), jobstream.MaxChannel-l.queued[w.channel])]
	if len(keep) > 0 {
		l.queued[w.channel] += len(keep)
		l.chunks = append(l.chunks, jobLiveChunk{channel: w.channel, data: bytes.Clone(keep)})
		l.wake.Signal()
	}
	return len(p), nil
}
