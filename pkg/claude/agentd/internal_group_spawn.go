package agentd

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Several daemon-side launches (AWB pickups, the spawn queue, federation jobs
// and spawns, agent-bundle landings) go through handleGroupSpawn in-process,
// so they get exactly the checks an HTTP spawn gets. These helpers own the
// mechanics of that: building the synthetic POST and reading its recorded
// response. Each caller still chooses the identity it spawns as and decides
// what a refusal means for it.

// internalSpawnRequest describes one in-process group-spawn POST.
type internalSpawnRequest struct {
	// Ctx is the base context; nil means context.Background().
	Ctx context.Context
	// Path is the request path. It is visible to the handler (approval
	// prompts show it), so callers keep the one they always used.
	Path string
	// Group, when set, is bound as the {name} path value.
	Group string
	Body  []byte
	// Actor is the identity the spawn runs as; nil leaves it to the caller.
	Actor *peer
	// ReservedAgentID, when set, is the agent id the launch must use.
	ReservedAgentID string
}

func newInternalSpawnRequest(in internalSpawnRequest) *http.Request {
	req := httptest.NewRequest(http.MethodPost, in.Path, bytes.NewReader(in.Body))
	if in.Ctx != nil {
		req = req.WithContext(in.Ctx)
	}
	if in.Group != "" {
		req.SetPathValue("name", in.Group)
	}
	if in.ReservedAgentID != "" {
		req = req.WithContext(context.WithValue(req.Context(), reservedAgentIDContextKey{}, in.ReservedAgentID))
	}
	if in.Actor != nil {
		req = req.WithContext(context.WithValue(req.Context(), peerKey{}, in.Actor))
	}
	return req
}

// serveInternalGroupSpawn runs handleGroupSpawn in-process and records its
// response.
func serveInternalGroupSpawn(r *http.Request, g *db.AgentGroup) core.InternalSpawnResult {
	rec := httptest.NewRecorder()
	handleGroupSpawn(rec, r, g)
	return core.RecordedSpawnResult(rec)
}
