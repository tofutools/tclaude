//go:build !windows

package executil

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func runDrained(cmd *exec.Cmd, start, wait func() error, leftover time.Duration) error {
	var readers []*pipeReader
	var writeEnds []*os.File
	closeAll := func() {
		for _, w := range writeEnds {
			_ = w.Close()
		}
		for _, r := range readers {
			_ = r.pipe.Close()
		}
	}
	// nil and files go to the command as they are, as in os/exec.
	pipeTo := func(to io.Writer) (io.Writer, error) {
		if _, file := to.(*os.File); file || to == nil {
			return to, nil
		}
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		readers = append(readers, &pipeReader{pipe: r, to: to, done: make(chan struct{})})
		writeEnds = append(writeEnds, w)
		return w, nil
	}
	stdout, stderr := cmd.Stdout, cmd.Stderr
	out, err := pipeTo(stdout)
	if err != nil {
		return err
	}
	// One writer for both gets one pipe, so that it is written to by one reader.
	errOut := out
	if !sameWriter(stdout, stderr) {
		if errOut, err = pipeTo(stderr); err != nil {
			closeAll()
			return err
		}
	}
	cmd.Stdout, cmd.Stderr = out, errOut
	err = start()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err != nil {
		closeAll()
		return err
	}
	for _, w := range writeEnds {
		_ = w.Close()
	}
	for _, r := range readers {
		go r.run()
	}

	err = wait()
	timer := time.NewTimer(leftover)
	defer timer.Stop()
	expired := false
	for _, r := range readers {
		if !expired {
			select {
			case <-r.done:
				continue
			case <-timer.C:
				expired = true
			}
		}
		r.stopWaiting()
	}
	for _, r := range readers {
		<-r.done
		if err == nil {
			err = r.err
		}
	}
	return err
}

func sameWriter(a, b io.Writer) bool {
	defer func() { _ = recover() }() // of types that cannot be compared
	return a != nil && a == b
}

// pipeReader copies one pipe to its writer until the pipe ends, or until
// stopWaiting: then it takes what is there and no more.
type pipeReader struct {
	pipe *os.File
	to   io.Writer
	done chan struct{}
	err  error // read it when done is closed
}

func (r *pipeReader) stopWaiting() {
	if err := r.pipe.SetReadDeadline(time.Now()); err != nil {
		_ = r.pipe.Close() // no pipe of ours lacks deadlines; if one did, nothing else would end the read
	}
}

func (r *pipeReader) run() {
	defer close(r.done)
	// Closed on a failed write as well, so that the command's next one fails.
	defer func() { _ = r.pipe.Close() }()
	_, r.err = io.Copy(r.to, r.pipe)
	switch {
	case errors.Is(r.err, os.ErrDeadlineExceeded):
		r.err = r.takeWhatIsThere()
	case errors.Is(r.err, os.ErrClosed):
		r.err = exec.ErrWaitDelay
	}
}

// maxPipeBytes is more than a pipe holds: Linux grants an ordinary process 1 MiB.
// It bounds the reading when a leftover child writes without end.
const maxPipeBytes = 1<<20 + 1

// takeWhatIsThere returns nil when the pipe has ended, and exec.ErrWaitDelay when
// somebody still holds it.
func (r *pipeReader) takeWhatIsThere() error {
	if err := r.pipe.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	raw, err := r.pipe.SyscallConn()
	if err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	for taken := 0; taken < maxPipeBytes; {
		var n int
		var readErr error
		// true: never wait for the pipe to become readable.
		if err := raw.Read(func(fd uintptr) bool {
			for {
				if n, readErr = syscall.Read(int(fd), buf); readErr != syscall.EINTR {
					return true
				}
			}
		}); err != nil {
			return err
		}
		if errors.Is(readErr, syscall.EAGAIN) {
			return exec.ErrWaitDelay
		}
		if readErr != nil {
			return readErr
		}
		if n == 0 {
			return nil
		}
		taken += n
		if _, err := r.to.Write(buf[:n]); err != nil {
			return err
		}
	}
	return exec.ErrWaitDelay
}
