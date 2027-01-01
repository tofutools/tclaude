//go:build linux

package agentd

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

func adaptOpenCodeStateLayoutForPlatform(*openCodeStateLayout) error {
	return nil
}

// prepareOpenCodeReadOnlyConfigForPlatform delegates to the shared
// implementation; see prepareOpenCodeReadOnlyConfig.
//
// This was a no-op until TCL-892: a private-state launch binds the config app
// directory read-only, so OpenCode's own bootstrap write during the FIRST
// session creation failed with EROFS and the server answered an opaque
// HTTP 500.
func prepareOpenCodeReadOnlyConfigForPlatform(
	spec *session.TclaudeLayerLaunchSpec,
) error {
	if err := prepareOpenCodeReadOnlyConfig(spec, "Linux"); err != nil {
		return err
	}
	return prepareOpenCodeHideMountpoints(spec)
}

// A private server hides the user's mutable OpenCode directories behind
// empty mounts. On first use bwrap cannot create the mountpoints once HOME
// is read-only. Derive them from the daemon's XDG settings, never mkdir an
// arbitrary path from a saved launch contract.
func prepareOpenCodeHideMountpoints(spec *session.TclaudeLayerLaunchSpec) error {
	if spec == nil || spec.Contract.HarnessName != harness.OpenCodeName || len(spec.Contract.FinalHideDirs) != 3 {
		return nil
	}
	for _, base := range []struct{ env, fallback string }{
		{"XDG_DATA_HOME", ".local/share"}, {"XDG_CACHE_HOME", ".cache"}, {"XDG_STATE_HOME", ".local/state"},
	} {
		path, err := openCodeAmbientAppDir(base.env, base.fallback)
		if err != nil {
			return err
		}
		if !slices.Contains(spec.Contract.FinalHideDirs, path) {
			continue
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			continue
		}
		parent, err := canonicalizeMissingOpenCodePath(filepath.Dir(path))
		if err != nil {
			return err
		}
		target := filepath.Join(parent, "opencode")
		if err := refuseOpenCodeProtectedStateRoot(target); err != nil {
			return err
		}
		if err := mkdirAllNoFollow(target, 0o700); err != nil {
			return fmt.Errorf("prepare OpenCode hide mountpoint %q: %w", target, err)
		}
	}
	return nil
}
