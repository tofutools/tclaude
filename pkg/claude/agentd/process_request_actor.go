package agentd

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/process/store"
)

// Whose word a request that changes a run is recorded as.

// processActorKey carries the actor a peer's manage verb records.
type processActorKey struct{}

// processRequestActor is the actor a run mutation records: the peer when a
// peer's manage verb runs it, else the authenticated caller.
func processRequestActor(r *http.Request, caller string) (store.ActorRef, error) {
	if actor, _ := r.Context().Value(processActorKey{}).(string); actor != "" {
		return store.ActorRef(actor), nil
	}
	return processTemplateAuthor(caller)
}
