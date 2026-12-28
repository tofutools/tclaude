package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SpawnAttachmentMaxFileBytes caps a single uploaded file. Screenshots and
// short text/code files are the expected payloads; 25 MiB is generous for
// those while still rejecting an accidental giant upload.
const SpawnAttachmentMaxFileBytes = 25 << 20

// SpawnAttachmentMaxTotalBytes caps one upload batch across all its files.
const SpawnAttachmentMaxTotalBytes = 100 << 20

// SpawnAttachmentMaxFiles caps how many files one batch may carry. Matches
// the daemon-side maxSpawnAttachments backstop on the spawn request.
const SpawnAttachmentMaxFiles = MaxSpawnAttachments

// SpawnAttachmentsBase is the parent of all per-batch upload dirs. Kept under
// the OS temp dir (per-user on macOS) so uploads never touch the user's repo
// and the OS reclaims them eventually even if the sweep never runs. A var (not
// a const) so tests can repoint it at a t.TempDir() — cross-platform isolation
// that an env override can't give (Windows os.TempDir() ignores $TMPDIR).
var SpawnAttachmentsBase = filepath.Join(os.TempDir(), "tclaude-spawn-attachments")

func SpawnAttachmentsBaseDir() string { return SpawnAttachmentsBase }

// SanitizeAttachmentFilename reduces an uploaded filename to a safe basename:
// path components stripped, control chars and separators dropped, length
// bounded, and a fallback applied for an empty / "." / ".." result. The cleaned
// name is only ever joined under the per-batch dir, but defending here keeps a
// crafted multipart filename (e.g. "../../etc/foo") from escaping it.
func SanitizeAttachmentFilename(name string) string {
	// Drop any directory part the client included (both separators, since a
	// Windows client may send backslashes).
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	// Bound the length while preserving a short extension.
	const maxNameLen = 128
	if len(name) > maxNameLen {
		ext := filepath.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		stem := strings.TrimSuffix(name, ext)
		for len(stem) > maxNameLen-len(ext) {
			_, size := utf8.DecodeLastRuneInString(stem)
			if size == 0 {
				break
			}
			stem = stem[:len(stem)-size]
		}
		name = stem + ext
	}
	if name == "" || name == "." || name == ".." {
		return "attachment"
	}
	return name
}

// UniqueAttachmentName ensures the (already sanitised) name is unique within a
// batch, appending "-1", "-2", … before the extension on a collision so two
// "screenshot.png" uploads don't clobber each other.
func UniqueAttachmentName(name string, used map[string]bool) string {
	if !used[name] {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		cand := stem + "-" + strconv.Itoa(i) + ext
		if !used[cand] {
			return cand
		}
	}
}
