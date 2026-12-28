package confine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// objectNames are the files of any git's store: all in a folder "objects", and
// by their names those of a store that is called otherwise. A pack may have any
// name before its ending.
var objectNames = []string{
	`/objects/`,
	`\.(pack|idx|rev|bitmap|mtimes|midx|graph)$`,
	`/[0-9a-f][0-9a-f]/[0-9a-f]+$`,
	`/multi-pack-index`,
	`/commit-graph`,
}

// Seatbelt looks at where a file really is, so a link to another store leads to
// one of the names there.
func reader(_ string, bounds Reading) ([]string, error) {
	profile := strings.Builder{}
	profile.WriteString(`(version 1)(allow default)(deny file-write*)(allow file-write* (literal "/dev/null"))(deny file-read-data`)
	for _, name := range objectNames {
		fmt.Fprintf(&profile, ` (regex #"%s")`, name)
	}
	profile.WriteString(")")
	argv := []string{sandboxExec}
	add := func(place Place, what string) error {
		path, err := place.real()
		if err != nil || path == "" {
			return err
		}
		name := fmt.Sprintf("PLACE%d", len(argv))
		fmt.Fprintf(&profile, `(allow %s (subpath (param "%s")))`, what, name)
		argv = append(argv, "-D", name+"="+path)
		return nil
	}
	for _, place := range bounds.Read {
		if err := add(place, "file-read-data"); err != nil {
			return nil, err
		}
	}
	for _, place := range bounds.Write {
		if err := add(place, "file-read-data file-write*"); err != nil {
			return nil, err
		}
	}
	return append(argv, "-p", profile.String()), nil
}

// real is the place's path without links, or nothing when it isn't there.
func (p Place) real() (string, error) {
	if !p.certain() {
		path, err := filepath.EvalSymlinks(p.Path)
		if os.IsNotExist(err) {
			return "", nil
		}
		return path, err
	}
	info, err := os.Lstat(p.Path)
	if err != nil {
		return "", err
	}
	if dev, ino, ok := identity(info); !ok || dev != p.Dev || ino != p.Ino {
		return "", fmt.Errorf("%s was replaced meanwhile", p.Path)
	}
	return p.Path, nil
}
