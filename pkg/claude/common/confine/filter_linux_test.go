//go:build linux && (amd64 || arm64)

package confine

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// answer runs the filter as the kernel does.
func answer(t *testing.T, filter []unix.SockFilter, arch, call uint32) uint32 {
	t.Helper()
	var loaded uint32
	for at := 0; at < len(filter); at++ {
		step := filter[at]
		holds := false
		switch step.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			loaded = map[uint32]uint32{0: call, 4: arch}[step.K]
			continue
		case unix.BPF_RET | unix.BPF_K:
			return step.K
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			holds = loaded == step.K
		case unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K:
			holds = loaded >= step.K
		default:
			require.Failf(t, "unknown step", "%#x", step.Code)
		}
		if holds {
			at += int(step.Jt)
		} else {
			at += int(step.Jf)
		}
	}
	require.Fail(t, "the filter has no end")
	return 0
}

func TestAttributeFilter(t *testing.T) {
	filter := attributeFilter()
	for _, call := range attributeCalls {
		assert.EqualValues(t, doNothing, answer(t, filter, architecture, call), call)
		assert.EqualValues(t, refuse, answer(t, filter, architecture, call|0x40000000), call)
	}
	for _, call := range []uint32{unix.SYS_READ, unix.SYS_OPENAT, unix.SYS_FCHMOD, unix.SYS_EXECVE, unix.SYS_RENAMEAT2} {
		assert.EqualValues(t, letThrough, answer(t, filter, architecture, call), call)
	}
	const i386 = 0x40000003
	assert.EqualValues(t, refuse, answer(t, filter, i386, 15), "chmod of a 32-bit program")
	assert.EqualValues(t, refuse, answer(t, filter, i386, 3))
}
