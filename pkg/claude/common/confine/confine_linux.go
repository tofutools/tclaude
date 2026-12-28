package confine

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Landlock's rules hang on open folders, and the kernel looks at where a write
// arrives, not at the path to it.
//
// Version 2 (Linux 5.19) is needed: before it nothing can be renamed from one
// folder to another, which Git LFS does. Version 3 (6.2) adds emptying files.
// Below it that isn't covered by itself: truncate(2) by path, and opening with
// O_RDONLY|O_TRUNC, empty a file elsewhere. Git and Git LFS don't do either;
// they open a file for writing, which is refused.
//
// No version covers a file's mode, owner and times; see attributeFilter.
const (
	minVersion = 2

	writes = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_MAKE_SYM |
		unix.LANDLOCK_ACCESS_FS_REFER

	firstFolder = 3 // after stdin, stdout and stderr
)

// pretendVersion is for tests, an older kernel than this one.
var pretendVersion = 0

var landlockVersion = sync.OnceValue(func() int {
	version, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	if pretendVersion > 0 {
		return min(int(version), pretendVersion)
	}
	return int(version)
})

// Available says whether Command can work here.
func Available() error {
	if version := landlockVersion(); version < minVersion {
		return fmt.Errorf("%w: it needs Linux 5.19 or newer with Landlock switched on", ErrUnavailable)
	}
	return nil
}

func pathOf(folder *os.File) (string, error) {
	path, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(folder.Fd())))
	if err != nil {
		return "", err
	}
	// For one that is deleted the kernel adds a word to the path.
	if info, err := folder.Stat(); err != nil || info.Sys().(*syscall.Stat_t).Nlink == 0 {
		return "", errors.Join(fmt.Errorf("%s is gone", folder.Name()), err)
	}
	return path, nil
}

func makeFolderIn(folder *os.File, name string, mode os.FileMode) error {
	return unix.Mkdirat(int(folder.Fd()), name, uint32(mode.Perm()))
}

func openFolder(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func command(cmd *exec.Cmd, folders []*Folder) error {
	if err := Available(); err != nil {
		return err
	}
	argv := []string{"tclaude", HelperMode, strconv.Itoa(len(folders)), cmd.Path}
	// This very program, also when an update has replaced its file.
	cmd.Path, cmd.Args = "/proc/self/exe", append(argv, cmd.Args...)
	for _, folder := range folders {
		cmd.ExtraFiles = append(cmd.ExtraFiles, folder.file)
	}
	return nil
}

// runHelper is the other half of Command: args are the count of folders, the
// program's path, and its arguments from its name on. It returns only when it
// couldn't become the program.
func runHelper(args []string) error {
	if len(args) < 3 {
		return errors.New("confine: arguments are missing")
	}
	count, err := strconv.Atoi(args[0])
	if err != nil || count < 0 {
		return errors.New("confine: no count of folders")
	}
	// The bounds are a thread's, and go over to the program that it becomes.
	runtime.LockOSThread()
	if err := restrict(count); err != nil {
		return fmt.Errorf("confine: %w", err)
	}
	// Nothing that is open here stays open there but the standard three.
	if err := unix.CloseRange(firstFolder, math.MaxUint32, unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("confine: close files: %w", err)
	}
	return fmt.Errorf("confine: start %s: %w", args[1], syscall.Exec(args[1], args[2:], os.Environ()))
}

func restrict(count int) error {
	rights, err := writeRights()
	if err != nil {
		return err
	}
	rules, err := newRules(rights)
	if err != nil {
		return err
	}
	for i := range count {
		if err := rules.allow(firstFolder+i, rights); err != nil {
			return err
		}
	}
	null, err := unix.Open(os.DevNull, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	if err := rules.allow(null, unix.LANDLOCK_ACCESS_FS_WRITE_FILE); err != nil {
		return err
	}
	if err := rules.take(); err != nil {
		return err
	}
	return leaveAttributes()
}

// writeRights are all the rights to write that this kernel knows.
func writeRights() (uint64, error) {
	version := landlockVersion()
	if version < minVersion {
		return 0, ErrUnavailable
	}
	rights := uint64(writes)
	if version >= 3 {
		rights |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	return rights, nil
}

// rules are a Landlock ruleset: what it's about is refused, except where allowed.
type rules int

func newRules(rights uint64) (rules, error) {
	attr := unix.LandlockRulesetAttr{Handled_access_fs: rights}
	// Only the first field: an older kernel doesn't know the others.
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr.Handled_access_fs), 0)
	if errno != 0 {
		return 0, fmt.Errorf("make the rules: %w", errno)
	}
	return rules(fd), nil
}

func (r rules) allow(at int, access uint64) error {
	rule := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(at)}
	_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(r), unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("add a rule: %w", errno)
	}
	return nil
}

// take makes them hold for this thread and what it becomes.
func (r rules) take() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("give up new rights: %w", err)
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(r), 0, 0); errno != 0 {
		return fmt.Errorf("take the rules on: %w", errno)
	}
	return nil
}
