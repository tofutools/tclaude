package agentd

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/docs"
	"github.com/tofutools/tclaude/pkg/claude/agentd/dashboard"
)

// The tests of this package can't import pkg/claude/daemon, which imports agentd.
func init() { SetFiles(Files{Page: dashboard.FS, Docs: docs.FS}) }

func TestServe_RefusesToStartWithoutItsFiles(t *testing.T) {
	require.NoError(t, CheckFiles())
	t.Cleanup(func() { SetFiles(Files{Page: dashboard.FS, Docs: docs.FS}) })
	for name, c := range map[string]struct {
		files Files
		says  string
	}{
		"no page":       {Files{Docs: docs.FS}, "built without the dashboard's page"},
		"no docs":       {Files{Page: dashboard.FS}, "built without the docs"},
		"an empty page": {Files{Page: fstest.MapFS{}, Docs: docs.FS}, "built without the dashboard's page"},
	} {
		t.Run(name, func(t *testing.T) {
			SetFiles(c.files)
			err := runServe(&serveParams{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.says)
			assert.Contains(t, err.Error(), "tclaude agentd serve")
		})
	}
}
