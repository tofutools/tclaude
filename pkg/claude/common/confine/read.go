package confine

import (
	"fmt"
	"io/fs"
	"path/filepath"
)

// ReadMode is the private argument with which tclaude starts itself, sets the
// bounds of a Reading and becomes the program. As with HelperMode.
const ReadMode = "__tclaude_stacked_probe_confine_read"

// Reading is what a program may read, and where it may write. It is for a git
// that reads a repository's objects. On Linux the program reads nothing else. On
// macOS it reads no other git objects, which are known by their names.
type Reading struct {
	// Read are folders and files. One that isn't there is left out, unless it's
	// a certain one; see PlaceOf.
	Read []Place
	// Write are folders in which it may read as well.
	Write []Place
	// Modes: files' modes, owners and times stay alone, as with Command.
	Modes bool
}

// Place is a folder or a file.
type Place struct {
	Path string
	// Of a certain folder: with another one at the path, the program isn't started.
	Dev, Ino uint64
}

// PlaceOf is the folder at path that info is about, and no other.
func PlaceOf(path string, info fs.FileInfo) (Place, error) {
	dev, ino, ok := identity(info)
	if !ok || !filepath.IsAbs(path) {
		return Place{}, fmt.Errorf("can't tell which folder %s is", path)
	}
	return Place{Path: path, Dev: dev, Ino: ino}, nil
}

// Place is this open folder, wherever it is by now.
func (f *Folder) Place() (Place, error) {
	path, err := f.RealPath()
	if err != nil {
		return Place{}, err
	}
	info, err := f.file.Stat()
	if err != nil {
		return Place{}, err
	}
	return PlaceOf(path, info)
}

func (p Place) certain() bool { return p.Ino != 0 }

// Reader is the beginning of a command line that starts a program, whose path
// and arguments follow, within these bounds. The first of the arguments isn't
// the program's name. file, which isn't there yet, is where the bounds may be
// kept; the program can't be started without it. It works while this process
// runs.
func Reader(file string, bounds Reading) ([]string, error) {
	if err := Available(); err != nil {
		return nil, err
	}
	return reader(file, bounds)
}
