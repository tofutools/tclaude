package agentd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

// unsaved_changes.go: an agent's worktree isn't deleted with changes that aren't
// committed, unless the caller has said so and knew of them. Who can be asked is
// asked before anything happens. For all others, and for what came since, the
// worktree stays: see keptForUnsaved, which every removal goes through.

// worktreeChangesFn lists the changed and new files in a worktree; see
// SetWorktreeFnsForTest.
var worktreeChangesFn = worktree.ChangesIn

const codeUnsavedChanges = "unsaved_changes"

// unsavedWorktree is one that would lose changes, as the caller is told.
type unsavedWorktree struct {
	ID      string   `json:"id"` // what was shown; consent goes by it
	AgentID string   `json:"agent_id,omitempty"`
	ConvID  string   `json:"conv_id"`
	Title   string   `json:"title,omitempty"`
	Path    string   `json:"path"`
	Branch  string   `json:"branch,omitempty"`
	Count   int      `json:"count"`             // of the files, 0 with Unknown
	Files   []string `json:"files"`             // the first few
	Unknown bool     `json:"unknown,omitempty"` // it couldn't be told
}

const unsavedNamed = 5 // how many files are named

// withUnsaved looks for changes that removing the worktree would lose.
func (v agentWorktreeView) withUnsaved() agentWorktreeView {
	if v.Kind == "linked" && worktreeOfOthers(v) == "" {
		var err error
		v.Changes, err = worktreeChangesFn(v.Path)
		if v.Unknown = err != nil; v.Unknown {
			v.Changes = nil
		}
		v.Unsaved = v.Unknown || len(v.Changes) > 0
	}
	// Nothing unsaved is lost that wasn't said.
	v.Unsure = v.Why != "" && !v.Unsaved
	return v
}

// keptForUnsaved is why the worktree stays: it has changes now that the caller
// didn't know of, or didn't say may go. "" when there are none.
func keptForUnsaved(wt agentWorktreeView) string {
	if wt.Discard && wt.Unknown {
		return "" // nothing more can be told than that they may go
	}
	now, err := worktreeChangesFn(wt.Path)
	if err != nil {
		return "worktree kept — it can't be told whether " + wt.Path + " has unsaved changes"
	}
	since := ""
	if wt.Discard {
		now = slices.DeleteFunc(slices.Clone(now), func(file string) bool { return slices.Contains(wt.Changes, file) })
		since = " that weren't there when it was asked"
	}
	if len(now) == 0 {
		return ""
	}
	return "worktree kept — " + wt.Path + " has unsaved changes" + since + ": " + namedFiles(now)
}

// keptAsShown is keptForUnsaved for the changes that were there when it was looked
// at, before the agent stops.
func keptAsShown(wt agentWorktreeView) string {
	switch {
	case !wt.Unsaved || wt.Discard:
		return ""
	case wt.Unknown:
		return "worktree kept — it can't be told whether " + wt.Path + " has unsaved changes"
	}
	return "worktree kept — " + wt.Path + " has unsaved changes: " + namedFiles(wt.Changes)
}

func namedFiles(files []string) string {
	var names []string
	for _, file := range files[:min(len(files), unsavedNamed)] {
		names = append(names, plainName(file))
	}
	text := fmt.Sprintf("%d file%s (%s", len(files), pluralSuffix(len(files)), strings.Join(names, ", "))
	if len(files) > len(names) {
		text += ", …"
	}
	return text + ")"
}

// plainName is a file's name for one line of a message.
func plainName(file string) string {
	if len(file) > 120 {
		file = "…" + strings.ToValidUTF8(file[len(file)-117:], "")
	}
	if quoted := fmt.Sprintf("%q", file); quoted != `"`+file+`"` {
		return quoted
	}
	return file
}

// unsavedOf is what the caller is told of the agent's worktree.
func unsavedOf(convID string, wt agentWorktreeView) unsavedWorktree {
	u := unsavedWorktree{ID: wt.id(), AgentID: peerAgentID(convID), ConvID: convID, Title: agentwire.FreshTitle(convID),
		Path: wt.Path, Branch: wt.Branch, Files: []string{}, Unknown: wt.Unknown}
	if !wt.Unknown {
		u.Count = len(wt.Changes)
		for _, file := range wt.Changes[:min(len(wt.Changes), unsavedNamed)] {
			u.Files = append(u.Files, plainName(file))
		}
	}
	return u
}

// unsavedError: nothing was done, as these worktrees would lose changes.
type unsavedError struct{ Worktrees []unsavedWorktree }

func (e *unsavedError) Error() string {
	lines := []string{"Nothing was done yet: unsaved changes would be deleted with the agent."}
	if len(e.Worktrees) > 1 {
		lines[0] = fmt.Sprintf("Nothing was done yet: unsaved changes would be deleted with %d agents.", len(e.Worktrees))
	}
	for _, u := range e.Worktrees {
		what := "it can't be told which files"
		if !u.Unknown {
			what = fmt.Sprintf("%d changed or new file%s: %s", u.Count, pluralSuffix(u.Count), strings.Join(u.Files, ", "))
			if u.Count > len(u.Files) {
				what += ", …"
			}
		}
		lines = append(lines, fmt.Sprintf("  %s, %s: %s", cmpTitle(u), u.Path, what))
	}
	return strings.Join(lines, "\n")
}

func cmpTitle(u unsavedWorktree) string {
	if u.Title != "" {
		return u.Title
	}
	return short8(u.ConvID)
}

func writeUnsaved(w http.ResponseWriter, e *unsavedError) {
	writeJSON(w, http.StatusConflict, map[string]any{"code": codeUnsavedChanges, "error": e.Error(), "unsaved": e.Worktrees})
}

// mayDiscard: the caller said that all unsaved changes that are there now may go.
func mayDiscard(query url.Values) bool {
	return query.Get("discard_changes") == "1" || query.Get("discard_changes") == "true"
}

// losesUnsaved: it's one that would be deleted, so its changes matter.
func (v agentWorktreeView) losesUnsaved() bool { return v.Removable() && !v.OutOfReach }

// askedUnsaved is wt as the caller wants it removed. The error says that nothing
// may be done before they have been asked; changed, that it isn't as it was shown:
// expected_unsaved is 0 when they saw no changes, or else the id of what they saw.
func (v agentWorktreeView) askedUnsaved(convID string, query url.Values) (_ agentWorktreeView, changed bool, ask *unsavedError) {
	if !v.losesUnsaved() {
		return v, false, nil
	}
	v = v.withUnsaved()
	shown := query.Get("expected_unsaved")
	v.Discard = mayDiscard(query) || shown != "" && shown == v.id()
	switch {
	case !v.Unsaved || v.Discard:
		return v, false, nil
	case shown != "":
		return v, true, nil
	}
	return v, false, &unsavedError{[]unsavedWorktree{unsavedOf(convID, v)}}
}

// lookForUnsaved looks through the worktrees of many agents, by their
// conversations, and marks those that may go with their changes. The others with
// changes are given back, in the order of convs.
func lookForUnsaved(views map[string]agentWorktreeView, convs []string, discard func(agentWorktreeView) bool) []unsavedWorktree {
	looked := make([]agentWorktreeView, len(convs))
	forEachAgentConcurrently(convs, batchAgentOpConcurrency, func(i int, convID string) {
		looked[i] = views[convID]
		if looked[i].losesUnsaved() {
			looked[i] = looked[i].withUnsaved()
			looked[i].Discard = discard(looked[i])
		}
	})
	list := []unsavedWorktree{}
	for i, convID := range convs {
		views[convID] = looked[i]
		if looked[i].Unsaved && !looked[i].Discard {
			list = append(list, unsavedOf(convID, looked[i]))
		}
	}
	return list
}

// asShown is for a page: only what it showed may go, by the ids of that.
func asShown(ids []string) func(agentWorktreeView) bool {
	return func(wt agentWorktreeView) bool { return slices.Contains(ids, wt.id()) }
}

// dashboardUnsavedWorktrees says which of these agents' worktrees would lose
// changes with them, for the dialogs about many agents:
// POST /api/cleanup/unsaved {"agents": […], "mode": "retire"|"delete"}.
func dashboardUnsavedWorktrees(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Agents []string `json:"agents"`
		Mode   string   `json:"mode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "decode body: "+err.Error(), http.StatusBadRequest)
		return
	}
	leaving := map[string]bool{}
	for _, selector := range body.Agents {
		if convID, ok := resolveCleanupConv(selector); ok {
			leaving[convID] = true
		}
	}
	claims := captureAgentWorktreeClaims()
	views, convs := map[string]agentWorktreeView{}, []string{}
	for _, selector := range body.Agents {
		convID, ok := resolveCleanupConv(selector)
		if _, twice := views[convID]; !ok || twice {
			continue
		}
		excluding := map[string]bool{convID: true}
		if body.Mode == "delete" {
			excluding = leaving
		}
		views[convID] = claims.resolve(convID, excluding)
		convs = append(convs, convID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"unsaved": lookForUnsaved(views, convs, func(agentWorktreeView) bool { return false })})
}
