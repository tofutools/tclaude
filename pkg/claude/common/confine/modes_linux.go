package confine

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// ShareLike gives the files in the folder's subfolder that end in suffix and
// are only their owner's the mode of the file like beside them. Git makes such
// files for itself first and widens them by path, which a confined git doesn't;
// see attributeFilter. Here it's done on the open file, and only for one that
// has no other name.
func (f *Folder) ShareLike(subfolder, like, suffix string) error {
	fd, err := unix.Openat(int(f.file.Fd()), subfolder, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), subfolder)
	defer func() { _ = dir.Close() }()
	mode, model, err := openOwn(dir, like)
	if err != nil {
		return err
	}
	_ = model.Close()
	names, err := dir.Readdirnames(-1)
	for _, name := range names {
		if !strings.HasSuffix(name, suffix) {
			continue
		}
		private, file, openErr := openOwn(dir, name)
		if errors.Is(openErr, os.ErrNotExist) || errors.Is(openErr, unix.EACCES) {
			continue // gone meanwhile, or somebody else's
		}
		if openErr != nil {
			err = errors.Join(err, openErr)
			continue
		}
		if private == 0o600 {
			err = errors.Join(err, unix.Fchmod(int(file.Fd()), mode&0o664))
		}
		_ = file.Close()
	}
	return err
}

func openOwn(dir *os.File, name string) (mode uint32, file *os.File, err error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, nil, err
	}
	file = os.NewFile(uintptr(fd), name)
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err == nil && (stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1) {
		err = errors.New(name + " isn't a file with one name")
	}
	if err != nil {
		_ = file.Close()
		return 0, nil, err
	}
	return stat.Mode & 0o7777, file, nil
}
