package repogit

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Root is the root of the work tree that the folder dir is in, a path without
// links: the nearest folder up with a .git. It isn't checked yet; see Find.
func Root(dir string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("%s isn't an absolute path", dir)
	}
	for {
		// Git passes by a folder .git that is none of its own.
		path := filepath.Join(root, ".git")
		if info, err := os.Lstat(path); err == nil && (!info.IsDir() || isGitFolder(path)) {
			return root, nil
		}
		if filepath.Dir(root) == root {
			return "", fmt.Errorf("%s isn't in the work tree of a git repository", dir)
		}
		root = filepath.Dir(root)
	}
}

// StartRoot is Root as git itself looks for it from the folder dir: it ends at a
// folder that is a git directory, as in a bare repository, and before another file
// system. Without either it's "".
func StartRoot(dir string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("%s isn't an absolute path", dir)
	}
	var start, above unix.Stat_t
	if err := unix.Stat(root, &start); err != nil {
		return "", err
	}
	for {
		path := filepath.Join(root, ".git")
		if info, err := os.Lstat(path); err == nil && (!info.IsDir() || isGitFolder(path)) || isGitFolder(root) {
			return root, nil
		}
		parent := filepath.Dir(root)
		if parent == root || unix.Stat(parent, &above) != nil || above.Dev != start.Dev {
			return "", nil
		}
		root = parent
	}
}

// Trusted says why git wouldn't use the repository of the folder root, with paths of
// its own: one belongs to somebody else, and the user's safe.directory doesn't name
// it. Git is only asked if one does.
func Trusted(ctx context.Context, root string, paths ...string) error {
	for _, path := range append(paths, root) {
		var info unix.Stat_t
		if err := unix.Stat(path, &info); err != nil {
			return err
		}
		if int(info.Uid) != os.Geteuid() {
			_, err := local(ctx, root, "rev-parse", "--git-dir")
			return err
		}
	}
	return nil
}

// Origin is the address of the remote origin, as it stands in the configuration of
// the repository whose common directory is common. What that file includes isn't
// read.
func Origin(ctx context.Context, common string) (string, error) {
	config, err := readPlain(filepath.Join(common, "config"), 1<<20, unix.O_NOFOLLOW)
	if err != nil {
		return "", err
	}
	address, err := localWith(ctx, common, string(config), "config", "--file", "-", "--no-includes", "--get", "remote.origin.url")
	return strings.TrimSuffix(address, "\n"), err
}

// readPlain is os.ReadFile for a plain file with at most limit bytes, and for
// nothing on which a read waits or never ends.
func readPlain(path string, limit int64, flags int) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|flags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a file", path)
	}
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(content)) > limit {
		err = fmt.Errorf("%s is too large", path)
	}
	return content, err
}
