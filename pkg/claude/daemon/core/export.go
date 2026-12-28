package core

import (
	"path/filepath"
	"strings"
	"unicode"
)

// SanitizeExportFilename reduces a caller-supplied name to a safe base
// filename: path separators stripped, control characters dropped, length
// bounded, with a sensible default. The result is only ever joined under the
// per-job directory, so this is defence-in-depth against traversal.
func SanitizeExportFilename(name string) string {
	name = strings.TrimSpace(name)
	// Take the base only — kill any directory components (incl. Windows "\").
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	// Drop path separators, NUL, control chars, and the quote/semicolon that
	// would break the Content-Disposition header this name is interpolated into.
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == 0 || r == '"' || r == ';' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	// Reject the path-y leftovers Base can return for degenerate input.
	if name == "" || name == "." || name == ".." {
		return "export.zip"
	}
	// Bound the length on rune boundaries so truncation never splits a
	// multi-byte character into invalid UTF-8.
	if r := []rune(name); len(r) > 200 {
		name = string(r[:200])
	}
	return name
}
