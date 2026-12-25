package portowner_test

import (
	"net"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/portowner"
)

// A process that starts another shares its listeners with the child, at least
// until the child execs. lsof can then name a child that is gone when ps is
// asked, and the listener is still the root's. The children here keep the
// listener for the few milliseconds they live: most checks then meet one that
// is gone a moment later.
func TestProcessOwnsAllLoopbackListeners_WhileChildrenComeAndGo(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	port := listener.Addr().(*net.TCPAddr).Port
	shared, err := listener.(*net.TCPListener).File()
	require.NoError(t, err)
	defer func() { _ = shared.Close() }()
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
					child := exec.Command("/bin/sleep", "0.005")
					child.ExtraFiles = []*os.File{shared}
					_ = child.Run()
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
	for i := range 50 {
		require.True(t, portowner.ProcessOwnsAllLoopbackListeners(os.Getpid(), port), "check %d", i)
	}
}
