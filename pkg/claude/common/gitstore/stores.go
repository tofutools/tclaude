// Package gitstore is about the folders in which a git repository has its
// objects: its own, and those of others that it borrows from
// (objects/info/alternates). It finds them all, lets somebody show that they can
// read one (Seed, Answer), and gives git exactly the ones that were found (View).
package gitstore

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
)

const (
	// maxStores is more than git follows in a chain, which is five deep.
	maxStores = 16
	// maxList is the most that is read of a list of further folders.
	maxList = 64 << 10
)

// Store is a folder of objects.
type Store struct {
	Path  string // without links
	Named string // as it's written in the list that names it
	info  fs.FileInfo
}

// same: the folder is still the one that was found.
func (s Store) same() bool {
	info, err := os.Lstat(s.Path)
	return err == nil && os.SameFile(info, s.info)
}

// Place is the folder for a program that is confined to it.
func (s Store) Place() (confine.Place, error) { return confine.PlaceOf(s.Path, s.info) }

// Paths are those of the stores, without links.
func Paths(stores []Store) []string {
	paths := make([]string, len(stores))
	for i, s := range stores {
		paths[i] = s.Path
	}
	return paths
}

// Find is the folder objects, which comes first, and all that it borrows from,
// directly or through another. One that isn't there is left out, as git does, and
// so is one that has nothing in it.
//
// With allowed, which are Paths, only these are looked into for further ones, and
// objects itself, which has to be a path without links then. The others that they
// name come in others.
func Find(ctx context.Context, objects string, allowed []string) (stores, others []Store, err error) {
	first, err := storeAt(objects)
	if err != nil {
		return nil, nil, err
	}
	if allowed != nil && first.Path != objects {
		return nil, nil, &LinkError{objects}
	}
	stores = []Store{first}
	for at := 0; at < len(stores); at++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		paths, err := list(stores[at].Path)
		if err != nil {
			return nil, nil, err
		}
	next:
		for _, path := range paths {
			s, err := storeAt(path)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			for _, known := range slices.Concat(stores, others) {
				if os.SameFile(known.info, s.info) {
					continue next
				}
			}
			if s.empty() {
				continue
			}
			if len(stores)+len(others) == maxStores {
				return nil, nil, fmt.Errorf("%s borrows from more than %d repositories", objects, maxStores-1)
			}
			if allowed != nil && !slices.Contains(allowed, s.Path) {
				others = append(others, s)
			} else {
				stores = append(stores, s)
			}
		}
	}
	return stores, others, nil
}

func storeAt(path string) (Store, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Store{}, err
	}
	info, err := os.Lstat(real)
	if err != nil {
		return Store{}, err
	}
	if !info.IsDir() {
		return Store{}, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOTDIR}
	}
	if !filepath.IsAbs(real) || strings.ContainsAny(real, "\r\n\"") {
		return Store{}, fmt.Errorf("git can't borrow from %q", path)
	}
	return Store{Path: real, Named: filepath.Clean(path), info: info}, nil
}

// list are the folders that the one at store names in its info/alternates.
func list(store string) ([]string, error) {
	root, err := os.OpenRoot(store)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	name := filepath.Join("info", "alternates")
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a file", filepath.Join(store, name))
	}
	content, err := io.ReadAll(io.LimitReader(file, maxList+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxList {
		return nil, fmt.Errorf("%s is too long", filepath.Join(store, name))
	}
	var paths []string
	lines := bufio.NewScanner(bytes.NewReader(content))
	lines.Buffer(nil, maxList+1)
	for lines.Scan() {
		line := lines.Text()
		switch {
		case line == "" || line[0] == '#':
			continue
		case line[0] == '"':
			// Git's own way of writing a path with a line end or a quote in it.
			return nil, fmt.Errorf("a path in %s is in quotes, which isn't supported here", filepath.Join(store, name))
		case !filepath.IsAbs(line):
			line = filepath.Join(store, line)
		}
		paths = append(paths, line)
	}
	return paths, lines.Err()
}

// NoMultiPackIndex is the setting for a git that uses a View. An index over
// several packs names their files, and could name one that lies elsewhere. Every
// pack has an index of its own as well.
const NoMultiPackIndex = "core.multiPackIndex=false"

// NotAllowedError: a repository borrows from one that wasn't allowed.
type NotAllowedError struct{ Named string }

func (e *NotAllowedError) Error() string {
	return "the repository borrows objects from " + e.Named + ", and it wasn't shown that whoever asks can read that"
}

// View makes a folder of objects at dir, which isn't there yet, through which git
// reads what is in the folder objects and in those that it borrows from, and in
// no other. They have to be among the allowed; see Find.
//
// It has links to where they keep their objects, and a list of its own, so git
// reads none of theirs. A pack that git writes there comes into the folder
// objects; a single object may not, so git has to be told to write packs. It has
// to be told NoMultiPackIndex, too. The stores that it leads to come back.
func View(ctx context.Context, dir, objects string, allowed []string) ([]Store, error) {
	stores, not, err := Find(ctx, objects, allowed)
	if err != nil {
		return nil, err
	}
	if len(not) > 0 {
		return nil, &NotAllowedError{not[0].Named}
	}
	// As git does when it has the first pack.
	if err := os.Mkdir(filepath.Join(stores[0].Path, "pack"), 0o777); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	var others []string
	for i, s := range stores {
		if !s.same() {
			return nil, fmt.Errorf("%s was replaced meanwhile", s.Path)
		}
		if err := s.plain(); err != nil {
			return nil, err
		}
		at := dir
		if i > 0 {
			at = fmt.Sprintf("%s-%d", dir, i)
			others = append(others, at+"\n")
		}
		if err := os.MkdirAll(filepath.Join(at, "info"), 0o700); err != nil {
			return nil, err
		}
		names := append(folders(), filepath.Join("info", "commit-graph"), filepath.Join("info", "commit-graphs"))
		for _, name := range names {
			if err := os.Symlink(filepath.Join(s.Path, name), filepath.Join(at, name)); err != nil {
				return nil, err
			}
		}
	}
	return stores, os.WriteFile(filepath.Join(dir, "info", "alternates"), []byte(strings.Join(others, "")), 0o600)
}

// folders are those that git has objects in: one for its packs, and one for each
// first byte of an id.
func folders() []string {
	names := []string{"pack"}
	for i := range 256 {
		names = append(names, fmt.Sprintf("%02x", i))
	}
	return names
}

// empty: there is no object and no list of further folders.
func (s Store) empty() bool {
	if _, err := os.Lstat(filepath.Join(s.Path, "info", "alternates")); err == nil {
		return false
	}
	for _, name := range folders() {
		if entries, err := s.entries(name); err != nil || len(entries) > 0 {
			return false
		}
	}
	return true
}

// plain: no object or pack in the store is a link, which could lead to somebody
// else's.
func (s Store) plain() error {
	for _, name := range []string{"info", filepath.Join("info", "commit-graph")} {
		if info, err := os.Lstat(filepath.Join(s.Path, name)); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return &LinkError{filepath.Join(s.Path, name)}
		}
	}
	for _, name := range append(folders(), filepath.Join("info", "commit-graphs")) {
		entries, err := s.entries(name)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Type()&fs.ModeSymlink != 0 {
				return &LinkError{filepath.Join(s.Path, name, entry.Name())}
			}
		}
	}
	return nil
}

// LinkError: there is a link among the objects.
type LinkError struct{ Path string }

func (e *LinkError) Error() string {
	return e.Path + " is a link, and objects behind links aren't used here"
}

// entries are those of one of the store's folders, by name.
func (s Store) entries(name string) ([]fs.DirEntry, error) {
	path := filepath.Join(s.Path, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, &LinkError{path}
	}
	return os.ReadDir(path)
}
