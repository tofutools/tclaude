package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/gitwork"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

func TestGitOutcome_WhoSeesWhat(t *testing.T) {
	notes := []gitallow.Note{{ID: "1", Repo: "/home/ada/src/shop/.git", Kind: gitallow.Hook, Name: "post-checkout"}, {Kind: gitallow.Filter, Name: "x"}}
	as := func(p *peer) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v1/worktrees/prepare", nil)
		return r.WithContext(context.WithValue(r.Context(), peerKey{}, p))
	}
	with := func(r *http.Request, key, value any) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), key, value))
	}
	operator := &peer{PID: 1, HumanTokenValid: true}
	dashboard := &peer{PID: 1, DashboardHuman: true}
	for name, c := range map[string]struct {
		r             *http.Request
		names, output bool
	}{
		"operator's CLI":                {as(operator), true, true},
		"dashboard":                     {as(dashboard), true, true},
		"signed-in phone":               {with(as(dashboard), remoteAuthedCtxKey{}, remoteAuthSession{}), true, true},
		"agent":                         {as(&peer{PID: 1, ConvID: "c", HasClaudeAncestor: true}), true, false},
		"external steward":              {as(&peer{PID: 1, ConvID: "c", ExternalSteward: true}), true, false},
		"unknown":                       {as(&peer{}), true, false},
		"linked machine, fully trusted": {with(as(dashboard), remoteAuthedCtxKey{}, true), false, false},
		"linked machine, known by node": {withPeerNode(as(dashboard), "node", false), false, false},
		"linked machine's own operator": {withPeerNode(as(operator), "node", true), false, false},
	} {
		got := gitOutcomeFor(c.r, worktree.Added{LeftOut: notes, NotFetched: errors.New("https://u:p@host.invalid"),
			Failed: []gitwork.ProgramFailed{{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: 3, Output: "a secret"}}})
		if c.names {
			assert.Equal(t, notes, got.Programs, name)
			assert.Zero(t, got.Count, name)
		} else {
			assert.Empty(t, got.Programs, name)
			assert.Empty(t, got.AllowURL, name)
			assert.Equal(t, 2, got.Count, name)
		}
		assert.True(t, got.LFSMissing, name)
		require.Len(t, got.Failed, 1, name)
		assert.Equal(t, "post-checkout", got.Failed[0].Name, name)
		assert.Equal(t, 3, got.Failed[0].ExitCode, name)
		wire, err := json.Marshal(got)
		require.NoError(t, err)
		assert.Equal(t, c.output, strings.Contains(string(wire), "a secret"), name)
		assert.Equal(t, c.output, strings.Contains(string(wire), "host.invalid"), name)
		assert.Empty(t, gitOutcomeFor(c.r, worktree.Added{Path: "/x"}), name)
	}
}

// A pull's answer goes to the dashboard, and to one of a linked machine.
func TestDashboardGit_WhoSeesWhat(t *testing.T) {
	result := dashboardGitResult{Path: "/x", Status: "updated"}
	result.done.LeftOut = []gitallow.Note{{ID: "1", Repo: "/home/ada/src/shop/.git", Kind: gitallow.Hook, Name: "post-merge"}}
	result.done.NotFetched = errors.New("https://u:p@host.invalid")
	result.done.Failed = []gitwork.ProgramFailed{{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: 3, Output: "a secret"}}
	r := httptest.NewRequest(http.MethodPost, "/api/git-repositories/batch", nil)
	remote := func(value any) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), remoteAuthedCtxKey{}, value))
	}
	for name, c := range map[string]struct {
		r   *http.Request
		all bool
	}{
		"dashboard":                     {r, true},
		"signed-in phone":               {remote(remoteAuthSession{}), true},
		"linked machine, fully trusted": {remote(true), false},
		"linked machine, known by node": {withPeerNode(r, "node", false), false},
	} {
		wire, err := json.Marshal(result.forCaller(c.r))
		require.NoError(t, err)
		for _, private := range []string{"a secret", "host.invalid", "/home/ada", "post-merge"} {
			assert.Equal(t, c.all, strings.Contains(string(wire), private), "%s: %s", name, private)
		}
		assert.Equal(t, !c.all, strings.Contains(string(wire), `"git_left_out_count":1`), name)
		assert.Contains(t, string(wire), `"status":"updated"`, name)
	}
}

func TestTellOperatorOfGit(t *testing.T) {
	setupTestDB(t)
	left := gitallow.Note{ID: "told-1", Repo: "/work/told/.git", Kind: gitallow.Hook, Name: "post-checkout"}
	outcome := gitOutcomeWithoutText(worktree.Added{LeftOut: []gitallow.Note{left}, NotFetched: errors.New("https://u:p@host.invalid"),
		Failed: []gitwork.ProgramFailed{{Kind: gitallow.Filter, Name: "up\x1b[2J", ExitCode: 3, Output: "a secret"}}})
	tellOperatorOfGit("wave 2 of shop", outcome)
	tellOperatorOfGit("wave 3 of shop", agentwire.GitOutcome{Programs: []gitallow.Note{left}})
	messages, err := db.ListUnreadAndRecentHumanMessages(10, 10)
	require.NoError(t, err)
	require.Len(t, messages, 1, "each content is named once")
	assert.Contains(t, messages[0].Subject, "wave 2 of shop")
	body := messages[0].Body
	assert.Contains(t, body, "The hook post-checkout did not run")
	assert.Contains(t, body, "failed (exit code 3)")
	assert.Contains(t, body, "Git LFS files couldn't be fetched")
	for _, never := range []string{"a secret", "u:p@", "\x1b"} {
		assert.NotContains(t, body, never)
	}
}

// The console says it with the spawn that follows, also when that fails.
func TestTUI_WorktreesHooksInTheLastNotice(t *testing.T) {
	made := tuiWorktreeResponse{Path: "/work/a", Created: true}
	made.GitOutcome = agentwire.GitOutcome{Failed: []agentwire.GitProgramFailed{{Kind: gitallow.Hook, Name: "post-checkout", ExitCode: 3}}}
	m := tuiModel{spawnWorktree: made}
	assert.Contains(t, m.worktreeGitNote(), "Its hook post-checkout failed.")
	assert.Contains(t, m.worktreeKeptNote(), "Its hook post-checkout failed.")
	m.spawnWorktree.Created = false
	assert.Empty(t, m.worktreeGitNote(), "one that was there before")
}
