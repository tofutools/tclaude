package agentd

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/docs"
	"github.com/tofutools/tclaude/pkg/claude/agentd/dashboard"
)

// testFilesIn hands the files in for this package's tests, which can't import
// pkg/claude/daemon: that imports agentd. A variable and not init(), because
// dashboardAssets reads the page while the variables are set, and names this one.
var testFilesIn = func() bool {
	SetFiles(testFiles)
	return true
}()

var testFiles = Files{Page: dashboard.FS, Docs: docs.FS, ChatSkill: ChatSkill{
	Hint:    func() string { return "" },
	State:   func() (string, error) { return "missing", nil },
	Install: func() ([]string, error) { return nil, nil },
}}

func TestServe_RefusesToStartWithoutItsFiles(t *testing.T) {
	require.NoError(t, CheckFiles())
	t.Cleanup(func() { SetFiles(testFiles) })
	for name, c := range map[string]struct {
		files Files
		says  string
	}{
		"no page":       {Files{Docs: docs.FS, ChatSkill: testFiles.ChatSkill}, "built without the dashboard's page"},
		"no docs":       {Files{Page: dashboard.FS, ChatSkill: testFiles.ChatSkill}, "built without the docs"},
		"no skill":      {Files{Page: dashboard.FS, Docs: docs.FS}, "built without the chat's skill"},
		"an empty page": {Files{Page: fstest.MapFS{}, Docs: docs.FS, ChatSkill: testFiles.ChatSkill}, "built without the dashboard's page"},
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
