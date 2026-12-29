package repogit

import (
	"context"
	"crypto/sha1" //nolint:gosec // git's name for a file's content, not a safeguard
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// How the index marks a file.
const (
	assumeUnchanged = 0x8000
	intentToAdd     = 1 << 29 // git add -N
	skipWorktree    = 1 << 30
)

const maxSubmoduleDepth = 8

// maxCompared is how many bytes one question reads at most, all files together.
const maxCompared = 4 << 30

var (
	errChanging  = errors.New("a file changed while it was looked at")
	errElsewhere = errors.New("the working tree is somewhere else")
)

// HasChanges says whether the working tree that dir is in has anything
// uncommitted: changed, staged or untracked files, also in its submodules. It
// starts no program but git, whatever the repository and its submodules are
// set up to run. An error means that it can't tell, and is never a "no".
//
// git status isn't asked, nor diff-files: both hand files to the
// repository's content filters. The index says what each file was like when
// git last wrote or read it. A file that is still like that has not changed,
// and of any other the content is compared here, also one that Git LFS keeps
// or whose line ends git converts. What another filter stores can't be compared:
// when such a file was touched or copied, or is as new as the index, it counts
// as changed.
func HasChanges(ctx context.Context, dir string) (bool, error) {
	left := int64(maxCompared)
	return hasChanges(ctx, dir, 0, &left)
}

// Changes are the files that HasChanges goes by, sorted, by their paths in the
// working tree.
func Changes(ctx context.Context, dir string) ([]string, error) {
	left := int64(maxCompared)
	all := changed{all: true, paths: map[string]bool{}}
	err := all.look(ctx, dir, "", 0, &left)
	return slices.Sorted(maps.Keys(all.paths)), err
}

func hasChanges(ctx context.Context, dir string, depth int, left *int64) (bool, error) {
	one := changed{paths: map[string]bool{}}
	err := one.look(ctx, dir, "", depth, left)
	return err == nil && len(one.paths) > 0, err
}

// changed collects them: all, or only until there is one.
type changed struct {
	all   bool
	paths map[string]bool
}

// add says whether that's enough.
func (c *changed) add(paths ...string) bool {
	for _, path := range paths {
		c.paths[path] = true
	}
	return !c.all && len(c.paths) > 0
}

func (c *changed) look(ctx context.Context, dir, prefix string, depth int, left *int64) error {
	if depth > maxSubmoduleDepth {
		return errors.New("submodules are nested too deeply")
	}
	top, err := local(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	top = strings.TrimSuffix(top, "\n")
	// core.worktree can name any other folder.
	if inside, err := isInside(dir, top); err != nil || !inside {
		return errors.Join(errElsewhere, err)
	}
	here, err := local(ctx, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	if there, err := local(ctx, top, "rev-parse", "--absolute-git-dir"); err != nil || there != here {
		return errors.Join(errElsewhere, err)
	}
	args := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if !c.all {
		args = append(args, "--directory", "--no-empty-directory")
	}
	untracked, err := local(ctx, top, args...)
	if err != nil {
		return err
	}
	if c.add(names(prefix, untracked)...) {
		return nil
	}
	// Before the index is read: were it written again meanwhile, its files
	// would seem older than it is.
	written, err := indexWritten(ctx, top)
	if err != nil {
		return err
	}
	list, err := local(ctx, top, "ls-files", "--stage", "--debug", "-z")
	if err != nil {
		return err
	}
	files, err := parseIndex(list)
	if err != nil {
		return err
	}
	// Without a commit yet, all that is in the index is staged.
	if _, err := local(ctx, top, "rev-parse", "--quiet", "--verify", "HEAD^{commit}"); err != nil {
		if ctx.Err() != nil {
			return err
		}
		if _, err := local(ctx, top, "symbolic-ref", "--quiet", "HEAD"); err != nil {
			return err
		}
		for _, file := range files {
			if c.add(prefix + file.path) {
				break
			}
		}
		return nil
	}
	staged, err := local(ctx, top, "diff-index", "--cached", "--no-ext-diff", "--no-textconv",
		"--no-renames", "--ignore-submodules=dirty", "--name-only", "-z", "HEAD", "--")
	if err != nil || c.add(names(prefix, staged)...) {
		return err
	}
	return c.files(ctx, top, prefix, files, written, depth, left)
}

// names are those in an answer of git's with -z.
func names(prefix, answer string) []string {
	var list []string
	for name := range strings.SplitSeq(answer, "\x00") {
		if name != "" {
			list = append(list, prefix+name)
		}
	}
	return list
}

func isInside(dir, top string) (bool, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, err
	}
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return false, err
	}
	rel, err := filepath.Rel(top, dir)
	return err == nil && filepath.IsLocal(rel), err
}

// indexWritten is when the index was written; without one there are no files.
func indexWritten(ctx context.Context, top string) (time.Time, error) {
	path, err := gitPath(ctx, top, "index")
	if err != nil {
		return time.Time{}, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

// gitPath is where the repository has a file of its own.
func gitPath(ctx context.Context, top, name string) (string, error) {
	path, err := local(ctx, top, "rev-parse", "--git-path", name)
	path = strings.TrimSuffix(path, "\n")
	if err == nil && !filepath.IsAbs(path) {
		path = filepath.Join(top, path)
	}
	return path, err
}

func (c *changed) files(ctx context.Context, top, prefix string, files []indexFile, written time.Time, depth int, left *int64) error {
	mode, err := local(ctx, top, "config", "--type=bool", "--default=true", "--get", "core.filemode")
	if err != nil {
		return err
	}
	// A Root follows no link out of the working tree.
	root, err := os.OpenRoot(top)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	folders := map[string]bool{".": true}
	var others []indexFile // with other content than the one stored
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if file.flags&(assumeUnchanged|skipWorktree) != 0 {
			continue
		}
		changed := file.stage != 0 || file.flags&intentToAdd != 0
		if !changed && !isFolder(root, filepath.Dir(file.path), folders) {
			changed = true // gone, or behind a link
		}
		if !changed && file.mode == "160000" {
			var within []string
			changed, within, err = c.submodule(ctx, root, top, file, depth, left)
			for i := range within {
				within[i] = prefix + file.path + "/" + within[i]
			}
			if err == nil && c.add(within...) {
				return nil
			}
		} else if !changed {
			var other bool
			changed, other, err = fileChanged(ctx, root, file, written, strings.TrimSpace(mode) == "true", left)
			if other {
				others = append(others, file)
			}
		}
		if err != nil || changed && c.add(prefix+file.path) {
			return err
		}
	}
	if is, err := convertedChanged(ctx, root, top, others, left); err != nil || !is {
		return err
	} else if !c.all || len(others) == 1 {
		c.add(prefix + others[0].path)
		return nil
	}
	for _, file := range others {
		if is, err := convertedChanged(ctx, root, top, []indexFile{file}, left); err != nil {
			return err
		} else if is {
			c.add(prefix + file.path)
		}
	}
	return nil
}

// isFolder: path and all above it are folders and no links. known has those
// that were asked before.
func isFolder(root *os.Root, path string, known map[string]bool) bool {
	is, ok := known[path]
	if !ok {
		if is = isFolder(root, filepath.Dir(path), known); is {
			info, err := root.Lstat(path)
			is = err == nil && info.IsDir()
		}
		known[path] = is
	}
	return is
}

// submodule: another commit is checked out than the one recorded, or there are
// changes in the submodule itself, which are within. One that isn't checked out
// has none.
func (c *changed) submodule(ctx context.Context, root *os.Root, top string, file indexFile, depth int, left *int64) (other bool, within []string, err error) {
	info, err := root.Lstat(file.path)
	if err != nil {
		return true, nil, nil //nolint:nilerr // gone
	}
	if !info.IsDir() {
		return true, nil, nil
	}
	// Without a .git of its own, git would answer for the repository around it.
	if _, err := root.Lstat(filepath.Join(file.path, ".git")); errors.Is(err, os.ErrNotExist) {
		return false, nil, nil
	} else if err != nil {
		return false, nil, err
	}
	dir := filepath.Join(top, file.path)
	head, err := local(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return false, nil, err
	}
	if strings.TrimSpace(head) != file.id {
		return true, nil, nil
	}
	in := changed{all: c.all, paths: map[string]bool{}}
	err = in.look(ctx, dir, "", depth+1, left)
	return false, slices.Collect(maps.Keys(in.paths)), err
}

// fileChanged: other says that only the content differs from what is stored,
// which a conversion may account for.
func fileChanged(ctx context.Context, root *os.Root, file indexFile, written time.Time, modes bool, left *int64) (changed, other bool, err error) {
	info, err := root.Lstat(file.path)
	if err != nil {
		return true, false, nil //nolint:nilerr // gone
	}
	link := info.Mode()&os.ModeSymlink != 0
	switch {
	case link != (file.mode == "120000"), !link && !info.Mode().IsRegular():
		return true, false, nil
	case !link && modes && (info.Mode()&0o100 != 0) != (file.mode == "100755"):
		return true, false, nil
	}
	// A file as young as the index can have changed again since, within the
	// same tick of the clock. The index keeps 32 bits of a size.
	// Size 0 is also git's mark for times that it doesn't trust itself.
	if file.size != 0 && uint32(info.Size()) == file.size && info.ModTime().Equal(file.modified) && file.modified.Before(written) {
		if at, ok := statusTime(info); !ok || at.Equal(file.touched) {
			return false, false, nil
		}
	}
	if link {
		target, err := root.Readlink(file.path)
		return err == nil && contentID(file.id, int64(len(target)), strings.NewReader(target)) != file.id, false, err
	}
	err = readFile(ctx, root, file.path, left, func(content io.Reader, size int64) error {
		other = contentID(file.id, size, content) != file.id
		return nil
	})
	return false, other, err
}

// readFile gives use the content of a regular file, and never anything else.
func readFile(ctx context.Context, root *os.Root, path string, left *int64, use func(content io.Reader, size int64) error) error {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.Join(errChanging, err)
	}
	if *left -= info.Size(); *left < 0 {
		return errors.New("too much to compare")
	}
	if beforeOpen != nil {
		beforeOpen(path)
	}
	// Something else can stand there since: a pipe isn't waited for, and what
	// is open has to be the file that was looked at.
	content, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { _ = content.Close() }()
	if opened, err := content.Stat(); err != nil || !os.SameFile(info, opened) {
		return errors.Join(errChanging, err)
	}
	if err := use(untilDone{ctx, io.LimitReader(content, info.Size()+1)}, info.Size()); err != nil {
		return err
	}
	return ctx.Err()
}

// beforeOpen is for a test, between the look at a file and its opening.
var beforeOpen func(path string)

// contentID is git's name for a file with this content, as long as like is;
// "" when it could not be read whole.
func contentID(like string, size int64, content io.Reader) string {
	sum := sha1.New() //nolint:gosec // see the import
	if len(like) == sha256.Size*2 {
		sum = sha256.New()
	}
	_, _ = fmt.Fprintf(sum, "blob %d\x00", size)
	if n, err := io.Copy(sum, content); err != nil || n != size {
		return ""
	}
	return hex.EncodeToString(sum.Sum(nil))
}

type untilDone struct {
	ctx context.Context
	io.Reader
}

func (r untilDone) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

type indexFile struct {
	mode, id, path    string
	stage             int
	touched, modified time.Time
	size              uint32 // its last 32 bits
	flags             uint64
}

// parseIndex reads ls-files --stage --debug -z: "<mode> <id> <stage>\t<path>"
// up to a NUL, and then five lines with what the index knows of the file.
func parseIndex(list string) ([]indexFile, error) {
	var files []indexFile
	for list != "" {
		head, rest, _ := strings.Cut(list, "\x00")
		about, path, ok := strings.Cut(head, "\t")
		fields := strings.Fields(about)
		lines := strings.SplitN(rest, "\n", 6)
		if !ok || len(fields) != 3 || len(lines) != 6 {
			return nil, errors.New("git ls-files answered in a form that is not known")
		}
		file := indexFile{mode: fields[0], id: fields[1], path: path}
		for i, name := range []string{"dev:", "uid:"} { // not needed, but the form has to be the known one
			if !strings.HasPrefix(strings.TrimSpace(lines[2+i]), name) {
				return nil, errors.New("git ls-files answered in a form that is not known")
			}
		}
		var err [5]error
		file.stage, err[0] = strconv.Atoi(fields[2])
		file.touched, err[1] = indexTime(lines[0], "ctime:")
		file.modified, err[2] = indexTime(lines[1], "mtime:")
		last := strings.Fields(lines[4]) // size: <n> flags: <hex>
		if len(last) != 4 || last[0] != "size:" || last[2] != "flags:" {
			return nil, errors.New("git ls-files answered in a form that is not known")
		}
		var size uint64
		size, err[3] = strconv.ParseUint(last[1], 10, 32)
		file.size = uint32(size)
		file.flags, err[4] = strconv.ParseUint(last[3], 16, 64)
		if err := errors.Join(err[:]...); err != nil {
			return nil, fmt.Errorf("git ls-files: %w", err)
		}
		files = append(files, file)
		list = lines[5]
	}
	return files, nil
}

func indexTime(line, name string) (time.Time, error) {
	value, ok := strings.CutPrefix(strings.TrimSpace(line), name)
	sec, nsec, colon := strings.Cut(strings.TrimSpace(value), ":")
	if !ok || !colon {
		return time.Time{}, fmt.Errorf("no %s in %q", name, line)
	}
	s, err := strconv.ParseInt(sec, 10, 64)
	n, err2 := strconv.ParseInt(nsec, 10, 64)
	return time.Unix(s, n), errors.Join(err, err2)
}
