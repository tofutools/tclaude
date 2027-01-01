package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/pelletier/go-toml/v2"
)

// Vibe's folder trust, read from vibe/core/trusted_folders.py at
// VibePinnedVersion and tried in a pane.
//
// A folder with an AGENTS.md or a .vibe or .agents directory in it, or in its
// repository above it, parks a launch on "Trust this folder?" until a decision
// exists. Decisions are two lists of resolved paths in
// <VIBE_HOME>/trusted_folders.toml:
//
//	trusted = ["/abs/project"]
//	untrusted = []
//
// The nearest entry upwards from the folder decides. Vibe rewrites the whole
// file under a flock on .trusted_folders.toml.lock beside it, which it never
// removes; this editor takes the same lock. `vibe --trust` would trust for one
// launch only, and so ask again on the next resume from a terminal.
const (
	vibeTrustFileName    = "trusted_folders.toml"
	vibeTrustStoreUI     = "$VIBE_HOME/trusted_folders.toml"
	vibeTrustLockTimeout = 5 * time.Second
)

// EnsureVibeDirTrustedForLaunch records projectDir as trusted in the store the
// launch reads. getenv nil means the ambient environment. A decision against
// the folder, its own or the nearest one above it, is never overridden.
func EnsureVibeDirTrustedForLaunch(getenv func(string) string, projectDir string) error {
	if !filepath.IsAbs(projectDir) {
		return fmt.Errorf("vibe dir-trust: project dir %q is not absolute", projectDir)
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	home := vibeHomeFrom(getenv)
	if home == "" {
		return errors.New("vibe dir-trust: cannot determine Vibe's home directory")
	}
	// Vibe resolves a folder before it looks it up.
	dir, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return fmt.Errorf("vibe dir-trust: %w", err)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("vibe dir-trust: %w", err)
	}
	// A linked store is written, and locked, where the link leads.
	path, err := atomicWriteTarget(filepath.Join(home, vibeTrustFileName))
	if err != nil {
		return fmt.Errorf("vibe dir-trust: %w", err)
	}
	lock := flock.New(filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".lock"))
	ctx, cancel := context.WithTimeout(context.Background(), vibeTrustLockTimeout)
	defer cancel()
	if locked, err := lock.TryLockContext(ctx, 20*time.Millisecond); err != nil || !locked {
		return fmt.Errorf("vibe dir-trust: the trust store is locked: %w", err)
	}
	defer func() { _ = lock.Unlock() }()
	return editHarnessConfigFile("Vibe trust store", path, 0o600,
		func(data []byte) (bool, []byte, error) { return planVibeDirTrust(data, dir) }, prepareAtomicWriteFile)
}

// planVibeDirTrust trusts dir unless a decision already covers it.
func planVibeDirTrust(data []byte, dir string) (bool, []byte, error) {
	var store struct {
		Trusted   []string `toml:"trusted"`
		Untrusted []string `toml:"untrusted"`
	}
	decoder := toml.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields() // rather than drop what a later Vibe keeps there
	if err := decoder.Decode(&store); err != nil {
		return false, nil, fmt.Errorf("vibe dir-trust: %s does not hold Vibe's two lists: %w", vibeTrustFileName, err)
	}
	for current := filepath.Clean(dir); ; current = filepath.Dir(current) {
		if slices.Contains(store.Trusted, current) {
			return false, nil, nil
		}
		if slices.Contains(store.Untrusted, current) {
			return false, nil, fmt.Errorf("vibe dir-trust: %s marks %s as not trusted; "+
				"tclaude will not override that", vibeTrustFileName, current)
		}
		if current == filepath.Dir(current) {
			break
		}
	}
	var b strings.Builder
	writeVibeTrustList(&b, "trusted", append(store.Trusted, dir))
	writeVibeTrustList(&b, "untrusted", store.Untrusted)
	return true, []byte(b.String()), nil
}

// writeVibeTrustList writes one list as Vibe does, a path a line.
func writeVibeTrustList(b *strings.Builder, name string, paths []string) {
	b.WriteString(name + " = [")
	for _, path := range paths {
		b.WriteString("\n    " + tomlQuote(path) + ",")
	}
	if len(paths) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("]\n")
}
