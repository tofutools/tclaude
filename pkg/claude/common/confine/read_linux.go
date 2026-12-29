package confine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const reads = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR

func reader(file string, bounds Reading) ([]string, error) {
	content, err := json.Marshal(bounds)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(file, content, 0o600); err != nil {
		return nil, err
	}
	// This very program, also when an update has replaced its file.
	return []string{"/proc/" + strconv.Itoa(os.Getpid()) + "/exe", ReadMode, file}, nil
}

// runReader does what Reader's command line says. It only comes back with an error.
func runReader(args []string) error {
	if len(args) < 2 {
		return errors.New("confine: arguments are missing")
	}
	content, err := os.ReadFile(args[0])
	if err != nil {
		return fmt.Errorf("confine: %w", err)
	}
	var bounds Reading
	if err := json.Unmarshal(content, &bounds); err != nil {
		return fmt.Errorf("confine: %w", err)
	}
	runtime.LockOSThread()
	if err := restrictReading(bounds); err != nil {
		return fmt.Errorf("confine: %w", err)
	}
	return fmt.Errorf("confine: start %s: %w", args[1], syscall.Exec(args[1], args[1:], os.Environ()))
}

func restrictReading(bounds Reading) error {
	write, err := writeRights()
	if err != nil {
		return err
	}
	rules, err := newRules(reads | write)
	if err != nil {
		return err
	}
	for _, place := range bounds.Read {
		if err := rules.allowPlace(place, reads); err != nil {
			return err
		}
	}
	for _, place := range bounds.Write {
		if err := rules.allowPlace(place, reads|write); err != nil {
			return err
		}
	}
	if err := rules.allowPlace(Place{Path: os.DevNull}, unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_WRITE_FILE); err != nil {
		return err
	}
	if err := rules.take(); err != nil || !bounds.Modes {
		return err
	}
	return leaveAttributes()
}

func (r rules) allowPlace(place Place, access uint64) error {
	flags := unix.O_PATH | unix.O_CLOEXEC
	if place.certain() {
		flags |= unix.O_NOFOLLOW
	}
	fd, err := unix.Open(place.Path, flags, 0)
	if errors.Is(err, fs.ErrNotExist) && !place.certain() {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", place.Path, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return fmt.Errorf("look at %s: %w", place.Path, err)
	}
	if place.certain() && (uint64(stat.Dev) != place.Dev || stat.Ino != place.Ino) { //nolint:unconvert // as in identity
		return fmt.Errorf("%s was replaced meanwhile", place.Path)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		access &= unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE
	}
	return r.allow(fd, access)
}
