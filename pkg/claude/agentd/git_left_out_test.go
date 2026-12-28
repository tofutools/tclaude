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
