package processes

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
	"github.com/tofutools/tclaude/pkg/claude/process/store"
)

// Whose word a request that changes a run is recorded as.

// processRequestActor is the actor a run mutation records: the peer when a
// peer's manage verb runs it, else the authenticated caller.
func processRequestActor(r *http.Request, caller string) (store.ActorRef, error) {
	if actor := processseam.ActorOf(r); actor != "" {
		return store.ActorRef(actor), nil
	}
	return processTemplateAuthor(caller)
}
