package fleetbackup

import (
	"path/filepath"
	"strings"
)

// Filter answers whether restic would leave a path out, for the subset of
// restic's exclusion patterns a Plan uses: absolute paths with globs, one
// "**" for any number of directories, bare names, and "!" to take a match
// back. A pattern that matches a directory covers everything below it.
type Filter struct{ patterns []string }

func NewFilter(patterns []string) Filter { return Filter{patterns: patterns} }

func (f Filter) Excluded(file string) bool {
	excluded := false
	for _, pattern := range f.patterns {
		if back, ok := strings.CutPrefix(pattern, "!"); ok {
			if excluded && matchPattern(back, file) {
				excluded = false
			}
		} else if !excluded && matchPattern(pattern, file) {
			excluded = true
		}
	}
	return excluded
}

func matchPattern(pattern, file string) bool {
	if !strings.HasPrefix(pattern, "/") {
		for _, part := range strings.Split(file, "/") {
			if ok, _ := filepath.Match(pattern, part); ok {
				return true
			}
		}
		return false
	}
	// Like restic, a trailing slash means nothing: "dir/**/" is "dir/**".
	return matchParts(strings.Split(filepath.Clean(pattern), "/"), strings.Split(file, "/"))
}

func matchParts(pattern, file []string) bool {
	for i, part := range pattern {
		if part == "**" {
			for skip := i; skip <= len(file); skip++ {
				if matchParts(pattern[i+1:], file[skip:]) {
					return true
				}
			}
			return false
		}
		if i >= len(file) {
			return false
		}
		if ok, _ := filepath.Match(part, file[i]); !ok {
			return false
		}
	}
	return true
}

// escapeGlob makes a path match only itself.
func escapeGlob(file string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(file)
}
