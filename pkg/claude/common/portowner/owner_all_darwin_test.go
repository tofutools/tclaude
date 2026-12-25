package portowner_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/portowner"
)

// A process that starts another shares its listeners with the child until the
// child execs. lsof then names a child that is gone when ps is asked, and the
// listener is still the root's.
func TestProcessOwnsAllLoopbackListeners_WhileChildrenComeAndGo(t *testing.T) {
	port := listenLoopback(t)
	stop := make(chan struct{})
	done := make(chan struct{})
	const starters = 4
	for range starters {
		go func() {
			defer func() { done <- struct{}{} }()
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command("/usr/bin/true").Run()
				}
			}
		}()
	}
	defer func() {
		close(stop)
		for range starters {
			<-done
		}
	}()
	for i := range 100 {
		require.True(t, portowner.ProcessOwnsAllLoopbackListeners(os.Getpid(), port), "check %d", i)
	}
}
