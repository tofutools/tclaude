//go:build linux && !amd64 && !arm64

package confine

import (
	"fmt"
	"runtime"
)

// AttributesAvailable: the calls are listed only for the architectures that
// tclaude is released for.
func AttributesAvailable() error {
	return fmt.Errorf("%w: tclaude doesn't know the system calls of %s", ErrUnavailable, runtime.GOARCH)
}

func leaveAttributes() error { return nil }
