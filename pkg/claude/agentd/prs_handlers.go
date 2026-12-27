package agentd

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
)

// Explicit PR presentation endpoints:
//
//	GET/POST /v1/whoami/prs          → read/present/handle caller PRs (self.pr)
//	GET/POST /v1/agent/{conv}/prs    → read/present/handle another agent's PRs (agent.pr / owner)
func handleWhoamiPRs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodPost:
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "GET or POST only")
		return
	}
	convID, ok := requirePermission(w, r, PermSelfPR)
	if !ok {
		return
	}
	if convID == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			"this endpoint operates on the calling agent's own PRs; use /v1/agent/{conv}/prs to act on another agent")
		return
	}
	if r.Method == http.MethodGet {
		writePRsResponse(w, convID, convID)
		return
	}
	runPRUpdate(w, r, convID, convID)
}

func handleAgentPRs(w http.ResponseWriter, r *http.Request, targetConv string) {
	switch r.Method {
	case http.MethodGet, http.MethodPost:
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "GET or POST only")
		return
	}
	caller, ok := requireCrossAgentPermission(w, r, PermAgentPR, targetConv)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		writePRsResponse(w, targetConv, caller)
		return
	}
	runPRUpdate(w, r, targetConv, caller)
}

// unrecognisedPRURLMessage is the refusal of a URL presented without a
// summary that names no pull or merge request the daemon can read.
const unrecognisedPRURLMessage = "PR URL is not a recognised pull or merge request link; " +
	"expected https://github.com/<owner>/<repo>/pull/<number> " +
	"or https://<gitlab host>/<group>/<project>/-/merge_requests/<number>. " +
	"A PR elsewhere (another forge, GitHub Enterprise, or GitLab over http) can still be presented " +
	"with --summary to give it a label; pass the same --summary again when changing its --state"

func runPRUpdate(w http.ResponseWriter, r *http.Request, target, caller string) {
	var body struct {
		URL     string `json:"url"`
		Summary string `json:"summary"`
		State   string `json:"state"`
		Handled bool   `json:"handled"`
		RepoDir string `json:"repo_dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	body.URL = strings.TrimSpace(body.URL)
	body.Summary = strings.TrimSpace(body.Summary)
	gitProxyEnabled, err := gitProxyActivated()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", "could not determine Git proxy mode: "+err.Error())
		return
	}
	if err := validateAgentPRURL(body.URL, gitProxyEnabled); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_pr_url", err.Error())
		return
	}
	if err := validateAgentPRSummary(body.Summary); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_pr_summary", err.Error())
		return
	}
	state, err := normalizeAgentPRState(body.State)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_pr_state", err.Error())
		return
	}
	// A URL the daemon cannot read a PR number from would show as a bare
	// "PR" chip with no number, CI or review, so presenting one needs a
	// summary to label it. Marking one handled stays open, so an agent can
	// clear a bad URL stored before this check.
	if !body.Handled && state != "handled" && body.Summary == "" && deriveForgePRNumber(body.URL) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_pr_url", unrecognisedPRURLMessage)
		return
	}
	if gitProxyEnabled && !body.Handled && state != "handled" {
		repoRoot, err := presentedPRAccessValidator(r.Context(), caller, body.RepoDir, body.URL)
		if err != nil {
			writeError(w, http.StatusForbidden, "pr_repo_refused", err.Error())
			return
		}
		body.RepoDir = repoRoot
		setAuditDetail(r, body.URL)
	}

	agentID, err := db.AgentIDForConv(target)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	if agentID == "" {
		writeError(w, http.StatusNotFound, "not_found", "no agent enrolled for conv "+short8(target))
		return
	}
	if body.Handled || state == "handled" {
		if _, err := db.MarkAgentPRHandled(agentID, body.URL); err != nil {
			writeError(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		writePRUpdateResponse(w, target, caller, presentedPRView{URL: body.URL, Number: deriveForgePRNumber(body.URL), State: "handled"}, true, "")
		return
	}
	var row db.AgentPR
	if gitProxyEnabled {
		row, err = db.UpsertValidatedAgentPR(agentID, body.URL, body.Summary, state, body.RepoDir)
	} else {
		row, err = db.UpsertAgentPR(agentID, body.URL, body.Summary, state)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	views := presentedPRViews([]db.AgentPR{row})
	var view presentedPRView
	if len(views) > 0 {
		view = views[0]
	}
	dispatchPresentedPRNotification(target, view.URL, body.Summary)
	hint := ""
	if caller == target {
		hint = chatThreadForPRHint(r, caller, view.URL)
	}
	writePRUpdateResponse(w, target, caller, view, false, hint)
}

// dispatchPresentedPRNotification raises the opt-in notification for a
// freshly presented PR. notify.SendPresentedPR self-gates on config, so
// this is a no-op unless the human opted in, and the configured delivery
// channel (desktop, dashboard, or both) decides where it surfaces. Fired
// through goBackground so a slow platform send (WSL spawns PowerShell)
// never blocks the request.
//
// Only presentation notifies: marking one handled is cleanup the human
// already asked for, not a new thing to look at.
//
// The attribution is the TARGET agent — whose dashboard row carries the
// badge and whose terminal the banner focuses — not the caller, so a
// manager presenting on a worker's behalf still points the human at the
// worker. The per-agent / per-group notification filters apply as they do
// for notify-human: a muted agent's PR still shows in the dashboard, it
// just skips the banner.
func dispatchPresentedPRNotification(targetConv, prURL, summary string) {
	sessionID := notifyHumanSenderSessionID(targetConv)
	title := notifyHumanCallerTitle(targetConv)
	group := notifyHumanCallerGroup(targetConv)
	goBackground(func() {
		if targetConv != "" && !notify.AllowedForConv(targetConv) {
			return
		}
		notify.SendPresentedPR(sessionID, title, group, prURL, summary)
	})
}

func writePRsResponse(w http.ResponseWriter, convID, caller string) {
	agentID, err := db.AgentIDForConv(convID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	if agentID == "" {
		writeError(w, http.StatusNotFound, "not_found", "no agent enrolled for conv "+short8(convID))
		return
	}
	all, err := listVisiblePresentedPRs()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"conv_id": convID,
		"prs":     presentedPRViews(all[agentID]),
	})
}

func writePRUpdateResponse(w http.ResponseWriter, target, caller string, view presentedPRView, handled bool, hint string) {
	resp := map[string]any{
		"conv_id": target,
		"pr":      view,
		"handled": handled,
	}
	if hint != "" {
		resp["hint"] = hint
	}
	if caller != "" && caller != target {
		resp["caller_conv"] = caller
		stampCallerAgentID(resp, caller)
	}
	writeJSON(w, http.StatusOK, resp)
}
