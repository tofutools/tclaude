package agentd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

func TestGitLeftOut_WhoSeesWhat(t *testing.T) {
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
		got := gitLeftOutFor(c.r, notes)
		if c.names {
			assert.Equal(t, notes, got.Programs, name)
			assert.Zero(t, got.Count, name)
		} else {
			assert.Empty(t, got.Programs, name)
			assert.Empty(t, got.AllowURL, name)
			assert.Equal(t, 2, got.Count, name)
		}
		assert.Equal(t, c.output, seesGitOutput(c.r), name)
		assert.Empty(t, gitLeftOutFor(c.r, nil), name)
	}
}
