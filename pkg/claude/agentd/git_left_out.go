package agentd

import (
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
)

// gitLeftOutFor is what the answer to r says about hooks and filters that were left out: their names on
// this machine, and only how many to a linked one, since names and paths are this machine's.
func gitLeftOutFor(r *http.Request, notes []gitallow.Note) agentwire.GitLeftOut {
	if len(notes) == 0 {
		return agentwire.GitLeftOut{}
	}
	if fromLinkedMachine(r) {
		return agentwire.GitLeftOut{Count: len(notes)}
	}
	out := agentwire.GitLeftOut{Programs: notes}
	if base := strings.TrimRight(need.Mail.DashboardURL(), "/"); base != "" {
		out.AllowURL = base + "/config/git"
	}
	return out
}

func fromLinkedMachine(r *http.Request) bool { return requestFromPeerNode(r) || peerNodeOf(r) != "" }

// seesGitOutput is whether r may see what an allowed hook printed. It ran with the operator's rights, so
// it may hold what no agent, linked machine or external steward may read.
func seesGitOutput(r *http.Request) bool {
	return !fromLinkedMachine(r) && classify(peerFromContext(r.Context())) == classHuman
}
