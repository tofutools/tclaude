package harness

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// materializeHashedFiles writes files, keyed by slash-separated paths
// relative to the directory, read-only under root in a directory named by
// their content hash, and returns that directory. Every call checks each file
// against its embedded bytes and replaces one that differs (tampered with, or
// truncated by a crash) rather than leaving it to be loaded, and removes
// anything else in the directory: a harness that loads a whole directory
// (Vibe's --add-dir) would load a planted file too. The hash covers every
// name and content, so a new version gets a directory of its own.
func materializeHashedFiles(root string, files map[string][]byte) (string, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return "", fmt.Errorf("embedded file %q is not a relative path", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	hash := sha256.New()
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		hash.Write([]byte(name))
		hash.Write(sum[:])
	}
	dir := filepath.Join(root, hex.EncodeToString(hash.Sum(nil)[:8]))
	for _, name := range names {
		if err := materializeHashedFile(dir, filepath.FromSlash(name), files[name]); err != nil {
			return "", err
		}
	}
	if err := pruneHashedDir(dir, names); err != nil {
		return "", err
	}
	return dir, nil
}

// pruneHashedDir removes every entry under dir that is neither one of names
// nor a directory holding one. A regular file named like an in-flight write
// (materializeHashedFile's temp file) is left for its writer, which renames
// or removes it; no harness loads a stray file by that name.
func pruneHashedDir(dir string, names []string) error {
	keep := map[string]bool{".": true}
	for _, name := range names {
		for rel := filepath.FromSlash(name); rel != "."; rel = filepath.Dir(rel) {
			keep[rel] = true
		}
	}
	var stray []string
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if keep[rel] && (entry.IsDir() || entry.Type().IsRegular()) {
			return nil
		}
		if entry.Type().IsRegular() && hashedTempFileRe.MatchString(entry.Name()) {
			return nil
		}
		stray = append(stray, path)
		if entry.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range stray {
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	return nil
}

// hashedTempFileRe matches an in-flight write that another launch is still
// to rename into place: this writer's, and the `.tclaude-pi-<n>.ts` of the
// pi writer before it, which may still run beside this one during an
// upgrade and shares the pi cache directory.
var hashedTempFileRe = regexp.MustCompile(`^\.tclaude-(?:[0-9]+\.tmp|pi-[0-9]+\.ts)$`)

func materializeHashedFile(dir, name string, source []byte) error {
	// The hash directory and every directory below it must be real
	// directories: a symlink there would point the verified path elsewhere.
	parent := dir
	for _, part := range append([]string{""}, strings.Split(filepath.Dir(name), string(filepath.Separator))...) {
		if part == "." {
			continue
		}
		parent = filepath.Join(parent, part)
		if info, err := os.Lstat(parent); err == nil && !info.IsDir() {
			if err := os.Remove(parent); err != nil {
				return fmt.Errorf("replace %s: %w", parent, err)
			}
		}
	}
	path := filepath.Join(dir, name)
	if current, err := readNoFollow(path); err == nil && bytes.Equal(current, source) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tclaude-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(source); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o444); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
