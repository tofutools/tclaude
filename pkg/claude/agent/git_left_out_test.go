package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

func TestPrintGitLeftOut(t *testing.T) {
	var out bytes.Buffer
	printGitLeftOut(&out, agentwire.GitLeftOut{})
	assert.Empty(t, out.String(), "nothing to say when nothing was left out")

	left := agentwire.GitLeftOut{AllowURL: "http://localhost/config/git"}
	for i := range 6 {
		left.Programs = append(left.Programs, gitallow.Note{Kind: gitallow.Hook, Name: fmt.Sprintf("h%d\x1b[2J\n", i)})
	}
	printGitLeftOut(&out, left)
	assert.Contains(t, out.String(), "2 more")
	assert.Contains(t, out.String(), "http://localhost/config/git")
	assert.NotContains(t, out.String(), "\x1b")
	assert.Equal(t, 2, bytes.Count(out.Bytes(), []byte("\n")))

	out.Reset()
	printGitLeftOut(&out, agentwire.GitLeftOut{Count: 2}) // from a linked machine
	assert.Contains(t, out.String(), "Left out: 2 of the repository's hooks and filters")
}

// The answer for --json names them in git_left_out, and has no such field when there are none.
func TestSpawnResponse_GitLeftOut(t *testing.T) {
	raw, err := json.Marshal(agentwire.SpawnResponse{GitLeftOut: agentwire.GitLeftOut{Programs: []gitallow.Note{{ID: "1", Kind: gitallow.Hook, Name: "post-checkout"}}}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"git_left_out":[{"id":"1"`)
	raw, err = json.Marshal(agentwire.SpawnResponse{})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "git_left_out")
}
