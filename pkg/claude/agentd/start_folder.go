package agentd

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// An agent's later starts go to the folder of its last one. If the way there leads
// elsewhere now, the operator decides whether the agent starts there: whoever
// starts it by hand is asked, and otherwise a message asks, once. A start records
// the folder it began in, so a yes counts for the starts after it.

const (
	startFolderChangedCode = "start_folder_changed"
	actionStartFolder      = "error:" + startFolderChangedCode
)

// startFolderChange: the start folder Was, a path without links, leads to Now.
type startFolderChange struct {
	Was string `json:"was"`
	Now string `json:"now"`
	// Decide: the operator asked for the start, so they are the one to decide.
	Decide bool `json:"decide,omitempty"`
}

func (c *startFolderChange) String() string {
	return fmt.Sprintf("the start folder leads elsewhere now: it was %s, now it leads to %s", session.PathText(c.Was), session.PathText(c.Now))
}

// startFolderAnswer is what the starter said about a changed start folder.
type startFolderAnswer struct {
	// Person: the operator is starting it, and sees the answer.
	Person bool
	// Accepted is the folder that they agreed to, the very one that they were shown.
	Accepted string
}

// startFolderChanged is the change of the start folder was, or nil. An agent
// without a sandbox works anywhere, so its start folder decides nothing.
func startFolderChanged(cfg *durableRelaunchConfig, was string) *startFolderChange {
	now, elsewhere := session.StartFolderNow(was)
	if !elsewhere {
		return nil
	}
	h, err := harness.Resolve(harnessOrDefault(cfg.Harness))
	if err != nil || !session.SandboxHolds(h, cfg.Sandbox, sandboxpolicy.Implementation(cfg.activeSandboxImplementation()), now) {
		return nil
	}
	return &startFolderChange{Was: was, Now: now}
}

// recordedStartFolder is the folder in which cfg's conversation began last, without
// links, or "" when no start recorded it.
func recordedStartFolder(cfg *durableRelaunchConfig) string {
	recorded, err := resumeprovenance.Decode(cfg.ResumeProvenance)
	if err != nil {
		return ""
	}
	return recorded.Cwd.Path
}

// resolveStartFolder is the folder for a start of convID in folder, or the change
// that stops it. without says for the operator's message what wasn't done.
func resolveStartFolder(convID string, cfg *durableRelaunchConfig, folder string, answer startFolderAnswer, without string) (string, *startFolderChange) {
	change := startFolderChanged(cfg, folder)
	switch {
	case change == nil:
		return folder, nil
	case answer.Person && answer.Accepted == change.Now:
		return change.Now, nil
	case !answer.Person:
		askAboutStartFolder(convID, change, without)
	}
	change.Decide = answer.Person
	return "", change
}

// liveStartFolder is resolveStartFolder for a start in the folder of convID's live
// pane.
func liveStartFolder(convID string, cfg *durableRelaunchConfig, tmuxSession string, answer startFolderAnswer, without string) (string, *startFolderChange, error) {
	if was := recordedStartFolder(cfg); was != "" {
		if folder, change := resolveStartFolder(convID, cfg, was, answer, without); change != nil || folder != was {
			return folder, change, nil
		}
	}
	// The way there is as it was, so the pane says best where the agent is.
	folder, err := clcommon.LivePaneCwd(tmuxSession)
	return folder, nil, err
}

// restartStartFolderFailure refuses a restart of a running agent that couldn't come
// back by itself. Call it before the stop. sandboxChanges: the restart is to change
// the sandbox, so a changed folder counts whether or not there is one now.
func restartStartFolderFailure(convID string, sandboxChanges bool) *spawnFailure {
	cfg, err := durableRelaunchConfigForConv(convID)
	if err != nil {
		return &spawnFailure{Status: http.StatusConflict, Kind: "relaunch_profile", Msg: err.Error()}
	}
	was := recordedStartFolder(cfg)
	_, change := resolveStartFolder(convID, cfg, was, startFolderAnswer{}, startFolderNotRestarted)
	if change != nil {
		return startFolderFailure(change)
	}
	if now, elsewhere := session.StartFolderNow(was); elsewhere && sandboxChanges {
		change = &startFolderChange{Was: was, Now: now}
		return &spawnFailure{Status: http.StatusConflict, Kind: startFolderChangedCode, Msg: change.String() + "; stop the agent and wake it first"}
	}
	return nil
}

// startedByOperator: the request is from this node's operator, not from an agent and
// not from a linked machine with limited rights.
func startedByOperator(r *http.Request, caller string) bool {
	return (caller == "" || caller == dashboardGranter) && peerActionFromRequest(r) == nil && peerGrantFromRequest(r) == nil
}

const (
	startFolderNotWoken       = "It wasn't started and stays off until you decide."
	startFolderNotReplaced    = "It wasn't started anew and went on as it was."
	startFolderNotCloned      = "No clone was started; the agent went on as it was."
	startFolderNotRestarted   = "It wasn't restarted and went on as it was."
	startFolderOperatorsAsked = "; the operator has been asked"
)

// askAboutStartFolder puts the change to the operator as a message, unless one since
// the agent's last start already does.
func askAboutStartFolder(convID string, change *startFolderChange, without string) {
	action := humanActionStartFolder + ":" + change.Now
	agentID, err := db.AgentIDForConv(convID)
	if err == nil && agentID != "" {
		asked, askedErr := db.HumanMessageWithActionSinceStart(agentID, convID, action)
		if asked {
			return
		}
		err = askedErr
	}
	if err != nil {
		slog.Warn("start folder: could not see whether the operator was asked", "conv", short8(convID), "error", err)
	}
	title := agentwire.FreshTitle(convID)
	subject := title + "'s start folder leads elsewhere now"
	body := fmt.Sprintf("Since %s's last start, the way to its folder leads somewhere else.\n\nwas: %s\nnow leads to: %s\n\n%s",
		title, session.PathText(change.Was), session.PathText(change.Now), without)
	m, fromTitle, group := newHumanMessageRow(convID, subject, body, "", "", "")
	m.Action = action
	if _, err := db.InsertHumanMessage(m); err != nil {
		slog.Warn("start folder: could not ask the operator", "conv", short8(convID), "error", err)
		return
	}
	dispatchHumanMessageSaying(pushNameFor(convID, title)+"'s start folder leads elsewhere now", convID, fromTitle, group, subject, body)
}

// startFolderFailure is the change as a refusal for whoever asked for the start.
func startFolderFailure(change *startFolderChange) *spawnFailure {
	message := change.String()
	if !change.Decide {
		message += startFolderOperatorsAsked
	}
	return &spawnFailure{Status: http.StatusConflict, Kind: startFolderChangedCode, Msg: message}
}

func writeStartFolderRefusal(w http.ResponseWriter, change *startFolderChange) {
	fail := startFolderFailure(change)
	writeJSON(w, fail.Status, map[string]any{"error": fail.Msg, "code": fail.Kind, "start_folder": change})
}

// startFolderTied says why a conversation can't go on in another folder, or "".
func startFolderTied(cfg *durableRelaunchConfig) string {
	h, err := harness.Resolve(harnessOrDefault(cfg.Harness))
	if err != nil {
		return ""
	}
	return session.StartFolderTied(h)
}

// startFolderActionOpen: the change that a message's button is about still waits.
func startFolderActionOpen(convID, now string) bool {
	cfg, err := durableRelaunchConfigForConv(convID)
	if err != nil {
		return false
	}
	change := startFolderChanged(cfg, recordedStartFolder(cfg))
	return change != nil && change.Now == now && startFolderTied(cfg) == ""
}
