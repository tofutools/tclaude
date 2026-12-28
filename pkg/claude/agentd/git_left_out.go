package agentd

import (
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

// gitOutcomeFor is what the answer to r says about a repository's hooks, filters and LFS files when a
// worktree of it was made. What was left out has its name on this machine, and only a number for a linked
// one, since names and paths are this machine's. That one failed is said to all; what it printed, and why
// files couldn't be fetched, only to this machine's operator.
func gitOutcomeFor(r *http.Request, added worktree.Added) (out agentwire.GitOutcome) {
	if fromLinkedMachine(r) {
		out.Count = len(added.LeftOut)
	} else if len(added.LeftOut) > 0 {
		out.Programs = added.LeftOut
		if base := strings.TrimRight(popupBaseURL, "/"); base != "" {
			out.AllowURL = base + "/config/git"
		}
	}
	operator := seesGitOutput(r)
	for _, f := range added.Failed {
		failed := agentwire.GitProgramFailed{Kind: f.Kind, Name: f.Name, ExitCode: f.ExitCode}
		if operator {
			failed.Output = f.Output
		}
		out.Failed = append(out.Failed, failed)
	}
	if added.NotFetched != nil {
		out.LFSMissing = true
		if operator {
			out.LFSMissingWhy = added.NotFetched.Error()
		}
	}
	return out
}

func fromLinkedMachine(r *http.Request) bool { return requestFromPeerNode(r) || peerNodeOf(r) != "" }

// seesGitOutput is whether r may see what an allowed hook printed. It ran with the operator's rights, so
// it may hold what no agent, linked machine or external steward may read.
func seesGitOutput(r *http.Request) bool {
	return !fromLinkedMachine(r) && classify(peerFromContext(r.Context())) == classHuman
}
