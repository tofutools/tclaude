//go:build linux && (amd64 || arm64)

package confine

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// What the filter answers.
const (
	letThrough = unix.SECCOMP_RET_ALLOW
	doNothing  = unix.SECCOMP_RET_ERRNO // with 0, no error
	refuse     = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)
)

// attributeFilter makes the calls that set a file's mode, owner, times or
// attributes by its path do nothing, and say that all went well: Landlock knows
// no rule for them. Git widens modes with them, and stops when one fails. For
// most files a umask does the same; for those that git first makes for their
// owner alone see ShareLike. An open file's mode can be set.
//
// Git also renews an object's time so, when it writes one that is there. Before
// something that writes objects is confined, that needs a look.
//
// Calls in another numbering are refused, as the filter doesn't know them: a
// 32-bit program's, and those of amd64's x32.
func attributeFilter() []unix.SockFilter {
	count := len(attributeCalls)
	filter := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 4}, // the architecture
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: architecture, Jf: uint8(count + 4)},
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0}, // the call's number
		{Code: unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K, K: 0x40000000, Jt: uint8(count + 2)},
	}
	for i, call := range attributeCalls {
		filter = append(filter, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: call, Jt: uint8(count - i)})
	}
	for _, answer := range []uint32{letThrough, doNothing, refuse} {
		filter = append(filter, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: answer})
	}
	return filter
}

// AttributesAvailable says whether this system can leave files' modes, owners
// and times alone.
func AttributesAvailable() error {
	action := uint32(unix.SECCOMP_RET_ERRNO)
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_GET_ACTION_AVAIL, 0, uintptr(unsafe.Pointer(&action)))
	if errno != 0 {
		return fmt.Errorf("%w: the kernel has no seccomp filters", ErrUnavailable)
	}
	return nil
}

func leaveAttributes() error {
	if AttributesAvailable() != nil {
		return nil // the folders still hold
	}
	filter := attributeFilter()
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&program)))
	if errno != 0 {
		return fmt.Errorf("leave modes and times alone: %w", errno)
	}
	return nil
}
