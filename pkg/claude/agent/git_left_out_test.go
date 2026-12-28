package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

func TestPrintGitLeftOut(t *testing.T) {
	var out bytes.Buffer
	printGitLeftOut(&out, agentwire.GitOutcome{})
	assert.Empty(t, out.String(), "nothing to say when nothing was left out")

	left := agentwire.GitOutcome{AllowURL: "http://localhost/config/git"}
	for i := range 6 {
		left.Programs = append(left.Programs, gitallow.Note{Kind: gitallow.Hook, Name: fmt.Sprintf("h%d\x1b[2J\n", i)})
	}
	printGitLeftOut(&out, left)
	assert.Contains(t, out.String(), "2 more")
	assert.Contains(t, out.String(), "http://localhost/config/git")
	assert.NotContains(t, out.String(), "\x1b")
	assert.Equal(t, 2, bytes.Count(out.Bytes(), []byte("\n")))

	out.Reset()
	printGitLeftOut(&out, agentwire.GitOutcome{Programs: []gitallow.Note{{Kind: gitallow.Filter, Name: "filter.up.smudge", NameInCommand: true}, {Kind: gitallow.LFS, Name: "lfs.x"}}})
	assert.Contains(t, out.String(), "filter.up.smudge, which can't be allowed. "+gitallow.NameInCommandText)
	assert.Contains(t, out.String(), "lfs.x, which can't be allowed.")
	assert.NotContains(t, out.String(), "The operator can", "nothing to look at")

	out.Reset()
	printGitLeftOut(&out, agentwire.GitOutcome{Count: 2}) // from a linked machine
	assert.Contains(t, out.String(), "Left out: 2 of the repository's hooks and filters")
}

// The answer for --json names them in git_left_out, and has no such field when there are none.
func TestSpawnResponse_GitLeftOut(t *testing.T) {
	raw, err := json.Marshal(agentwire.SpawnResponse{GitOutcome: agentwire.GitOutcome{Programs: []gitallow.Note{{ID: "1", Kind: gitallow.Hook, Name: "post-checkout"}}}})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"git_left_out":[{"id":"1"`)
	raw, err = json.Marshal(agentwire.SpawnResponse{})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "git_left_out")
}

func TestPrintGitOutcome(t *testing.T) {
	var out bytes.Buffer
	failed := agentwire.GitOutcome{LFSMissing: true, Failed: []agentwire.GitProgramFailed{{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: 3}, {Kind: gitallow.Filter, Name: "f", ExitCode: -1}}}
	printGitOutcome(&out, failed)
	assert.Contains(t, out.String(), "the hook post-checkout failed with exit code 3. The worktree is there all the same.")
	assert.Contains(t, out.String(), "the filter f did not run to its end")
	assert.Contains(t, out.String(), "placeholders")
	assert.NotContains(t, out.String(), "|", "no output for one who doesn't get any")

	out.Reset()
	failed.Failed[0].Output, failed.LFSMissingWhy = strings.Repeat("line\n", 30)+"\x1b[2Jlast\n", "no route"
	printGitOutcome(&out, failed)
	assert.Contains(t, out.String(), "(the last 20 of 31 lines)")
	assert.Contains(t, out.String(), "last\n")
	assert.Contains(t, out.String(), "no route")
	assert.NotContains(t, out.String(), "\x1b")

	out.Reset()
	printGitOutcomes(&out, []instantiateAgentResult{{Name: "a", GitOutcome: failed}, {Name: "b", GitOutcome: failed}, {Name: "c"}})
	assert.Equal(t, 1, strings.Count(out.String(), "exit code 3"), "the same is said once")
}
