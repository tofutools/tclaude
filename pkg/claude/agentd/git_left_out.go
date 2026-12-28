package agentd

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
	"github.com/tofutools/tclaude/pkg/common/termtext"
)

// gitOutcomeFor is what the answer to r says about a repository's hooks, filters and LFS files when a
// worktree of it was made. What was left out has its name on this machine, and only a number for a linked
// one, since names and paths are this machine's. That one failed is said to all; what it printed, and why
// files couldn't be fetched, only to this machine's operator.
func gitOutcomeFor(r *http.Request, added worktree.Added) agentwire.GitOutcome {
	out := gitOutcomeWithoutText(added)
	if fromLinkedMachine(r) {
		out.Programs, out.Count = nil, len(added.LeftOut)
	} else if base := strings.TrimRight(popupBaseURL, "/"); base != "" && len(out.Programs) > 0 {
		out.AllowURL = base + "/config/git"
	}
	if !seesGitOutput(r) {
		return out
	}
	for i, f := range added.Failed {
		out.Failed[i].Output = f.Output
	}
	if added.NotFetched != nil {
		out.LFSMissingWhy = added.NotFetched.Error()
	}
	return out
}

// gitOutcomeWithoutText is what anybody on this machine may know.
func gitOutcomeWithoutText(added worktree.Added) agentwire.GitOutcome {
	out := agentwire.GitOutcome{Programs: added.LeftOut, LFSMissing: added.NotFetched != nil}
	for _, f := range added.Failed {
		out.Failed = append(out.Failed, agentwire.GitProgramFailed{Kind: f.Kind, Name: f.Name, ExitCode: f.ExitCode})
	}
	return out
}

func fromLinkedMachine(r *http.Request) bool { return requestFromPeerNode(r) || peerNodeOf(r) != "" }

// seesGitOutput is whether r may see what an allowed hook printed. It ran with the operator's rights, so
// it may hold what no agent, linked machine or external steward may read.
func seesGitOutput(r *http.Request) bool {
	return !fromLinkedMachine(r) && classify(peerFromContext(r.Context())) == classHuman
}

// gitToldLeftOut are the programs that tellOperatorOfGit has named: each content once.
var gitToldLeftOut sync.Map

// tellOperatorOfGit leaves the operator a message about worktrees that the daemon made when nobody was
// there for the answer. What a hook printed isn't in it: a message can be read by others too.
func tellOperatorOfGit(what string, outcomes ...agentwire.GitOutcome) {
	var lines []string
	for _, out := range outcomes {
		for _, p := range out.Programs {
			if _, told := gitToldLeftOut.LoadOrStore(p.Repo+"\x00"+p.ID+"\x00"+p.Name, true); !told {
				lines = append(lines, fmt.Sprintf("The %s %s did not run: you haven't allowed it. Config, Git shows it.", p.Kind, termtext.Line(p.Name)))
			}
		}
		for _, f := range out.Failed {
			lines = append(lines, fmt.Sprintf("The %s %s failed (exit code %d); the worktree is there all the same.", f.Kind, termtext.Line(f.Name), f.ExitCode))
		}
		if out.LFSMissing {
			lines = append(lines, "Git LFS files couldn't be fetched, so a worktree has placeholders in their place.")
		}
	}
	if len(lines) == 0 {
		return
	}
	const from = "worktree spawn"
	subject, body := "Hooks and filters: "+what, strings.Join(lines, "\n")
	if _, err := db.InsertHumanMessage(&db.HumanMessage{FromTitle: from, Subject: subject, Body: body}); err != nil {
		slog.Warn("worktree spawn: failed to post what its git left out", "error", err)
		return
	}
	dispatchHumanMessageNotification("", from, "", subject, body)
}
