package agentd

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

type stewardRetained struct {
	state   db.StewardSwitchState
	AgentID string `json:"agent_id"`
	Name    string `json:"name"`
	stewardDemotion
	Jobs db.StewardJobs `json:"jobs"`
}

type stewardSwitchReview struct {
	Manual  bool `json:"manual,omitempty"`
	Offline bool `json:"offline,omitempty"`
	*stewardHandoverPreview
	Alias         string            `json:"alias"`
	Readiness     string            `json:"readiness"`
	BlockedReason string            `json:"blocked_reason,omitempty"`
	ReviewToken   string            `json:"review_token"`
	Jobs          db.StewardJobs    `json:"jobs"`
	Retained      []stewardRetained `json:"retained_access"`
	InheritedSudo []string          `json:"inherited_sudo"`
	Offered       []string          `json:"offered"`
	active        string
	stamp         string
	move          db.StewardMove
}

type stewardSwitchOutcome struct {
	Offline bool `json:"offline,omitempty"`
	stewardHandoverOutcome
	Warnings  []string          `json:"warnings"`
	Paused    int               `json:"paused"`
	Resumed   int               `json:"resumed"`
	NoteSent  bool              `json:"note_sent"`
	BriefSent bool              `json:"brief_sent"`
	Retained  []stewardRetained `json:"retained_access"`
}

type stewardSwitchRequest struct {
	Manual      bool   `json:"manual,omitempty"`
	Offline     bool   `json:"offline,omitempty"`
	Agent       string `json:"agent"`
	ActiveAgent string `json:"active_agent"`
	ReviewToken string `json:"review_token"`
	Note        string `json:"note"`
	AcceptExtra bool   `json:"accept_extra"`
}

func stewardSwitchMember(group int64, conv string) db.AgentGroupMember {
	return db.AgentGroupMember{GroupID: group, ConvID: conv, Role: scribeScopeRole(stewardScopeKind + "/"), Descr: scribeScopeDescr(stewardScopeKind + "/")}
}

func stewardSwitchRoster(active string, groupID int64) ([]stewardRetained, error) {
	retained := []stewardRetained{}
	for _, conv := range stewardConvs() {
		id, err := db.AgentIDForConv(conv)
		if err != nil {
			return nil, err
		}
		if id == active {
			continue
		}
		demotion, err := readStewardDemotion(conv, id)
		if err != nil {
			return nil, err
		}
		state, err := db.ReadStewardSwitchState(groupID, id, "")
		if err != nil {
			return nil, err
		}
		retained = append(retained, stewardRetained{state: state, AgentID: id, Name: stewardAgentName(conv), stewardDemotion: *demotion, Jobs: state.Jobs})
	}
	return retained, nil
}

// A human may deliberately select a running roster member without asking
// the provider to answer first. Bind that decision to this exact launch.
// Ordinary checked switches still require the matching reply.
func runningStewardStamp(conv, id string) (string, string) {
	current, err := stewardLifecycleTarget(id)
	if err != nil {
		return "", err.Error()
	}
	session := stewardSession(conv)
	if current != conv || session == "" {
		return "", "The running session changed. Refresh the roster."
	}
	return "running:" + session, ""
}

// Offline assignment is an explicit choice of a saved identity. Never treat a
// failed readiness check or an uncertain pane probe as evidence of a stop.
func stoppedStewardStamp(conv, id string, online bool) (string, string) {
	if online {
		return "", "This agent is online. Check its reply before switching."
	}
	current, err := stewardLifecycleTarget(id)
	if err != nil {
		return "", err.Error()
	}
	if current != conv {
		return "", "The agent changed. Refresh the roster."
	}
	if pending, err := db.GetPendingSpawnByAgentID(id); err != nil || pending != nil {
		return "", "The agent is starting or its launch cannot be verified. Refresh the roster."
	}
	rows, err := db.FindSessionsByConvID(conv)
	if err != nil {
		return "", "Could not verify whether the agent is stopped."
	}
	// Bind the token to the stopped generation too: a resume and another stop
	// between preview and confirmation requires a new review.
	hash := sha256.New()
	for _, row := range rows {
		if row.TmuxSession != "" {
			if alive, known := lifecycleSessionAlive(row.TmuxSession); alive || !known {
				return "", "Confirm that the agent is stopped before making it current."
			}
		}
		launch, err := db.GetSessionExitLaunchIdentity(row.ID)
		if err != nil || launch.TmuxSession != row.TmuxSession {
			return "", "The launch changed. Refresh the roster."
		}
		fmt.Fprintf(hash, "%q/%d/%q/%d\n", row.ID, row.CreatedAt.UnixNano(), launch.Generation, row.PID)
	}
	return fmt.Sprintf("stopped:%x", hash.Sum(nil)), ""
}

// reviewStewardSwitch is read-only. Rebuild the same plan under the role lock
// at confirmation; the client supplies neither privileges nor job identifiers.
func reviewStewardSwitch(cfg *config.Config, res *agentwire.Resolved, offline, manual bool) (*stewardSwitchReview, error) {
	active, err := db.ActiveStewardAgent()
	if err != nil {
		return nil, err
	}
	group, err := db.GetAgentGroupByName(stewardGroupName)
	if err != nil {
		return nil, err
	}
	var groupID int64
	if group != nil {
		groupID = group.ID
	}
	from, to := active, res.AgentID
	if active == res.AgentID {
		from, to = "", ""
	}
	move := db.StewardMove{From: from, To: to, Group: stewardSwitchMember(groupID, res.ConvID),
		RoleBy: stewardRoleGranter, SudoBy: stewardCarriedGranter}
	move.State, err = db.ReadStewardSwitchState(groupID, from, to)
	if err != nil {
		return nil, err
	}
	preview, err := stewardPreview(cfg, res)
	if err != nil {
		return nil, err
	}
	view := &stewardSwitchReview{stewardHandoverPreview: preview, Alias: cfg.StewardName(), active: active,
		Readiness: stewardReadiness(res.ConvID, res.AgentID), InheritedSudo: []string{}, Offered: preview.offered}
	view.stamp = stewardReadinessStamp(res.ConvID, res.AgentID)
	view.Retained, err = stewardSwitchRoster(active, groupID)
	if err != nil {
		return nil, err
	}
	switch {
	case !cfg.StewardsEnabled():
		view.BlockedReason = stewardsDisabledMessage
	case group == nil || !isScribeGroup(group) || active == "":
		view.BlockedReason = "No active Steward to switch from."
	case preview.AlreadyActive:
		view.BlockedReason = "This is already the active Steward."
	case len(view.Retained) > 0:
		view.BlockedReason = "Review the other agent’s Steward access before switching."
	case preview.Previous == nil || preview.Previous.AgentID != active:
		view.BlockedReason = "The active Steward could not be verified."
	case preview.Refused != "":
		view.BlockedReason = preview.Refused
	case manual && offline:
		view.BlockedReason = "Choose either a running or a stopped agent."
	case offline:
		view.Offline = true
		view.stamp, view.BlockedReason = stoppedStewardStamp(res.ConvID, res.AgentID, preview.Online)
	case !preview.Online:
		view.BlockedReason = "Start or resume this agent and check its reply before switching."
	case manual:
		view.Manual = true
		view.stamp, view.BlockedReason = runningStewardStamp(res.ConvID, res.AgentID)
	case view.stamp == "":
		view.BlockedReason = "Check this agent’s reply before switching."
	}
	view.Jobs = move.State.Jobs
	if preview.Previous != nil {
		move.Remove = preview.Previous.rows
		move.Held = preview.Previous.held
	}
	move.Give = preview.plan.Grant
	move.Offered = append(slices.Clone(preview.offered), db.StewardRecordOpened, db.StewardRecordPromoted)
	sudo, err := db.ListActiveStewardCarriedSudo()
	if err != nil {
		return nil, err
	}
	blocked := resolveSudoConfig(cfg, res.ConvID, res.AgentID, "").Blocklist
	for _, grant := range sudo {
		if !IsKnownPermSlug(grant.Slug) || slices.Contains(blocked, grant.Slug) || slices.Contains(sudoDefaultBlocklist, grant.Slug) {
			continue
		}
		view.InheritedSudo = append(view.InheritedSudo, grant.Slug)
		move.Sudo = append(move.Sudo, grant)
	}
	view.move = move
	// Bind review to stable identities and generations, the actual access plan
	// (including scopes), roster revisions and the proof from this exact session.
	// In particular a browser cannot switch back using a pre-switch review.
	var retainedVersions [][32]byte
	for _, old := range view.Retained {
		retainedVersions = append(retainedVersions, old.state.Version)
	}
	raw, err := json.Marshal([]any{retainedVersions, view, res.ConvID, active, view.stamp, move, cfg.StewardStartupPrompt()})
	if err != nil {
		return nil, err
	}
	view.ReviewToken = fmt.Sprintf("%x", sha256.Sum256(raw))
	return view, nil
}

func handleStewardSwitch(w http.ResponseWriter, r *http.Request)  { runStewardSwitch(w, r, false) }
func handleStewardCleanup(w http.ResponseWriter, r *http.Request) { runStewardSwitch(w, r, true) }

func runStewardSwitch(w http.ResponseWriter, r *http.Request, cleanup bool) {
	if !requireHuman(w, r, "switch the Steward") {
		return
	}
	var input stewardSwitchRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeError(w, 400, "json", "Invalid Steward switch request.")
		return
	}
	if input.Agent == "" || input.ReviewToken == "" || utf8.RuneCountInString(input.Note) > 800 || strings.ContainsRune(input.Note, 0) ||
		input.Manual && (input.Offline || cleanup) || cleanup && (input.ActiveAgent == "" || input.Note != "" || input.Offline) || !cleanup && input.ActiveAgent != "" {
		writeError(w, 400, "review", "Choose an agent, review the switch and limit the note to 800 characters.")
		return
	}
	scribeSummonMu.Lock()
	defer scribeSummonMu.Unlock()
	cfg, ok := stewardRequestConfig(w)
	if !ok {
		return
	}
	if !cfg.StewardsEnabled() {
		writeError(w, http.StatusNotFound, stewardsDisabledCode, stewardsDisabledMessage)
		return
	}
	target := input.Agent
	if cleanup {
		target = input.ActiveAgent
	}
	conv, err := db.CurrentConvForAgent(target)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	stale := func() {
		writeError(w, 409, "stale_review", "The Steward, candidate session, access or jobs changed. Review again.")
	}
	if conv == "" {
		stale()
		return
	}
	// Do not let a resume overlap a reviewed transfer to a specific session.
	if input.Offline || input.Manual {
		lock := resumeLaunchLock(conv)
		if !lock.TryLock() {
			writeError(w, 409, "busy", "The agent is changing state. Refresh the roster and review again.")
			return
		}
		defer lock.Unlock()
	}
	review, err := reviewStewardSwitch(cfg, &agentwire.Resolved{AgentID: target, ConvID: conv}, input.Offline, input.Manual)
	if err != nil {
		writeError(w, 500, "io", err.Error())
		return
	}
	if review.ReviewToken != input.ReviewToken {
		stale()
		return
	}
	if !cleanup && review.BlockedReason != "" {
		writeError(w, 409, "blocked", review.BlockedReason)
		return
	}
	if !cleanup && !input.AcceptExtra && (len(review.Extra.Standing)+len(review.Extra.Inherited)+len(review.ExtraSudo) > 0) {
		writeError(w, 409, "extra_access", "Confirm the agent’s additional access first.")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	outcome, err := applyReviewedSteward(cfg, review, input, cleanup, stewardActor(r))
	switch {
	case errors.Is(err, db.ErrStewardReviewChanged):
		stale()
	case err != nil:
		slog.Warn("steward switch rolled back", "error", err)
		writeError(w, 500, "io", "Could not switch the Steward. Reload the roster before trying again.")
	default:
		writeJSON(w, http.StatusOK, outcome)
	}
}

func applyReviewedSteward(cfg *config.Config, review *stewardSwitchReview, input stewardSwitchRequest, cleanup bool, by string) (*stewardSwitchOutcome, error) {
	m := review.move
	m.By = by
	if cleanup {
		if !review.AlreadyActive || review.active != input.ActiveAgent || input.Agent == input.ActiveAgent {
			return nil, db.ErrStewardReviewChanged
		}
		i := slices.IndexFunc(review.Retained, func(row stewardRetained) bool { return row.AgentID == input.Agent })
		if i < 0 {
			return nil, db.ErrStewardReviewChanged
		}
		old := review.Retained[i]
		m.Cleanup = true
		m.From, m.To = input.Agent, review.active
		m.Remove, m.Held = old.rows, old.held
		m.State = old.state
	}
	prev, err := db.CurrentConvForAgent(m.From)
	if err != nil {
		return nil, err
	}
	if prev == "" || m.Group.GroupID == 0 || !slices.Contains(stewardConvs(), prev) {
		return nil, db.ErrStewardReviewChanged
	}
	demotion, err := readStewardDemotion(prev, m.From)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(demotion.rows, m.Remove) || !slices.Equal(demotion.held, m.Held) {
		return nil, db.ErrStewardReviewChanged
	}
	if !cleanup {
		stamp := ""
		if review.Offline {
			stamp, _ = stoppedStewardStamp(m.Group.ConvID, m.To, false)
		} else if review.Manual {
			stamp, _ = runningStewardStamp(m.Group.ConvID, m.To)
		} else {
			stamp = stewardReadinessStamp(m.Group.ConvID, m.To)
		}
		if stamp == "" || stamp != review.stamp {
			return nil, db.ErrStewardReviewChanged
		}
	}
	if err := db.ApplyStewardMove(m); err != nil {
		return nil, err
	}
	// From this point a retry must not repeat the move, or send the note twice.
	out := &stewardSwitchOutcome{Offline: review.Offline, stewardHandoverOutcome: stewardHandoverOutcome{AgentID: m.To, Name: review.Name,
		Previous: stewardAgentName(prev), Then: stewardThenRoster}, Warnings: []string{}, Retained: []stewardRetained{},
		Paused: len(m.State.Jobs.Pause)}
	if !cleanup {
		out.Resumed = len(m.State.Jobs.Resume)
		if err := sendStewardBrief(cfg, m.Group.GroupID, m.Group.ConvID, out.Resumed); err != nil {
			out.Warnings = append(out.Warnings, "The seat moved but the role brief could not be delivered.")
		} else {
			out.BriefSent = true
			if note := strings.TrimSpace(input.Note); note != "" {
				_, err := queueAgentMessage(&db.AgentMessage{ToConv: m.Group.ConvID, Subject: "Operator handoff note", Body: note})
				if err != nil {
					out.Warnings = append(out.Warnings, "The seat moved but your handoff note could not be delivered.")
				} else {
					out.NoteSent = true
				}
			}
		}
		autoFetchKnowledgeSource(cfg)
	}
	if err := tellStoodDown(prev, out.Name, demotion, true, out.Paused); err != nil {
		out.Warnings = append(out.Warnings, "The former Steward could not be notified of its demotion.")
	}
	for _, id := range []string{m.From, m.To} {
		if warning := reconcileOwnedStandingOrderHooks(id); warning != "" {
			out.Warnings = append(out.Warnings, warning)
		}
	}
	retained, err := stewardSwitchRoster(m.To, m.Group.GroupID)
	if err != nil {
		out.Warnings = append(out.Warnings, "Could not verify the former Steward’s access. Refresh the roster.")
	} else {
		out.Retained = retained
	}
	out.Warning = strings.Join(out.Warnings, " ")
	return out, nil
}
