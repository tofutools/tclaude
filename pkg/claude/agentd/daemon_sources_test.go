package agentd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// daemonSourceFiles are the source files of the daemon's own code: this package's, by their plain
// names, and those of the packages it was split into. For tests that hold a rule over all of it.
func daemonSourceFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{".", "../daemon/core", "../daemon/chat", "../daemon/processes", "../daemon/processseam", "../daemon/taskboard", "../daemon/taskboardseam"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		before := len(out)
		for _, f := range files {
			if !strings.HasSuffix(f, "_test.go") {
				out = append(out, f)
			}
		}
		require.Greater(t, len(out), before, "no source files in %s", dir)
	}
	return out
}
