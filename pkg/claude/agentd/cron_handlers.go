package agentd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/cronexpr"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// `tclaude agent cron` HTTP surface — recurring scheduled jobs.
//
// A job's target is either a single conv or a whole group. A group
// target uses the `group:<name>` / `group:<id>` selector grammar shared
// with `tclaude agent message`; the scheduler resolves the group's
// membership at fire time and fans the body out to every member.
//
// Permissions model:
//   - GET  /v1/cron          → list jobs visible to caller (own + conv
//                              jobs targeting a group caller owns +
//                              group jobs whose group caller belongs to)
//   - POST /v1/cron          → create a job. Auth depends on the target:
//   - conv target == caller → self.schedule
//   - conv target != caller → agent.schedule, OR caller owns a
//     group containing target
//   - group target          → caller is a member or owner of the
//     target group (mirrors the `group:` multicast gate)
//   - DELETE /v1/cron/{id}   → delete a job (and the by-id enable /
//     disable / run-now / patch routes). Auth: caller is the job's
//     owner_conv, OR — for a conv job — has agent.schedule / owns a
//     group containing target_conv, OR — for a group job — is a member
//     or owner of the target group.
//
// Humans (no Claude ancestor) bypass all permission checks — same
// convention as the rest of the v1 surface.

// jobJSON is the wire-shape for an AgentCronJob row. Mirrors the DB
// struct but uses ISO timestamps and seconds-as-string for human
// friendliness.
type jobJSON struct {
	ID              int64  `json:"id"`
	Name            string `json:"name,omitempty"`
	OwnerAgent      string `json:"owner_agent,omitempty"`
	OwnerConv       string `json:"owner_conv"`
	TargetKind      string `json:"target_kind"`
	TargetAgent     string `json:"target_agent,omitempty"`
	TargetConv      string `json:"target_conv"`
	GroupID         int64  `json:"group_id,omitempty"`
	GroupName       string `json:"group_name,omitempty"`
	TargetRole      string `json:"target_role,omitempty"`
	IntervalSeconds int64  `json:"interval_seconds"`
	CronExpr        string `json:"cron_expr,omitempty"`
	Subject         string `json:"subject,omitempty"`
	Body            string `json:"body"`
	// BodyWheelID names the wheel each firing draws its message from ("" =
	// the fixed body, which is otherwise the optional prefix); BodyWheelName
	// is its name, "" when the wheel is gone.
	BodyWheelID                string   `json:"body_wheel_id"`
	BodyWheelName              string   `json:"body_wheel_name,omitempty"`
	ActionKind                 string   `json:"action_kind"`
	SpawnProfile               string   `json:"spawn_profile,omitempty"`
	SpawnRoleRefs              []string `json:"spawn_roles,omitempty"`
	SpawnNameTemplate          string   `json:"spawn_name_template,omitempty"`
	SpawnInstructionTemplate   string   `json:"spawn_instruction_template,omitempty"`
	SpawnConcurrencyPolicy     string   `json:"spawn_concurrency_policy,omitempty"`
	SpawnMaxLiveWorkers        int      `json:"spawn_max_live_workers,omitempty"`
	SpawnWorkerDeadlineSeconds int64    `json:"spawn_worker_deadline_seconds,omitempty"`
	Enabled                    bool     `json:"enabled"`
	RunImmediately             bool     `json:"run_immediately"`
	QueueWhenOffline           bool     `json:"queue_when_offline"`
	OperatorAuthored           bool     `json:"operator_authored,omitempty"`
	// OwnerPeer is the linked node that scheduled the job here (S7b), and
	// OwnerPeerAgent its agent that did, "" for its operator.
	OwnerPeer      string `json:"owner_peer,omitempty"`
	OwnerPeerAgent string `json:"owner_peer_agent,omitempty"`
	// DisabledReason marks WHY a disabled job is disabled (schema v94): "" for
	// a normal human enable/disable, or "group-retired" when a retire that
	// emptied the target group auto-paused it. Surfaced so a reader can tell a
	// tclaude-paused rhythm from a hand-paused one — `task-force status`
	// (JOH-346) renders it as "disabled (auto: group-retired)". omitempty:
	// only the exceptional auto-disabled state serializes.
	DisabledReason string `json:"disabled_reason,omitempty"`
	// MadeBy is the linked machine that set the job up here, or changed it last.
	MadeBy        *db.MadeByView `json:"made_by,omitempty"`
	CreatedAt     string         `json:"created_at,omitempty"`
	LastRunAt     string         `json:"last_run_at,omitempty"`
	LastRunStatus string         `json:"last_run_status,omitempty"`
	Warnings      []string       `json:"warnings,omitempty"`
}

func toJobJSON(j *db.AgentCronJob) jobJSON {
	out := jobJSON{
		ID:                         j.ID,
		Name:                       j.Name,
		OwnerAgent:                 j.OwnerAgent,
		OwnerConv:                  j.OwnerConv,
		TargetKind:                 j.TargetKind,
		TargetAgent:                j.TargetAgent,
		TargetConv:                 j.TargetConv,
		GroupID:                    j.GroupID,
		TargetRole:                 j.TargetRole,
		IntervalSeconds:            j.IntervalSeconds,
		CronExpr:                   j.CronExpr,
		Subject:                    j.Subject,
		Body:                       j.Body,
		BodyWheelID:                j.BodyWheelID,
		BodyWheelName:              wheelName(j.BodyWheelID),
		ActionKind:                 j.ActionKind,
		SpawnProfile:               j.SpawnProfile,
		SpawnRoleRefs:              j.SpawnRoleRefs,
		SpawnNameTemplate:          j.SpawnNameTemplate,
		SpawnInstructionTemplate:   j.SpawnInstructionTemplate,
		SpawnConcurrencyPolicy:     j.SpawnConcurrencyPolicy,
		SpawnMaxLiveWorkers:        j.SpawnMaxLiveWorkers,
		SpawnWorkerDeadlineSeconds: j.SpawnWorkerDeadlineSeconds,
		Enabled:                    j.Enabled,
		RunImmediately:             j.RunImmediately,
		QueueWhenOffline:           j.QueueWhenOffline,
		OperatorAuthored:           j.OperatorAuthored,
		OwnerPeer:                  j.OwnerPeer,
		OwnerPeerAgent:             j.OwnerPeerAgent,
		DisabledReason:             j.DisabledReason,
		MadeBy:                     j.MadeBy.View(),
		LastRunStatus:              j.LastRunStatus,
	}
	// For a group-target job, resolve the group's display name so the
	// CLI and dashboard can render "group:<name>" without a second
	// fetch. Only group-kind jobs carry a name — a conv-target job
	// routed through a group leaves group_name empty so the discriminator
	// stays unambiguous.
	if j.IsGroupTarget() && j.GroupID > 0 {
		if g, err := db.GetAgentGroupByID(j.GroupID); err == nil && g != nil {
			out.GroupName = g.Name
		}
	}
	if !j.CreatedAt.IsZero() {
		out.CreatedAt = j.CreatedAt.Format(time.RFC3339)
	}
	if !j.LastRunAt.IsZero() {
		out.LastRunAt = j.LastRunAt.Format(time.RFC3339)
	}
	return out
}

func handleCron(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleCronList(w, r)
	case http.MethodPost:
		handleCronCreate(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "GET or POST")
	}
}

func handleCronByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/cron/")
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" {
		writeError(w, http.StatusNotFound, "not_found", "expected /v1/cron/{id}")
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "id must be an integer")
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "logs":
			if r.Method != http.MethodGet {
				writeError(w, http.StatusMethodNotAllowed, "method", "GET")
				return
			}
			handleCronLogs(w, r, id)
		case "enable":
			handleCronSetEnabled(w, r, id, true)
		case "disable":
			handleCronSetEnabled(w, r, id, false)
		case "run-now":
			handleCronRunNow(w, r, id)
		case "":
			writeError(w, http.StatusMethodNotAllowed, "method", "DELETE")
		default:
			writeError(w, http.StatusNotFound, "not_found", "unknown /v1/cron/{id}/"+parts[1])
		}
		return
	}
	switch r.Method {
	case http.MethodDelete:
		handleCronDelete(w, r, id)
	case http.MethodPatch:
		handleCronPatch(w, r, id)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "DELETE or PATCH")
	}
}

func handleCronSetEnabled(w http.ResponseWriter, r *http.Request, id int64, enabled bool) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST")
		return
	}
	withStartCheck(w, r, func(r *http.Request) *unstartableSave { return setCronEnabled(w, r, id, enabled) })
}

// setCronEnabled does what handleCronSetEnabled is asked for, or gives back why the schedule
// that an agent switches on could not start.
func setCronEnabled(w http.ResponseWriter, r *http.Request, id int64, enabled bool) (refused *unstartableSave) {
	job, err := db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "lookup: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if _, ok := authCronJob(w, r, job); !ok {
		return
	}
	authRequest := nonInteractiveCronAuthRequest(r)
	if cronBeforeAuthorityLockForTest != nil {
		operation := "disable"
		if enabled {
			operation = "enable"
		}
		cronBeforeAuthorityLockForTest(operation)
	}
	cronAuthorityMu.Lock()
	defer cronAuthorityMu.Unlock()
	job, err = db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "refresh before update: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if _, ok := authCronJob(w, authRequest, job); !ok {
		return
	}
	var warnings []string
	if enabled && !job.Enabled {
		var ok bool
		if warnings, refused, ok = checkCronStart(w, r, job, cronJobOwnerConv(job)); !ok || refused != nil {
			return refused
		}
	}
	if err := db.SetAgentCronJobEnabledBy(id, enabled, changeByOf(r)); err != nil {
		writeCronMutationError(w, "update", err)
		return
	}
	if len(warnings) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"warnings": warnings})
		return
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// cronJobOwnerConv is the conversation of the agent that a schedule belongs to, "" for the
// operator's.
func cronJobOwnerConv(job *db.AgentCronJob) string {
	if job.OperatorAuthored {
		return ""
	}
	if conv, _ := db.CurrentConvForAgent(job.OwnerAgent); conv != "" {
		return conv
	}
	return job.OwnerConv
}

// writeCronMutationError keeps retired-owner denials stable across the CLI and
// dashboard twins. The wire deliberately reports only the authority state of
// the cron job, never the owner's identity or retirement metadata.
func writeCronMutationError(w http.ResponseWriter, operation string, err error) {
	if writePeerTrustError(w, err) {
		return
	}
	if errors.Is(err, db.ErrAgentCronOwnerRetired) {
		writeError(w, http.StatusConflict, "not_runnable",
			"cron job owner is retired; the requested action was not applied")
		return
	}
	writeError(w, http.StatusInternalServerError, "io", operation+": "+err.Error())
}

func handleCronRunNow(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST")
		return
	}
	job, err := db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "lookup: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if _, ok := authCronJob(w, r, job); !ok {
		return
	}
	authRequest := nonInteractiveCronAuthRequest(r)
	if cronBeforeAuthorityLockForTest != nil {
		cronBeforeAuthorityLockForTest("run-now")
	}
	cronAuthorityMu.Lock()
	defer cronAuthorityMu.Unlock()
	// Refresh and re-authorize under the scheduler lock so a cached due
	// candidate, a concurrent retarget, and this manual fire agree on both the
	// latest authority boundary and cadence anchor.
	job, err = db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "refresh before fire: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if _, ok := authCronJob(w, authRequest, job); !ok {
		return
	}
	job, err = db.GetLiveOwnerAgentCronJob(id)
	if err != nil {
		writeCronMutationError(w, "refresh before fire", err)
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if by := changeByOf(r); job.DisabledReason == db.DisabledReasonTrustEnded && !by.Operator && !by.Full {
		writeCronMutationError(w, "fire", db.ErrTrustPause)
		return
	}
	status, err := fireCronJobAndRecord(job, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "stamp: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status})
}

type runJSON struct {
	ID          int64  `json:"id"`
	JobID       int64  `json:"job_id"`
	FiredAt     string `json:"fired_at"`
	Status      string `json:"status,omitempty"`
	ErrorMsg    string `json:"error_msg,omitempty"`
	WorkerID    int64  `json:"worker_id,omitempty"`
	WorkerAgent string `json:"worker_agent,omitempty"`
	// Draws are the wheel entries this firing drew, one per recipient.
	Draws []db.WheelDraw `json:"draws,omitempty"`
}

func handleCronLogs(w http.ResponseWriter, r *http.Request, id int64) {
	job, err := db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "lookup: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	// Read access: same visibility rules as ListCron (own / target /
	// group-owner). The human operator sees all; agents are scoped;
	// unidentified / unconfirmed callers are refused fail-closed.
	callerConv, isHuman, ok := authedCaller(w, r)
	if !ok {
		return
	}
	if !isHuman && !jobVisibleTo(job, callerConv) {
		writeError(w, http.StatusForbidden, "permission",
			"caller cannot view logs for this job (not the owner, target, or owner of a group containing the target)")
		return
	}
	limit := 25
	if s := r.URL.Query().Get("limit"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	runs, err := db.ListAgentCronRunsForJob(id, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "list runs: "+err.Error())
		return
	}
	draws := cronRunDraws(id, runs)
	out := make([]runJSON, 0, len(runs))
	for _, run := range runs {
		j := runJSON{
			ID:          run.ID,
			JobID:       run.JobID,
			Status:      run.Status,
			ErrorMsg:    run.ErrorMsg,
			WorkerID:    run.WorkerID,
			WorkerAgent: run.WorkerAgent,
			Draws:       draws[run.ID],
		}
		if !run.FiredAt.IsZero() {
			j.FiredAt = run.FiredAt.Format(time.RFC3339)
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func handleCronList(w http.ResponseWriter, r *http.Request) {
	callerConv, isHuman, ok := authedCaller(w, r)
	if !ok {
		return
	}
	all, err := db.ListAgentCronJobs()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "list jobs: "+err.Error())
		return
	}

	// The human operator sees everything; agents see jobs they own +
	// jobs targeting any conv in a group they own (manager pattern).
	visible := make([]jobJSON, 0, len(all))
	for _, j := range all {
		if isHuman || jobVisibleTo(j, callerConv) {
			visible = append(visible, toJobJSON(j))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": visible})
}

func jobVisibleTo(j *db.AgentCronJob, callerConv string) bool {
	if callerConv == "" {
		return false
	}
	// Owner/target are the conv-ids recorded when the job was created; the
	// caller is its live conv. Compare on the stable actor (JOH-323) so a
	// caller that reincarnated / ran /clear since scheduling still sees its
	// own job, and a job recorded against a past generation of the target is
	// still visible to that agent's current generation.
	if sameActor(j.OwnerConv, callerConv) {
		return true
	}
	if j.IsGroupTarget() {
		// Group-target job: visible to every member and owner of the
		// target group — the same set that may schedule or receive it.
		if m, err := db.FindMemberInGroup(j.GroupID, callerConv); err == nil && m != nil {
			return true
		}
		owner, err := db.IsAgentGroupOwner(j.GroupID, callerConv)
		return err == nil && owner
	}
	if sameActor(j.TargetConv, callerConv) {
		return true
	}
	return ownerOfGroupContaining(callerConv, j.TargetConv)
}

// parseCronSchedule reads a job's schedule: exactly one of a cron
// expression, validated through the same parser the scheduler fires with, or
// an interval of at least the scheduler tick.
func parseCronSchedule(cronExpr, interval string) (string, int64, error) {
	cronSpec := strings.TrimSpace(cronExpr)
	intervalSpec := strings.TrimSpace(interval)
	switch {
	case cronSpec != "" && intervalSpec != "":
		return "", 0, errors.New("interval and cron_expr are mutually exclusive — pick one schedule mode")
	case cronSpec != "":
		if err := cronexpr.Validate(cronSpec); err != nil {
			return "", 0, err
		}
		return cronSpec, 0, nil
	}
	d, err := time.ParseDuration(intervalSpec)
	if err != nil {
		return "", 0, errors.New("interval must be a Go duration like 10m / 1h / 30s; got: " + interval)
	}
	if d < 30*time.Second {
		return "", 0, errors.New("interval must be >= 30s (the scheduler tick interval)")
	}
	return "", int64(d.Seconds()), nil
}

func handleCronCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name                       string   `json:"name"`
		Target                     string   `json:"target"`
		Owner                      string   `json:"owner"`     // optional; humans may attribute the job to a specific conv (default: target)
		Interval                   string   `json:"interval"`  // e.g. "10m", "1h" — parsed via time.ParseDuration
		CronExpr                   string   `json:"cron_expr"` // alternative schedule: a cronexpr expression; mutually exclusive with interval
		Subject                    string   `json:"subject"`
		Body                       string   `json:"body"`
		BodyWheelID                string   `json:"body_wheel_id,omitempty"` // optional; draw the message from this wheel, body becomes a prefix
		Enabled                    *bool    `json:"enabled,omitempty"`       // optional; defaults to true
		RunImmediately             bool     `json:"run_immediately"`         // optional; defaults false
		QueueWhenOffline           bool     `json:"queue_when_offline"`      // optional; defaults false
		GroupID                    int64    `json:"group_id"`                // optional explicit override; auto-inferred from shared groups when 0
		Role                       string   `json:"role,omitempty"`          // optional role filter for a group target ("" / "all" = whole group)
		ActionKind                 string   `json:"action_kind,omitempty"`
		SpawnProfile               string   `json:"spawn_profile,omitempty"`
		SpawnRoles                 []string `json:"spawn_roles,omitempty"`
		SpawnNameTemplate          string   `json:"spawn_name_template,omitempty"`
		SpawnInstructionTemplate   string   `json:"spawn_instruction_template,omitempty"`
		SpawnConcurrencyPolicy     string   `json:"spawn_concurrency_policy,omitempty"`
		SpawnMaxLiveWorkers        int      `json:"spawn_max_live_workers,omitempty"`
		SpawnWorkerDeadlineSeconds int64    `json:"spawn_worker_deadline_seconds,omitempty"`
	}
	if r.ContentLength == 0 {
		writeError(w, http.StatusBadRequest, "invalid_arg", "missing request body")
		return
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	if body.Target == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "target is required")
		return
	}
	actionKind := strings.TrimSpace(body.ActionKind)
	if actionKind == "" {
		actionKind = db.CronActionMessage
	}
	if actionKind != db.CronActionMessage && actionKind != db.CronActionSpawn {
		writeError(w, http.StatusBadRequest, "invalid_arg", "action_kind must be message or spawn")
		return
	}
	body.BodyWheelID = strings.TrimSpace(body.BodyWheelID)
	if body.BodyWheelID != "" {
		if actionKind != db.CronActionMessage {
			writeError(w, http.StatusBadRequest, "invalid_arg", "body_wheel_id is only for message jobs")
			return
		}
		if _, ok := resolveCronWheel(w, r, body.BodyWheelID); !ok {
			return
		}
	}
	if actionKind == db.CronActionMessage && body.Body == "" && body.BodyWheelID == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "body is required (the message text the cron job sends)")
		return
	}
	if actionKind == db.CronActionSpawn {
		if strings.TrimSpace(body.SpawnProfile) == "" || strings.TrimSpace(body.SpawnInstructionTemplate) == "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "spawn_profile and spawn_instruction_template are required for spawn jobs")
			return
		}
		if len(body.SpawnInstructionTemplate) > db.TriggerTemplateMaxLen || len(body.SpawnNameTemplate) > db.TriggerNameMaxLen {
			writeError(w, http.StatusBadRequest, "invalid_arg", "spawn instruction or name template is too long")
			return
		}
		if body.SpawnWorkerDeadlineSeconds < 0 || body.SpawnWorkerDeadlineSeconds > db.TriggerMaxDelaySeconds {
			writeError(w, http.StatusBadRequest, "invalid_arg", "spawn_worker_deadline_seconds is out of range")
			return
		}
		if body.SpawnMaxLiveWorkers < 0 {
			writeError(w, http.StatusBadRequest, "invalid_arg", "spawn_max_live_workers must be positive")
			return
		}
		if body.SpawnMaxLiveWorkers == 0 {
			body.SpawnMaxLiveWorkers = 1
		}
		policy := strings.TrimSpace(body.SpawnConcurrencyPolicy)
		if policy == "" {
			policy = db.CronConcurrencyForbid
		}
		switch strings.ToLower(policy) {
		case "forbid":
			policy = db.CronConcurrencyForbid
		case "replace":
			policy = db.CronConcurrencyReplace
		case "allow":
			policy = db.CronConcurrencyAllow
		default:
			writeError(w, http.StatusBadRequest, "invalid_arg", "spawn_concurrency_policy must be Forbid, Replace, or Allow")
			return
		}
		body.SpawnConcurrencyPolicy = policy
	}
	if err := validateCronName(body.Name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	cronSpec, intervalSeconds, err := parseCronSchedule(body.CronExpr, body.Interval)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}

	targetSelector, ok := expandCronSelfSelector(w, r, body.Target)
	if !ok {
		return
	}
	ct, err := resolveCronTarget(targetSelector)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "resolve target: "+err.Error())
		return
	}
	// A role filter only makes sense for a group target (it narrows the
	// fan-out); reject it on a single-conv target rather than silently ignore.
	if strings.TrimSpace(body.Role) != "" && ct.Kind != db.CronTargetGroup {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			"role is only valid for a group: target (it filters group members)")
		return
	}
	if actionKind == db.CronActionSpawn && ct.Kind != db.CronTargetGroup {
		writeError(w, http.StatusBadRequest, "invalid_arg", "spawn jobs require --target group:NAME")
		return
	}
	// For a conv target, an explicit nonzero raw group_id is a second,
	// authority-bearing routing destination: every delivered message is stamped
	// onto that group's channel. Resolve and gate it before target authorization
	// so a missing/foreign/archived route cannot use --ask-human on the current
	// target to create a popup, approval audit, or existence/timing oracle.
	var explicitRoutingGroup *db.AgentGroup
	if ct.Kind == db.CronTargetConv && body.GroupID != 0 {
		g, err := resolveCronRoutingGroupByID(body.GroupID)
		if err != nil {
			writeCronProposedRoutingGroupResolutionError(w, r, err)
			return
		}
		if !authCronProposedTarget(w, nonInteractiveCronAuthRequest(r), cronTarget{
			Kind: db.CronTargetGroup, Group: g,
		}) {
			return
		}
		explicitRoutingGroup = g
	}

	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	if body.RunImmediately && !enabled {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			"run_immediately requires enabled=true so the requested first run is not contradictory")
		return
	}
	job := &db.AgentCronJob{
		By:                         changeByOf(r),
		Name:                       body.Name,
		IntervalSeconds:            intervalSeconds,
		CronExpr:                   cronSpec,
		Subject:                    body.Subject,
		Body:                       body.Body,
		BodyWheelID:                body.BodyWheelID,
		Enabled:                    enabled,
		RunImmediately:             body.RunImmediately,
		QueueWhenOffline:           body.QueueWhenOffline,
		ActionKind:                 actionKind,
		SpawnProfile:               strings.TrimSpace(body.SpawnProfile),
		SpawnRoleRefs:              body.SpawnRoles,
		SpawnNameTemplate:          body.SpawnNameTemplate,
		SpawnInstructionTemplate:   body.SpawnInstructionTemplate,
		SpawnConcurrencyPolicy:     body.SpawnConcurrencyPolicy,
		SpawnMaxLiveWorkers:        body.SpawnMaxLiveWorkers,
		SpawnWorkerDeadlineSeconds: body.SpawnWorkerDeadlineSeconds,
	}
	var createWarnings []string
	var createCaller string

	if ct.Kind == db.CronTargetGroup {
		// Group-target job: the scheduler fans the body out to the
		// group's live membership at fire time. Auth mirrors a `group:`
		// multicast — the caller must be a member or owner of the
		// target group.
		caller, ok := authCronWriteGroup(w, r, ct.Group.ID)
		if !ok {
			return
		}
		job.TargetKind = db.CronTargetGroup
		job.GroupID = ct.Group.ID
		// Role filter (JOH-244): a group-target job may narrow to matching
		// members, resolved against the live roster at fire time. "" or "all"
		// (case-insensitive) = whole group; normalized to "" so the fan-out's
		// empty-filter path handles it.
		role := strings.TrimSpace(body.Role)
		if strings.EqualFold(role, "all") {
			role = ""
		}
		job.TargetRole = role
		// OwnerConv is the message sender at fire time. An agent caller
		// owns the job it scheduled; a human caller may attribute it to
		// a specific conv via `owner`, else it stays "" — the dashboard
		// human, no agent owner. target_conv is unused for group jobs;
		// body.GroupID (the conv-routing override) is irrelevant here.
		job.OwnerConv = caller
		if caller == "" && strings.TrimSpace(body.Owner) != "" {
			ownerSelector, ok := expandCronSelfSelector(w, r, body.Owner)
			if !ok {
				return
			}
			ownerConv, ok := resolveCronOwner(w, ownerSelector)
			if !ok {
				return
			}
			job.OwnerConv = ownerConv
		}
		// A human caller who attributed the job to no sender agent (empty
		// owner) fans out AS THE OPERATOR: mark it explicitly so fireCronGroupJob
		// tags every delivered row operator-authored. An agent caller always has
		// a non-empty owner here, so this can only ever mark a human-owned job.
		job.OperatorAuthored = job.OwnerConv == ""
	} else {
		targetConv := ct.Conv
		caller, ok := authCronWrite(w, r, targetConv)
		if !ok {
			return
		}
		createCaller = caller
		owner := caller
		if owner == "" {
			// Human caller — record the target as owner so the job is
			// self-managed by the target if the human goes away.
			// Reasonable default; humans can override via `owner`.
			owner = targetConv
			if strings.TrimSpace(body.Owner) != "" {
				ownerSelector, ok := expandCronSelfSelector(w, r, body.Owner)
				if !ok {
					return
				}
				ownerConv, ok := resolveCronOwner(w, ownerSelector)
				if !ok {
					return
				}
				owner = ownerConv
			}
		}
		// Group routing: pick the first shared group between owner and
		// target if the caller didn't override. Falls through to solo
		// (group_id=0) when there's no shared group — the scheduler then
		// direct mailbox delivery.
		groupID := body.GroupID
		if explicitRoutingGroup != nil {
			groupID = explicitRoutingGroup.ID
		}
		if groupID == 0 && owner != targetConv {
			shared, _ := db.SharedGroupsForConvs(owner, targetConv)
			if len(shared) > 0 {
				groupID = shared[0].ID
			}
		}
		job.TargetKind = db.CronTargetConv
		job.TargetConv = targetConv
		job.GroupID = groupID
		job.OwnerConv = owner
	}
	if actionKind == db.CronActionSpawn {
		profile, err := db.ResolveSpawnProfile(job.SpawnProfile)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", "resolve spawn profile: "+err.Error())
			return
		}
		if profile == nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("spawn profile %q does not exist", job.SpawnProfile))
			return
		}
		job.SpawnProfile = profile.Name
		warnings, refused, ok := checkCronStart(w, r, job, job.OwnerConv)
		if !ok {
			return
		}
		if refused != nil {
			if _, ok := asksToSaveUnstartable(w, r, refused.unstartable, refused.what); !ok {
				return
			}
			warnings = []string{refused.approvedWarning()}
		}
		createWarnings = append(createWarnings, warnings...)
	}

	if refusal, err := cronWheelOwnerRefusal(job); err != nil {
		writeError(w, http.StatusInternalServerError, "io", "wheel lookup: "+err.Error())
		return
	} else if refusal != "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", refusal)
		return
	}
	if job.RunImmediately || explicitRoutingGroup != nil {
		if cronBeforeAuthorityLockForTest != nil {
			operation := "create-routing"
			if job.RunImmediately {
				operation = "create-immediate"
			}
			cronBeforeAuthorityLockForTest(operation)
		}
		cronAuthorityMu.Lock()
		defer cronAuthorityMu.Unlock()
	}
	var id int64
	if explicitRoutingGroup != nil {
		id, err = db.InsertAgentCronJobWithRoutingAuthority(job, createCaller)
	} else {
		id, err = db.InsertAgentCronJob(job)
	}
	if err != nil {
		if explicitRoutingGroup != nil && writeCronRoutingGroupInsertError(w, r, job.GroupID, err) {
			return
		}
		writeCronMutationError(w, "insert", err)
		return
	}
	row, _ := db.GetAgentCronJob(id)
	if row == nil {
		writeJSON(w, http.StatusOK, map[string]any{"id": id})
		return
	}
	if row.RunImmediately {
		_, fireErr := fireCronJobAndRecord(row, time.Now())
		if fireErr != nil {
			writeError(w, http.StatusInternalServerError, "io", "immediate fire: "+fireErr.Error())
			return
		}
		row, _ = db.GetAgentCronJob(id)
	}
	out := toJobJSON(row)
	out.Warnings = createWarnings
	writeJSON(w, http.StatusOK, out)
}

// resolveCronTarget turns a cron `target` selector into a concrete
// target. A "group:" prefix — the multicast grammar shared with
// `tclaude agent message` — resolves to a group; anything else resolves
// to a single conv via agentwire.ResolveSelector.
func resolveCronTarget(selector string) (cronTarget, error) {
	if strings.HasPrefix(selector, multicastPrefix) {
		token := strings.TrimPrefix(selector, multicastPrefix)
		g, err := resolveGroupToken(token)
		if err != nil {
			return cronTarget{}, err
		}
		return cronTarget{Kind: db.CronTargetGroup, Group: g}, nil
	}
	res, _, err := agentwire.ResolveSelector(selector)
	if err != nil {
		return cronTarget{}, err
	}
	return cronTarget{Kind: db.CronTargetConv, Agent: res.AgentID, Conv: res.ConvID}, nil
}

// cronTarget is the resolved target of a cron `target` selector —
// either a single conv or a whole group.
type cronTarget struct {
	Kind  string         // db.CronTargetConv | db.CronTargetGroup
	Agent string         // stable actor key when Kind == db.CronTargetConv
	Conv  string         // set when Kind == db.CronTargetConv
	Group *db.AgentGroup // set when Kind == db.CronTargetGroup
}

// resolveGroupToken resolves the token after a "group:" prefix to a
// concrete group: by name first, then — for an all-digit token with no
// name match — by numeric id. The non-HTTP, error-returning twin of
// resolveMulticastGroup; the cron create/patch paths need a group
// without resolveMulticastGroup's response-writing and own-group
// ("group:" with an empty token) behaviour. A cron job is recurring and
// has no sender at fire time, so an empty token has no well-defined
// "own group" and is rejected here.
func resolveGroupToken(token string) (*db.AgentGroup, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New(
			"a group: cron target needs a group name or id, e.g. group:my-team")
	}
	g, err := db.GetAgentGroupByName(token)
	if err != nil {
		return nil, err
	}
	if g != nil {
		return g, nil
	}
	// No name match — fall back to a numeric group id, all-digits only
	// (the documented grammar excludes signed forms like "+7").
	allDigits := true
	for _, r := range token {
		if r < '0' || r > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		if id, perr := strconv.ParseInt(token, 10, 64); perr == nil {
			g, err = db.GetAgentGroupByID(id)
			if err != nil {
				return nil, err
			}
			if g != nil {
				return g, nil
			}
		}
	}
	return nil, fmt.Errorf("no group named or numbered %q", token)
}

// expandCronSelfSelector expands the relative "." / "-" selectors — which
// mean "the conversation invoking this command" — from the AUTHENTICATED
// PEER. The selector travels from the CLI to the shared daemon, so letting
// agentwire.ResolveSelector see "." / "-" here would inspect the daemon's own
// process identity (or an ambient TCLAUDE_SESSION_ID) and answer for the
// wrong conversation — the exact leak behind a cron `--target .` /
// `--owner .` mis-resolving under an agent-run environment. Non-relative
// selectors (including a "group:" multicast token) pass through untouched.
// A relative selector with no resolvable peer conv (a human, or an
// unidentified caller) writes the error and returns ok=false. This mirrors
// the peer-substitution the permissions endpoint already performs.
func expandCronSelfSelector(w http.ResponseWriter, r *http.Request, selector string) (string, bool) {
	if selector != "." && selector != "-" {
		return selector, true
	}
	callerConv, isHuman, ok := authedCaller(w, r)
	if !ok {
		return "", false // authedCaller already wrote the refusal
	}
	if isHuman || callerConv == "" {
		writeError(w, http.StatusNotFound, "not_found",
			fmt.Sprintf("%q means the calling conversation; this invocation has none — pass an explicit conv selector", selector))
		return "", false
	}
	return callerConv, true
}

// resolveCronOwner resolves a human-supplied `owner` selector to a conv
// id. On a resolution failure the 404 response is already written and
// ok is false.
func resolveCronOwner(w http.ResponseWriter, selector string) (string, bool) {
	res, _, err := agentwire.ResolveSelector(selector)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "resolve owner: "+err.Error())
		return "", false
	}
	return res.ConvID, true
}

// validateCronName enforces the spec's name charset: alphanumeric +
// '-' / '_'. Empty is allowed (name is optional). Stricter than the
// group name validator on purpose — cron-job names appear in subject
// prefixes ("[cron:<name>] ..."), in dashboard table rows, and in the
// `cron logs` output, so the conservative shape avoids quoting +
// rendering surprises across those surfaces.
func validateCronName(name string) error {
	if name == "" {
		return nil
	}
	for _, r := range name {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlnum && r != '-' && r != '_' {
			return errors.New("name may contain only alphanumeric, '-', or '_'")
		}
	}
	return nil
}

func applyCronPatch(job *db.AgentCronJob, patch db.UpdateCronPatch) *db.AgentCronJob {
	proposed := *job
	proposed.SpawnRoleRefs = append([]string(nil), job.SpawnRoleRefs...)
	if patch.Name != nil {
		proposed.Name = *patch.Name
	}
	if patch.TargetKind != nil {
		proposed.TargetKind = *patch.TargetKind
	}
	if patch.GroupID != nil {
		proposed.GroupID = *patch.GroupID
	}
	if patch.TargetRole != nil {
		proposed.TargetRole = *patch.TargetRole
	}
	if patch.IntervalSeconds != nil {
		proposed.IntervalSeconds = *patch.IntervalSeconds
	}
	if patch.CronExpr != nil {
		proposed.CronExpr = *patch.CronExpr
	}
	if patch.Subject != nil {
		proposed.Subject = *patch.Subject
	}
	if patch.Body != nil {
		proposed.Body = *patch.Body
	}
	if patch.BodyWheelID != nil {
		proposed.BodyWheelID = *patch.BodyWheelID
	}
	if patch.Enabled != nil {
		proposed.Enabled = *patch.Enabled
	}
	if patch.RunImmediately != nil {
		proposed.RunImmediately = *patch.RunImmediately
	}
	if patch.QueueWhenOffline != nil {
		proposed.QueueWhenOffline = *patch.QueueWhenOffline
	}
	if patch.ActionKind != nil {
		proposed.ActionKind = *patch.ActionKind
	}
	if patch.SpawnProfile != nil {
		proposed.SpawnProfile = *patch.SpawnProfile
	}
	if patch.SpawnRoleRefs != nil {
		proposed.SpawnRoleRefs = append([]string(nil), (*patch.SpawnRoleRefs)...)
	}
	if patch.SpawnNameTemplate != nil {
		proposed.SpawnNameTemplate = *patch.SpawnNameTemplate
	}
	if patch.SpawnInstructionTemplate != nil {
		proposed.SpawnInstructionTemplate = *patch.SpawnInstructionTemplate
	}
	if patch.SpawnConcurrencyPolicy != nil {
		proposed.SpawnConcurrencyPolicy = *patch.SpawnConcurrencyPolicy
	}
	if patch.SpawnMaxLiveWorkers != nil {
		proposed.SpawnMaxLiveWorkers = *patch.SpawnMaxLiveWorkers
	}
	if patch.SpawnWorkerDeadlineSeconds != nil {
		proposed.SpawnWorkerDeadlineSeconds = *patch.SpawnWorkerDeadlineSeconds
	}
	return &proposed
}

func validateProposedCronJob(job *db.AgentCronJob) error {
	if err := validateCronName(job.Name); err != nil {
		return err
	}
	if (job.IntervalSeconds > 0) == (strings.TrimSpace(job.CronExpr) != "") {
		return errors.New("job must have exactly one schedule mode")
	}
	if job.IntervalSeconds > 0 && job.IntervalSeconds < 30 {
		return errors.New("interval must be >= 30s (the scheduler tick interval)")
	}
	if job.CronExpr != "" {
		if err := cronexpr.Validate(job.CronExpr); err != nil {
			return err
		}
	}
	if job.RunImmediately && !job.Enabled {
		return errors.New("run_immediately requires enabled=true so the requested run is not contradictory")
	}
	if strings.TrimSpace(job.TargetRole) != "" && !job.IsGroupTarget() {
		return errors.New("role is only valid for a group target (it filters group members)")
	}
	switch job.ActionKind {
	case db.CronActionMessage:
		if job.Body == "" && job.BodyWheelID == "" {
			return errors.New("body is required (the message text the cron job sends)")
		}
	case db.CronActionSpawn:
		if job.BodyWheelID != "" {
			return errors.New("body_wheel_id is only for message jobs")
		}
		if !job.IsGroupTarget() || job.GroupID <= 0 {
			return errors.New("spawn jobs require a group target")
		}
		if strings.TrimSpace(job.SpawnProfile) == "" || strings.TrimSpace(job.SpawnInstructionTemplate) == "" {
			return errors.New("spawn_profile and spawn_instruction_template are required for spawn jobs")
		}
		if len(job.SpawnInstructionTemplate) > db.TriggerTemplateMaxLen || len(job.SpawnNameTemplate) > db.TriggerNameMaxLen {
			return errors.New("spawn instruction or name template is too long")
		}
		if job.SpawnWorkerDeadlineSeconds < 0 || job.SpawnWorkerDeadlineSeconds > db.TriggerMaxDelaySeconds {
			return errors.New("spawn_worker_deadline_seconds is out of range")
		}
		if job.SpawnMaxLiveWorkers <= 0 {
			return errors.New("spawn_max_live_workers must be positive")
		}
		switch job.SpawnConcurrencyPolicy {
		case db.CronConcurrencyForbid, db.CronConcurrencyReplace, db.CronConcurrencyAllow:
		default:
			return errors.New("spawn_concurrency_policy must be Forbid, Replace, or Allow")
		}
	default:
		return errors.New("action_kind must be message or spawn")
	}
	return nil
}

// handleCronPatch applies a partial update to one job. Validation
// mirrors handleCronCreate; only fields explicitly present in the
// JSON body are touched. A run_immediately false→true transition triggers one
// fire and stamps last_run_at; true→true and true→false do not fire.
func handleCronPatch(w http.ResponseWriter, r *http.Request, id int64) {
	withStartCheck(w, r, func(r *http.Request) *unstartableSave { return patchCronJob(w, r, id) })
}

// patchCronJob does what handleCronPatch is asked for, or gives back why the schedule could not
// start as an agent changes it.
func patchCronJob(w http.ResponseWriter, r *http.Request, id int64) (refused *unstartableSave) {
	var warnings []string
	job, err := db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "lookup: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if _, ok := authCronJob(w, r, job); !ok {
		return
	}
	decoded, ok := decodeCronPatchBody(w, r)
	if !ok {
		return
	}
	patch := decoded.patch
	if patch.BodyWheelID != nil {
		wheelID := strings.TrimSpace(*patch.BodyWheelID)
		patch.BodyWheelID = &wheelID
		if wheelID != "" && wheelID != job.BodyWheelID {
			if _, ok := resolveCronWheel(w, r, wheelID); !ok {
				return
			}
		}
	}
	// Resolve user-facing selectors before taking cronAuthorityMu: the normal
	// resolver may refresh the conversation index from project files. Errors are
	// deliberately held until after the common locked boundary so an agent
	// cannot distinguish a missing selector from an existing unauthorized one
	// by whether the response waited behind scheduler/mutation contention.
	var targetResolveErr error
	if decoded.targetSelector != nil {
		targetSelector, ok := expandCronSelfSelector(w, r, *decoded.targetSelector)
		if !ok {
			return
		}
		ct, err := resolveCronTarget(targetSelector)
		if err != nil {
			targetResolveErr = err
		} else {
			if ct.Kind == db.CronTargetGroup {
				kind := db.CronTargetGroup
				gid := ct.Group.ID
				empty := ""
				patch.TargetKind = &kind
				patch.GroupID = &gid
				patch.TargetConv = &empty
			} else {
				kind := db.CronTargetConv
				patch.TargetKind = &kind
				patch.TargetConv = &ct.Conv
			}
			decoded.target = &ct
		}
	}
	var resolvedOwner cronActor
	var ownerResolveErr error
	if decoded.owner != nil {
		ownerSelector, ok := expandCronSelfSelector(w, r, *decoded.owner)
		if !ok {
			return
		}
		resolveOwner := agentwire.ResolveSelectorCached
		if classify(peerFromContext(r.Context())) == classHuman {
			// The operator is entitled to discovery and precise diagnostics;
			// retain the compatibility refresh for a newly indexed conversation.
			resolveOwner = agentwire.ResolveSelector
		}
		res, _, err := resolveOwner(ownerSelector)
		if err != nil {
			ownerResolveErr = err
		} else {
			resolvedOwner = cronActor{Agent: res.AgentID, Conv: res.ConvID}
		}
	}
	authRequest := nonInteractiveCronAuthRequest(r)
	// Serialize every real mutation with scheduled delivery and retirement.
	// Re-read after taking the lock so two concurrent false→true PATCHes cannot
	// both observe false, and so a retired owner can never race a body/schedule
	// edit into a misleading success response.
	if !patch.Empty() || decoded.targetSelector != nil || decoded.owner != nil {
		if cronBeforeAuthorityLockForTest != nil {
			cronBeforeAuthorityLockForTest("patch")
		}
		cronAuthorityMu.Lock()
		defer cronAuthorityMu.Unlock()
		job, err = db.GetAgentCronJob(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", "refresh before update: "+err.Error())
			return
		}
		if job == nil {
			writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
			return
		}
		// The pre-decode gate above prevents an unauthorized caller from using
		// PATCH validation as a read oracle. Re-authorize the refreshed row while
		// holding the cron authority lock so a concurrent retarget cannot swap the
		// mutation boundary between that gate and persistence. A prior approval is
		// carried in the request context, but this recheck must never open a new
		// popup while the global lock is held.
		if _, ok := authCronJob(w, authRequest, job); !ok {
			return
		}
		if job.IsPeerOwned() && !peerOwnedCronPatchAllowed(patch, decoded) {
			writeError(w, http.StatusConflict, "peer_owned",
				"a linked peer's job: this node may change its schedule, enable, disable or delete it, never its content, target, owner or action")
			return
		}
		if targetResolveErr != nil {
			writeCronProposedTargetResolutionError(w, r, targetResolveErr)
			return
		}
		proposed, changed, err := proposedCronPatchTarget(job, decoded)
		if err != nil {
			writeCronProposedTargetResolutionError(w, r, err)
			return
		}
		if changed && !authCronProposedTarget(w, authRequest, proposed) {
			return
		}
		routingGroup, changed, err := proposedCronPatchRoutingGroup(job, decoded)
		if err != nil {
			writeCronProposedRoutingGroupResolutionError(w, r, err)
			return
		}
		if changed && !authCronProposedTarget(w, authRequest, routingGroup) {
			return
		}
		if decoded.owner != nil {
			if ownerResolveErr != nil {
				writeCronProposedOwnerResolutionError(w, r, ownerResolveErr)
				return
			}
			if !cronOwnerMatchesJob(resolvedOwner, job) {
				if !authCronProposedOwner(w, authRequest, resolvedOwner) {
					return
				}
				patch.OwnerConv = &resolvedOwner.Conv
				// Keep operator attribution in lockstep with the owner: an
				// empty replacement owner fires as the operator, a real sender
				// agent does not. In practice only a group job reaches this with
				// an empty owner — a conv job's owner can never resolve to ""
				// (agentwire.ResolveSelector rejects an empty selector), so a conv
				// job stays operator_authored=false and its fire path (which does
				// pass the flag through) simply never delivers as the operator.
				operatorAuthored := strings.TrimSpace(resolvedOwner.Conv) == ""
				patch.OperatorAuthored = &operatorAuthored
			}
		}
		switchingIntoSpawn := job.ActionKind != db.CronActionSpawn && patch.ActionKind != nil && *patch.ActionKind == db.CronActionSpawn
		if switchingIntoSpawn {
			if patch.SpawnConcurrencyPolicy == nil {
				policy := db.CronConcurrencyForbid
				patch.SpawnConcurrencyPolicy = &policy
			}
			if patch.SpawnMaxLiveWorkers == nil {
				maxLive := 1
				patch.SpawnMaxLiveWorkers = &maxLive
			}
			if patch.SpawnWorkerDeadlineSeconds == nil {
				deadline := int64(0)
				patch.SpawnWorkerDeadlineSeconds = &deadline
			}
		}
		proposedJob := applyCronPatch(job, patch)
		if proposedJob.ActionKind == db.CronActionSpawn {
			profile, err := db.ResolveSpawnProfile(proposedJob.SpawnProfile)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "io", "resolve spawn profile: "+err.Error())
				return
			}
			if profile == nil {
				writeError(w, http.StatusBadRequest, "invalid_arg",
					fmt.Sprintf("spawn profile %q does not exist", proposedJob.SpawnProfile))
				return
			}
			proposedJob.SpawnProfile = profile.Name
			patch.SpawnProfile = &profile.Name
		}
		if caller := cronPatchTakesOver(r, job, proposedJob); caller != "" {
			operatorAuthored := false
			patch.OwnerConv, patch.OperatorAuthored = &caller, &operatorAuthored
			proposedJob = applyCronPatch(job, patch)
		}
		patch.By, patch.Changes = changeByOf(r), !cronDoesSame(job, proposedJob)
		if err := validateProposedCronJob(proposedJob); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		if refusal, err := cronWheelOwnerRefusal(proposedJob); err != nil {
			writeError(w, http.StatusInternalServerError, "io", "wheel lookup: "+err.Error())
			return
		} else if refusal != "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", refusal)
			return
		}
		// When it runs, its name and switching it off need no check.
		if patch.Changes || patch.OwnerConv != nil || proposedJob.Enabled && !job.Enabled {
			ownerConv := cronJobOwnerConv(job)
			if patch.OwnerConv != nil {
				ownerConv = *patch.OwnerConv
			}
			var ok bool
			if warnings, refused, ok = checkCronStart(w, r, proposedJob, ownerConv); !ok || refused != nil {
				return refused
			}
		}
	}
	triggerImmediate := patch.RunImmediately != nil && *patch.RunImmediately && !job.RunImmediately
	effectiveEnabled := job.Enabled
	if patch.Enabled != nil {
		effectiveEnabled = *patch.Enabled
	}
	if triggerImmediate && !effectiveEnabled {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			"run_immediately requires enabled=true so the requested run is not contradictory")
		return
	}
	n, err := db.UpdateAgentCronJobFields(id, patch)
	if err != nil {
		if decoded.owner != nil && patch.OwnerConv != nil &&
			classify(peerFromContext(r.Context())) != classHuman &&
			errors.Is(err, db.ErrAgentCronOwnerRetired) {
			writeError(w, http.StatusForbidden, "permission", cronProposedOwnerDeniedMessage)
			return
		}
		writeCronMutationError(w, "update", err)
		return
	}
	// Setting an expression re-anchors the schedule at "now" (keeping the
	// last-run status pill): the due check fires an expr job when its next
	// match after last_run_at (or created_at) has passed, so without the
	// re-anchor an edit at 14:00 to "0 9 * * *" would fire within one tick —
	// this morning's 9:00 already passed relative to the old anchor. Real
	// crond's semantics — an edited schedule evaluates forward from the
	// moment of the edit — are what a human expects. Interval edits keep
	// their long-standing behaviour (never bump last_run_at; one catch-up
	// fire after a long idle is semantically true for "every N").
	if n > 0 && !triggerImmediate && patch.CronExpr != nil && *patch.CronExpr != "" {
		if err := db.UpdateAgentCronJobLastRun(id, time.Now(), job.LastRunStatus); err != nil {
			writeError(w, http.StatusInternalServerError, "io", "re-anchor: "+err.Error())
			return
		}
	}
	if n == 0 {
		// Row vanished between Get and Update, or empty patch — both
		// are 200 OK with the current row, just like POST returns the
		// row after insert.
		row, _ := db.GetAgentCronJob(id)
		if row == nil {
			writeError(w, http.StatusNotFound, "not_found",
				"job "+strconv.FormatInt(id, 10)+" not found")
			return
		}
		writeJSON(w, http.StatusOK, toJobJSON(row))
		return
	}
	row, _ := db.GetAgentCronJob(id)
	if row == nil {
		writeJSON(w, http.StatusOK, map[string]any{"id": id})
		return
	}
	if triggerImmediate {
		if _, err := fireCronJobAndRecord(row, time.Now()); err != nil {
			writeError(w, http.StatusInternalServerError, "io", "immediate fire: "+err.Error())
			return
		}
		row, _ = db.GetAgentCronJob(id)
	}
	out := toJobJSON(row)
	out.Warnings = warnings
	writeJSON(w, http.StatusOK, out)
	return nil
}

// cronPatchTakesOver returns the agent that a job of the operator's belongs to from now on,
// "" when it stays whose it is. A job runs with the rights of who it belongs to, so an agent
// that changes what it does, without the operator's approval of that, does it in its own
// name. So it is with a job of another agent's that starts agents. When and whether it runs
// is no such change.
func cronPatchTakesOver(r *http.Request, job, proposed *db.AgentCronJob) string {
	p := peerFromContext(r.Context())
	if classify(p) != classAgent || operatorApprovedRequest(r, p.ConvID) {
		return ""
	}
	if proposed.OwnerConv != "" && (sameActor(proposed.OwnerConv, p.ConvID) || proposed.ActionKind != db.CronActionSpawn) {
		return ""
	}
	if cronDoesSame(job, proposed) {
		return ""
	}
	return p.ConvID
}

// cronDoesSame: both versions of a job do the same for the same agents. When and whether it runs
// is no part of that.
func cronDoesSame(a, b *db.AgentCronJob) bool {
	was, is := *a, *b
	for _, j := range []*db.AgentCronJob{&was, &is} {
		j.Name, j.Enabled, j.IntervalSeconds, j.CronExpr, j.QueueWhenOffline, j.RunImmediately = "", false, 0, "", false, false
		if len(j.SpawnRoleRefs) == 0 {
			j.SpawnRoleRefs = nil
		}
	}
	return reflect.DeepEqual(was, is)
}

// decodeCronPatchBody decodes the PATCH JSON into a typed db patch.
// Returns ok=false (and writes the error response) on bad input.
// Empty body / no recognised fields is allowed and produces an
// empty patch — handleCronPatch then no-ops cleanly.
type decodedCronPatch struct {
	patch          db.UpdateCronPatch
	targetSelector *string
	target         *cronTarget
	owner          *string
}

// cronActor is a selector resolved to both forms of one actor identity. Agent
// is the canonical, rotation-immune key used for equality; Conv is the current
// generation passed to the existing authority and DB compatibility seams.
// Agent may be empty for a legacy, resolvable conversation that the cron DB
// layer will enroll atomically when the human or an authorized agent assigns
// it as owner.
type cronActor struct {
	Agent string
	Conv  string
}

func decodeCronPatchBody(w http.ResponseWriter, r *http.Request) (decodedCronPatch, bool) {
	var body struct {
		Name                       *string         `json:"name,omitempty"`
		Target                     *string         `json:"target,omitempty"`
		Owner                      *string         `json:"owner,omitempty"`
		Interval                   *string         `json:"interval,omitempty"`
		CronExpr                   *string         `json:"cron_expr,omitempty"`
		Subject                    *string         `json:"subject,omitempty"`
		Body                       *string         `json:"body,omitempty"`
		BodyWheelID                *string         `json:"body_wheel_id,omitempty"`
		Enabled                    *bool           `json:"enabled,omitempty"`
		RunImmediately             *bool           `json:"run_immediately,omitempty"`
		QueueWhenOffline           *bool           `json:"queue_when_offline,omitempty"`
		GroupID                    *int64          `json:"group_id,omitempty"`
		Role                       *string         `json:"role,omitempty"`
		ActionKind                 *string         `json:"action_kind,omitempty"`
		SpawnProfile               *string         `json:"spawn_profile,omitempty"`
		SpawnRoles                 json.RawMessage `json:"spawn_roles,omitempty"`
		SpawnNameTemplate          *string         `json:"spawn_name_template,omitempty"`
		SpawnInstructionTemplate   *string         `json:"spawn_instruction_template,omitempty"`
		SpawnConcurrencyPolicy     *string         `json:"spawn_concurrency_policy,omitempty"`
		SpawnMaxLiveWorkers        *int            `json:"spawn_max_live_workers,omitempty"`
		SpawnWorkerDeadlineSeconds *int64          `json:"spawn_worker_deadline_seconds,omitempty"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return decodedCronPatch{}, false
		}
	}
	patch := db.UpdateCronPatch{
		Name:                       body.Name,
		Subject:                    body.Subject,
		Body:                       body.Body,
		BodyWheelID:                body.BodyWheelID,
		Enabled:                    body.Enabled,
		RunImmediately:             body.RunImmediately,
		QueueWhenOffline:           body.QueueWhenOffline,
		GroupID:                    body.GroupID,
		ActionKind:                 body.ActionKind,
		SpawnProfile:               body.SpawnProfile,
		SpawnNameTemplate:          body.SpawnNameTemplate,
		SpawnInstructionTemplate:   body.SpawnInstructionTemplate,
		SpawnConcurrencyPolicy:     body.SpawnConcurrencyPolicy,
		SpawnMaxLiveWorkers:        body.SpawnMaxLiveWorkers,
		SpawnWorkerDeadlineSeconds: body.SpawnWorkerDeadlineSeconds,
	}
	if body.ActionKind != nil {
		kind := strings.TrimSpace(*body.ActionKind)
		patch.ActionKind = &kind
	}
	if body.SpawnProfile != nil {
		profile := strings.TrimSpace(*body.SpawnProfile)
		patch.SpawnProfile = &profile
	}
	if body.SpawnConcurrencyPolicy != nil {
		policy := strings.TrimSpace(*body.SpawnConcurrencyPolicy)
		switch strings.ToLower(policy) {
		case "forbid":
			policy = db.CronConcurrencyForbid
		case "replace":
			policy = db.CronConcurrencyReplace
		case "allow":
			policy = db.CronConcurrencyAllow
		}
		patch.SpawnConcurrencyPolicy = &policy
	}
	if len(body.SpawnRoles) > 0 {
		if strings.TrimSpace(string(body.SpawnRoles)) == "null" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "spawn_roles must be an array")
			return decodedCronPatch{}, false
		}
		var roles []string
		if err := json.Unmarshal(body.SpawnRoles, &roles); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "spawn_roles must be an array of strings")
			return decodedCronPatch{}, false
		}
		patch.SpawnRoleRefs = &roles
	}
	// Role filter (JOH-244): normalize "all" → "" (whole group) so the stored
	// value drives the fan-out's empty-filter path.
	if body.Role != nil {
		role := strings.TrimSpace(*body.Role)
		if strings.EqualFold(role, "all") {
			role = ""
		}
		patch.TargetRole = &role
	}
	if body.Name != nil {
		if err := validateCronName(*body.Name); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return decodedCronPatch{}, false
		}
	}
	// Schedule fields preserve the exactly-one-mode invariant without
	// reading the row: setting either mode also clears the other. A
	// non-empty cron_expr switches to expression mode (interval → 0); an
	// interval switches to interval mode (cron_expr → ""). The only legal
	// combination is interval + empty cron_expr (an explicit mode switch);
	// interval + non-empty cron_expr is ambiguous, and an empty cron_expr
	// alone would leave the job with no schedule at all.
	//
	// Presence-normalize first so the two mode-switch shapes are symmetric:
	// {cron_expr: "...", interval: ""} means the same as cron_expr alone,
	// mirroring the blessed {interval: "...", cron_expr: ""} form.
	if body.Interval != nil && strings.TrimSpace(*body.Interval) == "" &&
		body.CronExpr != nil && strings.TrimSpace(*body.CronExpr) != "" {
		body.Interval = nil
	}
	if body.CronExpr != nil {
		expr := strings.TrimSpace(*body.CronExpr)
		if expr != "" {
			if body.Interval != nil {
				writeError(w, http.StatusBadRequest, "invalid_arg",
					"interval and cron_expr are mutually exclusive — pick one schedule mode")
				return decodedCronPatch{}, false
			}
			if err := cronexpr.Validate(expr); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
				return decodedCronPatch{}, false
			}
			zero := int64(0)
			patch.CronExpr = &expr
			patch.IntervalSeconds = &zero
		} else if body.Interval == nil {
			writeError(w, http.StatusBadRequest, "invalid_arg",
				"clearing cron_expr requires an interval in the same patch (a job must keep a schedule)")
			return decodedCronPatch{}, false
		}
	}
	if body.Interval != nil {
		d, err := time.ParseDuration(strings.TrimSpace(*body.Interval))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg",
				"interval must be a Go duration like 10m / 1h / 30s; got: "+*body.Interval)
			return decodedCronPatch{}, false
		}
		if d < 30*time.Second {
			writeError(w, http.StatusBadRequest, "invalid_arg",
				"interval must be >= 30s (the scheduler tick interval)")
			return decodedCronPatch{}, false
		}
		secs := int64(d.Seconds())
		patch.IntervalSeconds = &secs
		empty := ""
		patch.CronExpr = &empty
	}
	return decodedCronPatch{patch: patch, targetSelector: body.Target, owner: body.Owner}, true
}

// proposedCronPatchTarget returns the canonical destination requested by a
// PATCH, and whether it differs from the refreshed stored destination. The
// explicit target selector is resolved before cronAuthorityMu and its outcome
// is withheld until the locked mutation boundary before this runs.
// A raw group_id is routing metadata for a conv job, but it is the destination
// itself for a group job, so that legacy wire shape must take the same gate.
func proposedCronPatchTarget(job *db.AgentCronJob, decoded decodedCronPatch) (cronTarget, bool, error) {
	if decoded.target != nil {
		return *decoded.target, !cronTargetMatchesJob(*decoded.target, job), nil
	}
	if !job.IsGroupTarget() || decoded.patch.GroupID == nil || *decoded.patch.GroupID == job.GroupID {
		return cronTarget{}, false, nil
	}
	g, err := db.GetAgentGroupByID(*decoded.patch.GroupID)
	if err != nil {
		return cronTarget{}, false, err
	}
	if g == nil {
		return cronTarget{}, false, fmt.Errorf("no group numbered %d", *decoded.patch.GroupID)
	}
	return cronTarget{Kind: db.CronTargetGroup, Group: g}, true, nil
}

// proposedCronPatchRoutingGroup returns the canonical group requested by an
// explicit raw group_id when the effective PATCH target is a single conv. For
// conv jobs group_id is authority-bearing routing metadata: it stamps the
// delivered message onto that group's channel even though it does not change
// the execution target itself.
//
// Keep this gate separate from proposedCronPatchTarget. A target selector may
// be canonically equivalent to the stored execution target while a sibling
// raw group_id still changes the routing destination. Conversely, an unchanged
// group_id must not start requiring fresh group authority merely because some
// unrelated field is edited.
func proposedCronPatchRoutingGroup(job *db.AgentCronJob, decoded decodedCronPatch) (cronTarget, bool, error) {
	groupID := decoded.patch.GroupID
	if groupID == nil || *groupID == 0 || *groupID == job.GroupID {
		return cronTarget{}, false, nil
	}
	targetKind := job.TargetKind
	if decoded.patch.TargetKind != nil {
		targetKind = *decoded.patch.TargetKind
	}
	if targetKind != db.CronTargetConv {
		return cronTarget{}, false, nil
	}
	g, err := resolveCronRoutingGroupByID(*groupID)
	if err != nil {
		return cronTarget{}, false, err
	}
	return cronTarget{Kind: db.CronTargetGroup, Group: g}, true, nil
}

func resolveCronRoutingGroupByID(groupID int64) (*db.AgentGroup, error) {
	g, err := db.GetAgentGroupByID(groupID)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, fmt.Errorf("no group numbered %d", groupID)
	}
	if g.IsArchived() {
		return nil, errGroupArchived
	}
	return g, nil
}

func cronTargetMatchesJob(target cronTarget, job *db.AgentCronJob) bool {
	if target.Kind == db.CronTargetGroup {
		return job.IsGroupTarget() && target.Group != nil && target.Group.ID == job.GroupID
	}
	if job.IsGroupTarget() {
		return false
	}
	if target.Agent != "" && job.TargetAgent != "" {
		return target.Agent == job.TargetAgent
	}
	return target.Conv == job.TargetConv || sameActor(target.Conv, job.TargetConv)
}

// cronOwnerMatchesJob compares the proposed owner at the canonical actor
// boundary. Dashboard edits send owner on every save, and callers may spell the
// same actor by title, current/old conv-id, or stable agent_id; none of those
// aliases should turn an unchanged attribution into a new authority check or
// redundant owner write.
func cronOwnerMatchesJob(owner cronActor, job *db.AgentCronJob) bool {
	if owner.Agent != "" && job.OwnerAgent != "" {
		return owner.Agent == job.OwnerAgent
	}
	return owner.Conv == job.OwnerConv || sameActor(owner.Conv, job.OwnerConv)
}

// cronAuthRecorder lets the proposed-target gate reuse the canonical auth
// functions without exposing their target-specific denial detail. The caller
// supplied a selector, but resolution may reveal a private canonical conv-id;
// only the stable status/code/message below crosses the wire on a 403. Internal
// failures retain their original response for diagnostics.
type cronAuthRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

const cronProposedTargetDeniedMessage = "caller is not authorized to schedule the proposed cron target"
const cronProposedOwnerDeniedMessage = "caller is not authorized to assign the proposed cron owner"

func (w *cronAuthRecorder) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *cronAuthRecorder) WriteHeader(status int) { w.status = status }

func (w *cronAuthRecorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}

func authCronProposedTarget(w http.ResponseWriter, r *http.Request, target cronTarget) bool {
	// A proposed retarget is intentionally non-interactive. Starting a
	// target-specific approval would distinguish an existing unauthorized
	// selector from an unresolved one through timing and durable pending/audit
	// state, and this gate runs under cronAuthorityMu where a 300s approval wait
	// would stop scheduler ticks, retirement ordering, and every cron mutation.
	// Static/default/sudo/ownership authority and already-bound approval proofs
	// still flow through the canonical gates; only a new popup is suppressed.
	rec := &cronAuthRecorder{}
	var ok bool
	if target.Kind == db.CronTargetGroup {
		_, ok = authCronWriteGroup(rec, r, target.Group.ID)
	} else {
		_, ok = authCronWrite(rec, r, target.Conv)
	}
	if ok {
		return true
	}
	if rec.status == http.StatusForbidden {
		writeError(w, http.StatusForbidden, "permission", cronProposedTargetDeniedMessage)
		return false
	}
	for key, values := range rec.Header() {
		w.Header()[key] = append([]string(nil), values...)
	}
	status := rec.status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	w.WriteHeader(status)
	_, _ = w.Write(rec.body.Bytes())
	return false
}

// authCronProposedOwner applies the existing scheduling authority contract to
// a changed sender-attribution actor. That is the canonical owner policy: self
// requires self.schedule; another actor requires agent.schedule or ownership
// of a group containing that actor; an explicit deny suppresses structural
// ownership. Like proposed-target authorization, this path is non-interactive
// because it runs under cronAuthorityMu and owner existence must not be exposed
// through popup timing or durable approval state.
func authCronProposedOwner(w http.ResponseWriter, r *http.Request, owner cronActor) bool {
	// Retirement uses cronAuthorityMu too, so this classification and the later
	// DB mutation share one refreshed authority boundary. A direct DB retirement
	// racing after this check is still rejected transactionally by the cron DB
	// layer and translated to the same agent-facing denial in handleCronPatch.
	if owner.Agent != "" && classify(peerFromContext(r.Context())) != classHuman {
		state, err := db.AgentState(owner.Conv)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", "resolve owner state: "+err.Error())
			return false
		}
		if state == db.AgentStateRetired {
			writeError(w, http.StatusForbidden, "permission", cronProposedOwnerDeniedMessage)
			return false
		}
	}
	rec := &cronAuthRecorder{}
	_, ok := authCronWrite(rec, r, owner.Conv)
	if ok {
		return true
	}
	if rec.status == http.StatusForbidden {
		writeError(w, http.StatusForbidden, "permission", cronProposedOwnerDeniedMessage)
		return false
	}
	for key, values := range rec.Header() {
		w.Header()[key] = append([]string(nil), values...)
	}
	status := rec.status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	w.WriteHeader(status)
	_, _ = w.Write(rec.body.Bytes())
	return false
}

func nonInteractiveCronAuthRequest(r *http.Request) *http.Request {
	authRequest := r.Clone(r.Context())
	authRequest.Header = r.Header.Clone()
	authRequest.Header.Del("X-Tclaude-Ask-Human")
	return withPermissionDefaults(authRequest, PermSelfSchedule, PermAgentSchedule)
}

// writeCronProposedTargetResolutionError keeps target existence out of the
// agent-facing PATCH contract. An agent already authorized for the stored job
// must not be able to distinguish an unresolved selector from an existing but
// unauthorized destination. The human/operator remains entitled to precise
// not-found diagnostics so administrative correction stays usable.
func writeCronProposedTargetResolutionError(w http.ResponseWriter, r *http.Request, err error) {
	if classify(peerFromContext(r.Context())) == classHuman {
		writeError(w, http.StatusNotFound, "not_found", "resolve target: "+err.Error())
		return
	}
	writeError(w, http.StatusForbidden, "permission", cronProposedTargetDeniedMessage)
}

// writeCronProposedOwnerResolutionError keeps a missing selector and an
// existing-but-unauthorized owner behind one agent-facing response. Human and
// dashboard operator calls retain the precise selector diagnostic.
func writeCronProposedOwnerResolutionError(w http.ResponseWriter, r *http.Request, err error) {
	if classify(peerFromContext(r.Context())) == classHuman {
		writeError(w, http.StatusNotFound, "not_found", "resolve owner: "+err.Error())
		return
	}
	writeError(w, http.StatusForbidden, "permission", cronProposedOwnerDeniedMessage)
}

// writeCronProposedRoutingGroupResolutionError keeps missing, archived, and
// unauthorized routing groups behind the same agent-facing denial. The human
// operator keeps precise diagnostics for administrative repair.
func writeCronProposedRoutingGroupResolutionError(w http.ResponseWriter, r *http.Request, err error) {
	if classify(peerFromContext(r.Context())) != classHuman {
		writeError(w, http.StatusForbidden, "permission", cronProposedTargetDeniedMessage)
		return
	}
	if errors.Is(err, errGroupArchived) {
		writeError(w, http.StatusConflict, "archived", err.Error())
		return
	}
	writeError(w, http.StatusNotFound, "not_found", "resolve routing group: "+err.Error())
}

func writeCronRoutingGroupInsertError(w http.ResponseWriter, r *http.Request, groupID int64, err error) bool {
	switch {
	case errors.Is(err, db.ErrAgentCronRoutingGroupNotFound):
		writeCronProposedRoutingGroupResolutionError(w, r,
			fmt.Errorf("no group numbered %d", groupID))
	case errors.Is(err, db.ErrAgentCronRoutingGroupArchived):
		writeCronProposedRoutingGroupResolutionError(w, r, errGroupArchived)
	case errors.Is(err, db.ErrAgentCronRoutingGroupUnauthorized):
		writeError(w, http.StatusForbidden, "permission", cronProposedTargetDeniedMessage)
	default:
		return false
	}
	return true
}

func handleCronDelete(w http.ResponseWriter, r *http.Request, id int64) {
	job, err := db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "lookup: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if _, ok := authCronJob(w, r, job); !ok {
		return
	}
	authRequest := nonInteractiveCronAuthRequest(r)
	if cronBeforeAuthorityLockForTest != nil {
		cronBeforeAuthorityLockForTest("delete")
	}
	cronAuthorityMu.Lock()
	defer cronAuthorityMu.Unlock()
	job, err = db.GetAgentCronJob(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "refresh before delete: "+err.Error())
		return
	}
	if job == nil {
		writeError(w, http.StatusNotFound, "not_found", "job "+strconv.FormatInt(id, 10)+" not found")
		return
	}
	if _, ok := authCronJob(w, authRequest, job); !ok {
		return
	}
	if err := db.DeleteAgentCronJob(id); err != nil {
		writeError(w, http.StatusInternalServerError, "io", "delete: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// authCronWrite gates create/delete. Caller passes if any of:
//
//   - the human operator (classHuman)
//   - target is the caller (sameActor: any generation) AND caller has self.schedule
//   - otherwise, requireCrossAgentPermission(agent.schedule): the global
//     slug, or groups.members.schedule covering every current active
//     group containing the target (ownership contributes it)
//
// Returns (callerConvID, ok); callerConvID is "" for the human.
func authCronWrite(w http.ResponseWriter, r *http.Request, targetConv string) (string, bool) {
	caller, isHuman, ok := authedCaller(w, r)
	if !ok {
		return "", false
	}
	if isHuman {
		return "", true
	}
	// Self path → self.schedule (the laxer, default-granted slug). Match on
	// the stable actor (JOH-323): scheduling on a past generation of oneself
	// (e.g. --target<own-old-conv>) is still a self-action and must not be
	// pushed onto the stricter cross-agent path. sameActor only ever widens
	// the self path to the SAME agent's other generations — two distinct
	// agents still differ and take the cross path unchanged.
	if sameActor(caller, targetConv) {
		// Self path → self.schedule.
		if _, ok := requirePermission(w, r, PermSelfSchedule); !ok {
			return "", false
		}
		return caller, true
	}
	// Cross path → agent.schedule OR group-owner.
	if _, ok := requireCrossAgentPermission(w, r, PermAgentSchedule, targetConv); !ok {
		return "", false
	}
	return caller, true
}

// authCronWriteGroup gates create / patch / delete of a GROUP-target cron job
// through the normal permission resolver. A one-off multicast remains a group
// participation primitive, but installing a recurring sender is durable group
// mutation and therefore has its own groups.messages.schedule slug. Ownership
// confers that slug only for the owned group.
func authCronWriteGroup(w http.ResponseWriter, r *http.Request, groupID int64) (string, bool) {
	g, err := db.GetAgentGroupByID(groupID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return "", false
	}
	if g == nil {
		// The human may still run/inspect a stale job so the scheduler can
		// report its normal no-target result. An agent receives no ownership
		// subject and therefore needs an explicit unscoped slug.
		return requirePermission(w, r, PermGroupsMessagesSchedule)
	}
	return requireGroupPermission(w, r, PermGroupsMessagesSchedule, g)
}

// authCronJob gates the by-id mutations (enable / disable / run-now /
// patch / delete) on an existing job. It dispatches to the conv- or
// group-target gate so a group-target job — whose target_conv is empty
// — is authorised against its target group rather than against "".
// Returns (callerConvID, ok); callerConvID is "" for humans.
func authCronJob(w http.ResponseWriter, r *http.Request, job *db.AgentCronJob) (string, bool) {
	if job.IsGroupTarget() {
		return authCronWriteGroup(w, r, job.GroupID)
	}
	return authCronWrite(w, r, job.TargetConv)
}

// peerOwnedCronPatchAllowed reports whether a local patch to a linked peer's
// job leaves what it delivers, and as whom, alone. What it sends is delivered
// as the peer's mail, so this node changes only when and whether it runs.
func peerOwnedCronPatchAllowed(p db.UpdateCronPatch, d decodedCronPatch) bool {
	if d.targetSelector != nil || d.owner != nil {
		return false
	}
	p.Enabled, p.IntervalSeconds, p.CronExpr, p.QueueWhenOffline, p.RunImmediately = nil, nil, nil, nil, nil
	return p.Empty() && p.OperatorAuthored == nil
}
