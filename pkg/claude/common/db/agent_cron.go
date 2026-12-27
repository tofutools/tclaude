package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/cronexpr"
)

// Cron job target kinds — the value stored in agent_cron_jobs.target_kind
// (schema v41+). A job either targets a single conversation or fans out
// to every member of a group.
const (
	// CronTargetConv — target_conv is the recipient; group_id (when >0)
	// is the routing group a conv-targeted message is sent through, or 0
	// for direct group_id 0 mailbox delivery. The long-standing job shape.
	CronTargetConv = "conv"
	// CronTargetGroup — group_id IS the target group; the scheduler
	// resolves that group's membership at fire time and delivers the
	// body to every current member. target_conv is unused.
	CronTargetGroup = "group"
)

const (
	CronActionMessage = "message"
	CronActionSpawn   = "spawn"

	CronConcurrencyForbid  = "Forbid"
	CronConcurrencyReplace = "Replace"
	CronConcurrencyAllow   = "Allow"
)

// Cron disabled_reason markers (schema v94). The value distinguishes a job
// tclaude auto-disabled from one the human paused by hand, so re-enabling on a
// group resume touches only the ones tclaude paused (JOH-345).
const (
	// CronDisabledReasonNone — '' — the normal state: whatever the enabled
	// flag says is a human-managed choice. A job the human disabled by hand
	// carries this (enabled=0, reason='') and is never auto-re-enabled.
	CronDisabledReasonNone = ""
	// CronDisabledReasonAgentRetired marks a job disabled atomically with its
	// owner's retirement. Reinstatement does not restore authority implicitly;
	// only an explicit enable can clear this marker.
	CronDisabledReasonAgentRetired = "agent-retired"
	// CronDisabledReasonGroupRetired — a group-target job auto-disabled because
	// retiring the group's members left it with no live recipients. A later
	// `groups resume` re-enables exactly the jobs carrying this marker.
	CronDisabledReasonGroupRetired = "group-retired"
	// CronDisabledReasonStewardStandby — a job paused because its owner left the
	// Steward's seat for the roster. It runs again when the owner is reseated.
	CronDisabledReasonStewardStandby = "steward-standby"
)

// ErrAgentCronOwnerRetired is the canonical rejection for a cron write whose
// recorded owner no longer has authority. Callers must classify it with
// errors.Is; wrapped context is intentionally allowed at each DB operation.
var ErrAgentCronOwnerRetired = errors.New("cron job owner is retired")

// ErrAgentCronRoutingGroupNotFound, ErrAgentCronRoutingGroupArchived, and
// ErrAgentCronRoutingGroupUnauthorized classify the atomic routing-authority
// check performed by InsertAgentCronJobWithRoutingAuthority. The daemon keeps
// these distinctions private from agent callers while retaining precise
// operator diagnostics.
var (
	ErrAgentCronRoutingGroupNotFound     = errors.New("cron routing group not found")
	ErrAgentCronRoutingGroupArchived     = errors.New("cron routing group is archived")
	ErrAgentCronRoutingGroupUnauthorized = errors.New("cron routing group is not writable by caller")
)

// AgentCronJob is a row in agent_cron_jobs. Recurring scheduled
// task that the agentd scheduler fires on a wall-clock interval.
type AgentCronJob struct {
	ID   int64
	Name string
	// OwnerAgent / TargetAgent are the stable actor keys the job is keyed on
	// (JOH-26) — the canonical, rotation-immune identities to display.
	// OwnerConv / TargetConv are the actors' current generations, resolved at
	// read time. TargetAgent is "" for a group-target job (no single actor).
	OwnerAgent  string
	TargetAgent string
	OwnerConv   string
	TargetKind  string // CronTargetConv | CronTargetGroup
	TargetConv  string // recipient when TargetKind == CronTargetConv
	GroupID     int64  // conv-kind: routing group (0 → direct inbox). group-kind: the target group.
	// TargetRole filters a group-target job to the members whose role matches,
	// resolved at fire time against the live roster (JOH-244). "" or "all" =
	// the whole group. Unused for a conv-target job. A first-class cron
	// primitive; template rhythms materialize onto it.
	TargetRole      string
	IntervalSeconds int64  // fixed-interval mode; 0 when CronExpr is set
	CronExpr        string // cron-expression mode (cronexpr syntax); "" = interval mode
	Subject         string
	Body            string
	// BodyWheelID, when set, names the wheel of context each firing draws its
	// message from (one draw per recipient); Body is then an optional prefix.
	// "" = the fixed Body.
	BodyWheelID                string
	ActionKind                 string
	SpawnProfile               string
	SpawnRoleRefs              []string
	SpawnNameTemplate          string
	SpawnInstructionTemplate   string
	SpawnConcurrencyPolicy     string
	SpawnMaxLiveWorkers        int
	SpawnWorkerDeadlineSeconds int64
	Enabled                    bool
	// RunImmediately is the persisted creation/edit preference. It is acted on
	// only by the write path: create=true and a PATCH false→true each trigger
	// one fire. The scheduler never consumes it, so restarts cannot replay the
	// opt-in delivery.
	RunImmediately bool
	// QueueWhenOffline opts this job back into durable inbox delivery when a
	// target has no live tmux pane. The default is false: scheduled nudges are
	// time-sensitive, so offline ticks are discarded instead of accumulating.
	QueueWhenOffline bool
	// OperatorAuthored records that a human scheduled this job from the
	// dashboard without attributing it to a sender agent (schema v154). At fire
	// time every delivered row is stamped operator-authored so recipients see
	// "the human operator" as the sender rather than a sender-less system
	// message. It is an EXPLICIT marker, not inferred from an empty OwnerConv:
	// template rhythms and other internal paths also leave the owner empty, so
	// empty-owner alone cannot safely mean "the operator".
	OperatorAuthored bool
	// DisabledReason marks WHY a job is disabled (schema v94): '' for a normal,
	// human-managed enable/disable, or CronDisabledReasonGroupRetired for a
	// group-target job tclaude auto-paused when a retire emptied its group. A
	// group resume re-enables only the auto-paused ones. Unset (and ignored)
	// for an enabled job.
	DisabledReason string
	// OwnerPeer is the linked node that scheduled this job here (schema v315),
	// "" for a local job, and OwnerPeerAgent the agent of it that did, "" for
	// its operator. A peer job has no owner agent, is never operator-authored,
	// and fires only while the peer's grants still reach its target.
	OwnerPeer      string
	OwnerPeerAgent string
	// MadeBy names the linked machine that set up this job of this node's (schema v389).
	MadeBy PeerMark
	// By is who asks for the insert; it isn't stored.
	By            ChangeBy
	CreatedAt     time.Time
	LastRunAt     time.Time // zero → never run; both modes anchor first due time on CreatedAt
	LastRunStatus string
}

// IsGroupTarget reports whether the job fans out to a group rather than
// delivering to a single conv. Callers MUST use this (not GroupID > 0)
// as the discriminator — a conv-targeted job routed through a shared
// group also carries a non-zero GroupID.
// IsPeerOwned reports whether a linked node scheduled the job.
func (j *AgentCronJob) IsPeerOwned() bool { return j.OwnerPeer != "" }

func (j *AgentCronJob) IsGroupTarget() bool {
	return j.TargetKind == CronTargetGroup
}

// cronConvToAgentTx resolves a cron owner/target conv to its stable actor id,
// enrolling the conv as an agent when it is not already known (JOH-26 PR3a). A
// job's owner schedules it and a conv-target receives it — both are addressable
// agents, so they carry an actor like a group member does (mirrors
// AddAgentGroupMember's EnsureAgentForConv). Keying owner/target on agent_id
// means a reincarnate / Claude Code /clear no longer has to rewrite the ref: the
// actor's id never moves, and the fire path resolves it back to the actor's
// current conv at fire time. An empty conv — a group-target job, or a
// human-scheduled job with no owner attribution — maps to "" (no actor).
//
// Resolution runs inside the cron mutation transaction so a denied write
// cannot leave behind an enrolled owner/target actor. The pending-spawn lookup
// mirrors EnsureAgentForConv's reserved-identity behavior.
func cronConvToAgentTx(tx *sql.Tx, convID string) (string, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return "", nil
	}
	if agentID, err := agentIDForConvTx(tx, convID); err != nil || agentID != "" {
		return agentID, err
	}
	var reservedAgentID string
	err := tx.QueryRow(`SELECT p.agent_id
		FROM pending_spawns p
		JOIN sessions s ON s.id = p.label
		WHERE s.conv_id = ? AND p.agent_id <> ''
		ORDER BY p.created_at ASC
		LIMIT 1`, convID).Scan(&reservedAgentID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if errors.Is(err, sql.ErrNoRows) {
		reservedAgentID = ""
	}
	if reservedAgentID == "" {
		agentID, err := ensureAgentForConvTx(tx, convID, "cron")
		if err != nil {
			return "", err
		}
		if agentID == "" {
			return "", fmt.Errorf("cronConvToAgentTx: no actor for conv %s", convID)
		}
		return agentID, nil
	}
	if !strings.HasPrefix(reservedAgentID, AgentIDPrefix) {
		return "", fmt.Errorf("cronConvToAgentTx: invalid reserved agent_id %q", reservedAgentID)
	}
	var occupiedConv string
	err = tx.QueryRow(`SELECT current_conv_id FROM agents WHERE agent_id = ?`, reservedAgentID).Scan(&occupiedConv)
	switch {
	case err == nil:
		return "", fmt.Errorf("cronConvToAgentTx: reserved agent %s already heads conv %s",
			reservedAgentID, occupiedConv)
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	now := time.Now()
	if err := insertAgentTx(tx, reservedAgentID, convID, "cron", now); err != nil {
		return "", err
	}
	if err := linkConvTx(tx, convID, reservedAgentID, ConvRoleHead, "cron", now); err != nil {
		return "", err
	}
	return reservedAgentID, nil
}

// cronSelect is the shared SELECT for reading cron jobs. owner/target are keyed
// on agent_id (JOH-26 PR3a); each LEFT JOIN resolves the actor back to its
// CURRENT conv so OwnerConv / TargetConv present (and the fire path delivers to)
// the live generation. LEFT JOIN + COALESCE so a group-target job (target_agent
// ”) or an owner-less job keeps an empty string rather than dropping the row.
// The 21 projected columns match scanAgentCronJob's field order. owner_agent /
// target_agent are projected raw (the stable keys) alongside the LEFT-JOIN-
// resolved current convs.
const cronSelect = `SELECT j.id, j.name,
	COALESCE(ow.current_conv_id, ''), j.target_kind, COALESCE(tg.current_conv_id, ''),
	j.group_id, j.interval_seconds, j.subject, j.body, j.enabled, j.created_at,
	j.last_run_at, j.last_run_status, j.owner_agent, j.target_agent, j.cron_expr, j.target_role,
	j.disabled_reason, j.run_immediately, j.queue_when_offline, j.operator_authored,
	j.action_kind,j.spawn_profile,j.spawn_role_refs_json,j.spawn_name_template,
	j.spawn_instruction_template,j.spawn_concurrency_policy,j.spawn_max_live_workers,
	j.spawn_worker_deadline_seconds, j.owner_peer, j.owner_peer_agent, j.body_wheel_id, j.made_by_peer, j.made_by_act
	FROM agent_cron_jobs j
	LEFT JOIN agents ow ON ow.agent_id = j.owner_agent
	LEFT JOIN agents tg ON tg.agent_id = j.target_agent`

// InsertAgentCronJob writes a new job row. Returns the new ID. CreatedAt is
// stamped server-side; the caller's value is ignored.
func InsertAgentCronJob(j *AgentCronJob) (int64, error) {
	return insertAgentCronJob(j, nil)
}

// InsertAgentCronJobWithRoutingAuthority writes a conv-target job whose
// explicit nonzero GroupID is authority-bearing routing metadata. callerConv
// is the authenticated agent that requested the row, or "" for the human
// operator. Group existence, active state, and member-or-owner authority are
// rechecked inside the same BEGIN IMMEDIATE transaction as the insert, so a
// concurrent archive, delete, membership removal, ownership removal, or agent
// retirement cannot land between authorization and persistence.
func InsertAgentCronJobWithRoutingAuthority(j *AgentCronJob, callerConv string) (int64, error) {
	return insertAgentCronJob(j, &callerConv)
}

func insertAgentCronJob(j *AgentCronJob, routingCaller *string) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if routingCaller != nil {
		kind := j.TargetKind
		if kind == "" {
			kind = CronTargetConv
		}
		if kind != CronTargetConv || j.GroupID == 0 {
			return 0, errors.New("routing authority requires a conv-target job with nonzero group_id")
		}
		if err := requireCronRoutingGroupWrite(tx, j.GroupID, *routingCaller); err != nil {
			return 0, fmt.Errorf("InsertAgentCronJobWithRoutingAuthority: %w", err)
		}
	}
	if j.OwnerPeer != "" && (j.OwnerConv != "" || j.OperatorAuthored || j.ActionKind == CronActionSpawn) {
		return 0, errors.New("a peer-owned cron job has no local owner, is not operator-authored and sends messages only")
	}
	if err := requirePeerTrustTx(tx, j.By); err != nil {
		return 0, err
	}
	mark := j.By.made()
	if j.OwnerPeer != "" {
		mark = PeerMark{} // the machine's own job, which it says itself
	}
	ownerAgent, err := cronConvToAgentTx(tx, j.OwnerConv)
	if err != nil {
		return 0, err
	}
	if err := requireLiveCronOwner(tx, ownerAgent); err != nil {
		return 0, fmt.Errorf("InsertAgentCronJob: %w", err)
	}
	targetAgent, err := cronConvToAgentTx(tx, j.TargetConv)
	if err != nil {
		return 0, err
	}
	now := dbTime(time.Now().UTC())
	kind := j.TargetKind
	if kind == "" {
		kind = CronTargetConv
	}
	rolesJSON, err := json.Marshal(j.SpawnRoleRefs)
	if err != nil {
		return 0, err
	}
	actionKind := j.ActionKind
	if actionKind == "" {
		actionKind = CronActionMessage
	}
	policy := j.SpawnConcurrencyPolicy
	if policy == "" {
		policy = CronConcurrencyForbid
	}
	maxLive := j.SpawnMaxLiveWorkers
	if maxLive <= 0 {
		maxLive = 1
	}
	res, err := tx.Exec(`INSERT INTO agent_cron_jobs
		(name, owner_agent, target_kind, target_agent, group_id, target_role, interval_seconds,
		 cron_expr, subject, body, enabled, run_immediately, queue_when_offline, operator_authored,
		 action_kind,spawn_profile,spawn_role_refs_json,spawn_name_template,spawn_instruction_template,
		 spawn_concurrency_policy,spawn_max_live_workers,spawn_worker_deadline_seconds,
		 owner_peer,owner_peer_agent,body_wheel_id,made_by_peer,made_by_act,created_at,last_run_at,last_run_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '')`,
		j.Name, ownerAgent, kind, targetAgent, j.GroupID, j.TargetRole, j.IntervalSeconds,
		j.CronExpr, j.Subject, j.Body, boolToInt(j.Enabled), boolToInt(j.RunImmediately), boolToInt(j.QueueWhenOffline), boolToInt(j.OperatorAuthored),
		actionKind, j.SpawnProfile, string(rolesJSON), j.SpawnNameTemplate, j.SpawnInstructionTemplate,
		policy, maxLive, j.SpawnWorkerDeadlineSeconds, j.OwnerPeer, j.OwnerPeerAgent, j.BodyWheelID, mark.Peer, mark.Act, now)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func requireCronRoutingGroupWrite(tx *sql.Tx, groupID int64, callerConv string) error {
	var archivedAt dbTimestamp
	if err := tx.QueryRow(`SELECT archived_at FROM agent_groups WHERE id = ?`, groupID).Scan(&archivedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentCronRoutingGroupNotFound
		}
		return err
	}
	if archivedAt.valid {
		return ErrAgentCronRoutingGroupArchived
	}
	// The human operator is entitled to route through any active group.
	if callerConv == "" {
		return nil
	}
	agentID, err := agentIDForConvTx(tx, callerConv)
	if err != nil {
		return err
	}
	if agentID == "" {
		return ErrAgentCronRoutingGroupUnauthorized
	}
	var allowed int
	err = tx.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM agents a
		WHERE a.agent_id = ? AND a.retired_at IS NULL AND (
			EXISTS (SELECT 1 FROM agent_group_members m
				WHERE m.group_id = ? AND m.agent_id = a.agent_id)
			OR EXISTS (SELECT 1 FROM agent_group_owners o
				WHERE o.group_id = ? AND o.agent_id = a.agent_id)
		)
	)`, agentID, groupID, groupID).Scan(&allowed)
	if err != nil {
		return err
	}
	if allowed == 0 {
		return ErrAgentCronRoutingGroupUnauthorized
	}
	return nil
}

// requireLiveCronOwner checks authority inside the caller's write transaction.
// The database DSN makes write transactions BEGIN IMMEDIATE, so retirement
// cannot change the result between this check and the cron mutation.
func requireLiveCronOwner(tx *sql.Tx, ownerAgent string) error {
	if ownerAgent == "" {
		return nil
	}
	var retiredAt dbTimestamp
	if err := tx.QueryRow(`SELECT retired_at FROM agents WHERE agent_id = ?`, ownerAgent).Scan(&retiredAt); err != nil {
		return err
	}
	if retiredAt.valid {
		return ErrAgentCronOwnerRetired
	}
	return nil
}

// requireLiveAgentCronJobOwner reports whether id exists and, when it does,
// rejects a retired owner using the same canonical sentinel as insert and
// owner reassignment. It runs inside the mutation transaction; classification
// never depends on RowsAffected being zero.
func requireLiveAgentCronJobOwner(tx *sql.Tx, id int64) (bool, error) {
	var ownerAgent string
	var matchedAgent sql.NullString
	var retiredAt dbTimestamp
	err := tx.QueryRow(`SELECT j.owner_agent, a.agent_id, a.retired_at
		FROM agent_cron_jobs j
		LEFT JOIN agents a ON a.agent_id = j.owner_agent
		WHERE j.id = ?`, id).Scan(&ownerAgent, &matchedAgent, &retiredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ownerAgent != "" && !matchedAgent.Valid {
		return true, fmt.Errorf("cron job %d owner agent %s does not exist", id, ownerAgent)
	}
	if retiredAt.valid {
		return true, ErrAgentCronOwnerRetired
	}
	return true, nil
}

// GetAgentCronJob returns a single job by ID, or nil if not found.
func GetAgentCronJob(id int64) (*AgentCronJob, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	row := d.QueryRow(cronSelect+` WHERE j.id = ?`, id)
	j, err := scanAgentCronJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// GetRunnableAgentCronJob revalidates a cached scheduler candidate against
// current durable state. Disabled jobs and jobs owned by retired actors return
// nil; owner-less human jobs remain runnable.
func GetRunnableAgentCronJob(id int64) (*AgentCronJob, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	row := d.QueryRow(cronSelect+` WHERE j.id = ? AND j.enabled = 1
		AND (j.owner_agent = '' OR ow.retired_at IS NULL)`, id)
	j, err := scanAgentCronJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// GetLiveOwnerAgentCronJob returns a job only while its owner still has
// authority. Unlike GetRunnableAgentCronJob it deliberately permits disabled
// rows: a manual run-now is independent of the recurring enabled toggle, but
// must still fail closed after owner retirement.
func GetLiveOwnerAgentCronJob(id int64) (*AgentCronJob, error) {
	return getLiveOwnerAgentCronJob(id, nil)
}

// getLiveOwnerAgentCronJob keeps the live/retired/missing classification in
// one read snapshot. A reinstate or retirement committed after the first read
// therefore cannot make the fallback classification disagree with it.
// afterLiveMiss is a package-test seam used to commit a concurrent authority
// change at the exact boundary; production callers always pass nil.
func getLiveOwnerAgentCronJob(id int64, afterLiveMiss func()) (*AgentCronJob, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRow(cronSelect+` WHERE j.id = ?
		AND (j.owner_agent = '' OR ow.retired_at IS NULL)`, id)
	j, err := scanAgentCronJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		if afterLiveMiss != nil {
			afterLiveMiss()
		}
		var retiredOwner int
		if lookupErr := tx.QueryRow(`SELECT COUNT(*) FROM agent_cron_jobs j
			JOIN agents a ON a.agent_id = j.owner_agent AND a.retired_at IS NOT NULL
			WHERE j.id = ? AND NOT EXISTS (SELECT 1 FROM agent_federation_presence p WHERE p.agent_id=a.agent_id AND p.state='away')`, id).Scan(&retiredOwner); lookupErr != nil {
			return nil, lookupErr
		}
		if retiredOwner > 0 {
			return nil, fmt.Errorf("GetLiveOwnerAgentCronJob: %w", ErrAgentCronOwnerRetired)
		}
		return nil, nil
	}
	return j, err
}

// ListAgentCronJobs returns every job, ordered by ID asc.
func ListAgentCronJobs() ([]*AgentCronJob, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return listAgentCronJobs(d, cronSelect+` ORDER BY j.id`)
}

func listAgentCronJobs(d *sql.DB, query string) ([]*AgentCronJob, error) {
	return queryRows(d, scanAgentCronJob, query)
}

// ListDueAgentCronJobs returns enabled jobs whose next-fire time has passed.
//
// Both schedule modes anchor a never-run job on created_at. Thus a new job
// waits for its first interval/expression match; an optional immediate fire is
// an explicit write-path action, not an implicit scheduler special case.
func ListDueAgentCronJobs(now time.Time) ([]*AgentCronJob, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	// Retirement disables owned jobs in the same transaction as every other
	// authority row. The active-owner predicate is the scheduler-side defense:
	// even a hand-edited/re-enabled stale row cannot execute for a retired actor.
	jobs, err := listAgentCronJobs(d, cronSelect+`
		WHERE j.owner_agent = '' OR ow.retired_at IS NULL
		ORDER BY j.id`)
	if err != nil {
		return nil, err
	}
	out := make([]*AgentCronJob, 0, len(jobs))
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		if j.IsDue(now) {
			out = append(out, j)
		}
	}
	return out, nil
}

// IsDue reports whether the job's next scheduled fire is at or before now.
// Callers separately enforce enabled/authority. The scheduler uses this both
// when listing candidates and again under cronAuthorityMu immediately before
// delivery, closing the race with run-now and immediate edit fires.
func (j *AgentCronJob) IsDue(now time.Time) bool {
	base := j.LastRunAt
	if base.IsZero() {
		base = j.CreatedAt
	}
	if j.CronExpr != "" {
		next, err := cronexpr.Next(j.CronExpr, base)
		return err == nil && !next.IsZero() && !next.After(now)
	}
	if j.IntervalSeconds <= 0 || base.IsZero() {
		return false
	}
	return !base.Add(time.Duration(j.IntervalSeconds) * time.Second).After(now)
}

// DeleteAgentCronJob removes a job by ID. Idempotent.
func DeleteAgentCronJob(id int64) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM agent_cron_jobs WHERE id = ?`, id)
	return err
}

// UpdateAgentCronJobLastRun stamps the most recent fire time and
// status. status is a short tag (e.g. "ok", "no_target", "send_failed")
// the dashboard surfaces as a pill.
func UpdateAgentCronJobLastRun(id int64, when time.Time, status string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE agent_cron_jobs SET last_run_at = ?, last_run_status = ?
		WHERE id = ?`, dbTime(when.UTC()), status, id)
	return err
}

// SetAgentCronJobEnabled flips the enabled flag without touching
// the last_run_at timestamp (so re-enabling a paused job doesn't
// immediately fire if it ran recently).
//
// It also clears any auto-disabled marker (disabled_reason → ”): an explicit
// enable/disable is a human-managed decision, so the job stops being a
// candidate for the group-resume auto-re-enable (JOH-345). A job the human
// manually re-enabled after an emptying retire therefore won't be silently
// re-touched, and one the human manually paused stays paused across a resume.
func SetAgentCronJobEnabled(id int64, enabled bool) error {
	return SetAgentCronJobEnabledBy(id, enabled, ChangeBy{})
}

// SetAgentCronJobEnabledBy is SetAgentCronJobEnabled for a caller that says who asks. What was
// paused with the trust in a machine is switched on by the operator alone, and keeps its marker
// when anybody else switches it off.
func SetAgentCronJobEnabledBy(id int64, enabled bool, by ChangeBy) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	exists, err := requireLiveAgentCronJobOwner(tx, id)
	if err != nil {
		return fmt.Errorf("SetAgentCronJobEnabled: %w", err)
	}
	if !exists {
		return nil
	}
	mark, reason, err := cronSwitchTx(tx, id, &enabled, false, by)
	if err != nil {
		return fmt.Errorf("SetAgentCronJobEnabled: %w", err)
	}
	if _, err := tx.Exec(`UPDATE agent_cron_jobs
		SET enabled = ?, disabled_reason = ?, made_by_peer = ?, made_by_act = ? WHERE id = ?`,
		boolToInt(enabled), reason, mark.Peer, mark.Act, id); err != nil {
		return err
	}
	return tx.Commit()
}

// cronSwitchTx is the mark and the disabled marker of job id once by has changed it: switched it
// to enabled (nil: left as it is), or changed what it does or whom it reaches.
func cronSwitchTx(tx *sql.Tx, id int64, enabled *bool, changed bool, by ChangeBy) (PeerMark, string, error) {
	if err := requirePeerTrustTx(tx, by); err != nil {
		return PeerMark{}, "", err
	}
	var on int
	var reason, ownerPeer string
	var mark PeerMark
	if err := tx.QueryRow(`SELECT enabled, disabled_reason, owner_peer, made_by_peer, made_by_act FROM agent_cron_jobs WHERE id = ?`, id).
		Scan(&on, &reason, &ownerPeer, &mark.Peer, &mark.Act); err != nil {
		return PeerMark{}, "", err
	}
	next, err := switchedReason(reason, enabled, by)
	if err != nil {
		return PeerMark{}, "", err
	}
	if ownerPeer == "" {
		mark = mark.after(by, changed, on == 0 && enabled != nil && *enabled)
	}
	return mark, next, nil
}

// DisableEnabledAgentCronJob disables job id only while it is enabled, as a
// hand pause (an empty disabled_reason). A job already disabled is left exactly as
// it is, so an automatic pause (group-retired, steward-standby) keeps the
// marker that brings it back. Reports whether it changed the job.
func DisableEnabledAgentCronJob(id int64) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE agent_cron_jobs SET enabled = 0, disabled_reason = '' WHERE id = ? AND enabled = 1`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DisableGroupTargetCronJobsForRetire disables every currently-ENABLED
// group-target cron job aimed at groupID, stamping disabled_reason =
// CronDisabledReasonGroupRetired. Called when a retire leaves the group with no
// live members: its template-seeded rhythms would otherwise fire forever with
// nobody to receive them. Returns the number of jobs disabled.
//
// The `enabled = 1` guard is the crux: a job the human already disabled by hand
// (enabled=0, disabled_reason=”) is left untouched, so a later resume does not
// silently re-enable it. Only jobs this call paused carry the marker.
func DisableGroupTargetCronJobsForRetire(groupID int64) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(
		`UPDATE agent_cron_jobs SET enabled = 0, disabled_reason = ?
		 WHERE target_kind = ? AND group_id = ? AND enabled = 1`,
		CronDisabledReasonGroupRetired, CronTargetGroup, groupID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// ReenableGroupRetiredCronJobs re-enables every group-target cron job for
// groupID that tclaude auto-disabled on an emptying retire (disabled_reason =
// CronDisabledReasonGroupRetired), clearing the marker back to ”. Called when a
// group is resumed. Returns the number of jobs re-enabled.
//
// The disabled_reason match is the crux: only jobs THIS mechanism paused are
// touched — a job the human disabled by hand (disabled_reason=”) stays
// disabled. last_run_at is deliberately left alone (like SetAgentCronJobEnabled),
// so re-enabling after a long pause does not fire a flood of catch-ups.
func ReenableGroupRetiredCronJobs(groupID int64) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(
		`UPDATE agent_cron_jobs SET enabled = 1, disabled_reason = ''
		 WHERE target_kind = ? AND group_id = ? AND disabled_reason = ?
		 AND (owner_agent = '' OR EXISTS (
			SELECT 1 FROM agents WHERE agent_id = owner_agent AND retired_at IS NULL
		 ))`,
		CronTargetGroup, groupID, CronDisabledReasonGroupRetired)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// DeleteGroupTargetCronJobs removes every group-target cron job aimed at
// groupID (including template-seeded rhythms). Used by the task-force
// stand-down sweep, which — unlike a plain retire — deletes the rhythms rather
// than disabling them (the group is being wound down, not paused). Conv-target
// jobs merely routed THROUGH the group are left alone. agent_cron_runs cascade-
// clean via their job FK. Returns the number of jobs removed. Idempotent.
func DeleteGroupTargetCronJobs(groupID int64) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(
		`DELETE FROM agent_cron_jobs WHERE target_kind = ? AND group_id = ?`,
		CronTargetGroup, groupID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// UpdateCronPatch is the partial-update shape for UpdateAgentCronJobFields.
// nil → leave field unchanged. Pointer-shaped so callers can distinguish
// "set to zero" from "don't touch".
type UpdateCronPatch struct {
	// By is who asks, and Changes that the patch changes what the job does or whom it reaches.
	// Neither is a change by itself.
	By                         ChangeBy
	Changes                    bool
	Name                       *string
	OwnerConv                  *string
	TargetKind                 *string
	TargetConv                 *string
	GroupID                    *int64
	TargetRole                 *string
	IntervalSeconds            *int64
	CronExpr                   *string
	Subject                    *string
	Body                       *string
	BodyWheelID                *string
	Enabled                    *bool
	RunImmediately             *bool
	QueueWhenOffline           *bool
	ActionKind                 *string
	SpawnProfile               *string
	SpawnRoleRefs              *[]string
	SpawnNameTemplate          *string
	SpawnInstructionTemplate   *string
	SpawnConcurrencyPolicy     *string
	SpawnMaxLiveWorkers        *int
	SpawnWorkerDeadlineSeconds *int64
	// OperatorAuthored, when non-nil, re-syncs human-operator attribution with a
	// changed owner: a job re-owned to a sender agent must stop firing as the
	// operator, and one cleared back to no owner resumes it.
	OperatorAuthored *bool
}

// Empty reports whether the patch requests no stored-field mutation.
func (p UpdateCronPatch) Empty() bool {
	return p.Name == nil && p.OwnerConv == nil && p.TargetKind == nil &&
		p.TargetConv == nil && p.GroupID == nil && p.TargetRole == nil &&
		p.IntervalSeconds == nil && p.CronExpr == nil && p.Subject == nil &&
		p.Body == nil && p.BodyWheelID == nil && p.Enabled == nil && p.RunImmediately == nil &&
		p.QueueWhenOffline == nil && p.ActionKind == nil && p.SpawnProfile == nil &&
		p.SpawnRoleRefs == nil && p.SpawnNameTemplate == nil &&
		p.SpawnInstructionTemplate == nil && p.SpawnConcurrencyPolicy == nil &&
		p.SpawnMaxLiveWorkers == nil && p.SpawnWorkerDeadlineSeconds == nil
}

// UpdateAgentCronJobFields applies a partial update to one row. Only
// non-nil fields in the patch are written. Returns the number of rows
// affected (0 → no such id).
//
// Never touches last_run_at or last_run_status — re-enabling a paused
// job after a long pause must not fire a flood of catch-ups, and
// editing the body should not reset the run-history pointer either.
func UpdateAgentCronJobFields(id int64, p UpdateCronPatch) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	if p.Empty() {
		return 0, nil
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	exists, err := requireLiveAgentCronJobOwner(tx, id)
	if err != nil {
		return 0, fmt.Errorf("UpdateAgentCronJobFields: %w", err)
	}
	if !exists {
		return 0, nil
	}
	var ownerPeer string
	if err := tx.QueryRow(`SELECT owner_peer FROM agent_cron_jobs WHERE id = ?`, id).Scan(&ownerPeer); err != nil {
		return 0, err
	}
	if ownerPeer != "" && (p.OwnerConv != nil || (p.OperatorAuthored != nil && *p.OperatorAuthored) ||
		(p.ActionKind != nil && *p.ActionKind != CronActionMessage)) {
		return 0, fmt.Errorf("UpdateAgentCronJobFields: a peer's job %d takes no local owner, operator attribution or spawn action", id)
	}
	sets := make([]string, 0, 9)
	args := make([]any, 0, 10)
	patchedOwnerAgent := ""
	hasPatchedOwner := false
	if p.Name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *p.Name)
	}
	if p.OwnerConv != nil {
		// Re-key the patched owner conv onto its actor (JOH-26 PR3a); a switch
		// to a group target clears it via TargetConv="" → owner_agent unchanged.
		ownerAgent, aerr := cronConvToAgentTx(tx, *p.OwnerConv)
		if aerr != nil {
			return 0, aerr
		}
		sets = append(sets, "owner_agent = ?")
		args = append(args, ownerAgent)
		patchedOwnerAgent = ownerAgent
		hasPatchedOwner = true
	}
	if p.TargetKind != nil {
		sets = append(sets, "target_kind = ?")
		args = append(args, *p.TargetKind)
	}
	if p.TargetConv != nil {
		// "" (a switch to a group target) resolves to "" — clearing the
		// target_agent, mirroring the pre-cutover target_conv clear.
		targetAgent, aerr := cronConvToAgentTx(tx, *p.TargetConv)
		if aerr != nil {
			return 0, aerr
		}
		sets = append(sets, "target_agent = ?")
		args = append(args, targetAgent)
	}
	if p.GroupID != nil {
		sets = append(sets, "group_id = ?")
		args = append(args, *p.GroupID)
	}
	if p.TargetRole != nil {
		sets = append(sets, "target_role = ?")
		args = append(args, *p.TargetRole)
	}
	if p.IntervalSeconds != nil {
		sets = append(sets, "interval_seconds = ?")
		args = append(args, *p.IntervalSeconds)
	}
	if p.CronExpr != nil {
		sets = append(sets, "cron_expr = ?")
		args = append(args, *p.CronExpr)
	}
	if p.Subject != nil {
		sets = append(sets, "subject = ?")
		args = append(args, *p.Subject)
	}
	if p.Body != nil {
		sets = append(sets, "body = ?")
		args = append(args, *p.Body)
	}
	if p.BodyWheelID != nil {
		sets = append(sets, "body_wheel_id = ?")
		args = append(args, *p.BodyWheelID)
	}
	if p.Enabled != nil {
		// An explicit API/user enablement decision supersedes an automatic
		// group/agent retirement pause marker. Clear the marker for both true
		// and false: otherwise a later group resume could resurrect a job the
		// human explicitly kept disabled.
		sets = append(sets, "enabled = ?")
		args = append(args, boolToInt(*p.Enabled))
	}
	mark, reason, err := cronSwitchTx(tx, id, p.Enabled, p.Changes, p.By)
	if err != nil {
		return 0, fmt.Errorf("UpdateAgentCronJobFields: %w", err)
	}
	sets = append(sets, "disabled_reason = ?", "made_by_peer = ?", "made_by_act = ?")
	args = append(args, reason, mark.Peer, mark.Act)
	if p.RunImmediately != nil {
		sets = append(sets, "run_immediately = ?")
		args = append(args, boolToInt(*p.RunImmediately))
	}
	if p.QueueWhenOffline != nil {
		sets = append(sets, "queue_when_offline = ?")
		args = append(args, boolToInt(*p.QueueWhenOffline))
	}
	if p.ActionKind != nil {
		sets = append(sets, "action_kind = ?")
		args = append(args, *p.ActionKind)
	}
	if p.SpawnProfile != nil {
		sets = append(sets, "spawn_profile = ?")
		args = append(args, *p.SpawnProfile)
	}
	if p.SpawnRoleRefs != nil {
		rolesJSON, err := json.Marshal(*p.SpawnRoleRefs)
		if err != nil {
			return 0, err
		}
		sets = append(sets, "spawn_role_refs_json = ?")
		args = append(args, string(rolesJSON))
	}
	if p.SpawnNameTemplate != nil {
		sets = append(sets, "spawn_name_template = ?")
		args = append(args, *p.SpawnNameTemplate)
	}
	if p.SpawnInstructionTemplate != nil {
		sets = append(sets, "spawn_instruction_template = ?")
		args = append(args, *p.SpawnInstructionTemplate)
	}
	if p.SpawnConcurrencyPolicy != nil {
		sets = append(sets, "spawn_concurrency_policy = ?")
		args = append(args, *p.SpawnConcurrencyPolicy)
	}
	if p.SpawnMaxLiveWorkers != nil {
		sets = append(sets, "spawn_max_live_workers = ?")
		args = append(args, *p.SpawnMaxLiveWorkers)
	}
	if p.SpawnWorkerDeadlineSeconds != nil {
		sets = append(sets, "spawn_worker_deadline_seconds = ?")
		args = append(args, *p.SpawnWorkerDeadlineSeconds)
	}
	if p.OperatorAuthored != nil {
		sets = append(sets, "operator_authored = ?")
		args = append(args, boolToInt(*p.OperatorAuthored))
	}
	if hasPatchedOwner {
		if err := requireLiveCronOwner(tx, patchedOwnerAgent); err != nil {
			return 0, fmt.Errorf("UpdateAgentCronJobFields: replacement %w", err)
		}
	}
	args = append(args, id)
	query := `UPDATE agent_cron_jobs SET ` + strings.Join(sets, ", ") + ` WHERE id = ?`
	res, err := tx.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

// AgentCronRun is a row in agent_cron_runs — one entry per
// scheduler-fire of a cron job. Lets `cron logs` show the recent
// execution history without mining slog output.
type AgentCronRun struct {
	ID          int64
	JobID       int64
	FiredAt     time.Time
	Status      string
	ErrorMsg    string
	WorkerID    int64
	WorkerAgent string
}

// InsertAgentCronRun appends one execution record. Returns the
// row ID; in practice callers ignore it.
func InsertAgentCronRun(r *AgentCronRun) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(`INSERT INTO agent_cron_runs
		(job_id, fired_at, status, error_msg, worker_id, worker_agent)
		VALUES (?, ?, ?, ?, NULLIF(?,0), ?)`,
		r.JobID, dbTime(r.FiredAt.UTC()), r.Status, r.ErrorMsg, r.WorkerID, r.WorkerAgent)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FinishAgentCronRun records the terminal outcome of a run row inserted before
// dispatch. Pre-dispatch insertion is what makes restart recovery evidence-
// first: a crash can leave "running", but can never launch an untracked worker.
func FinishAgentCronRun(id int64, status, errorMsg string, workerID int64, workerAgent string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE agent_cron_runs SET status=?,error_msg=?,worker_id=NULLIF(?,0),worker_agent=? WHERE id=?`,
		status, errorMsg, workerID, strings.TrimSpace(workerAgent), id)
	return err
}

// ListAgentCronRunsForJob returns the most-recent runs for one job,
// newest first. limit caps the result set; pass 0 for "no limit".
//
// Ordering is by id DESC (autoincrement = insertion order), NOT fired_at.
// fired_at is a stored timestamp string; two runs that fire in the same
// whole second serialise identically, so ORDER BY fired_at leaves their
// relative order unspecified — and under LIMIT that can drop the genuinely
// newest run from a "last N runs" view. id is monotonic with insertion,
// giving a correct, total newest-first order. Same class as the inbox/outbox
// fix in #411 and the undelivered-queue fix in #242.
func ListAgentCronRunsForJob(jobID int64, limit int) ([]*AgentCronRun, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	q := `SELECT id, job_id, fired_at, status, error_msg, COALESCE(worker_id,0), worker_agent
		FROM agent_cron_runs WHERE job_id = ? ORDER BY id DESC`
	args := []any{jobID}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return queryRows(d, func(rows rowScanner) (*AgentCronRun, error) {
		var r AgentCronRun
		var fired dbTimestamp
		if err := rows.Scan(&r.ID, &r.JobID, &fired, &r.Status, &r.ErrorMsg, &r.WorkerID, &r.WorkerAgent); err != nil {
			return nil, err
		}
		r.FiredAt = fired.Time()
		return &r, nil
	}, q, args...)
}

func scanAgentCronJob(s rowScanner) (*AgentCronJob, error) {
	var j AgentCronJob
	var rolesJSON string
	var enabled, runImmediately, queueWhenOffline, operatorAuthored int
	var created, lastRun dbTimestamp
	err := s.Scan(&j.ID, &j.Name, &j.OwnerConv, &j.TargetKind, &j.TargetConv, &j.GroupID,
		&j.IntervalSeconds, &j.Subject, &j.Body, &enabled, &created,
		&lastRun, &j.LastRunStatus, &j.OwnerAgent, &j.TargetAgent, &j.CronExpr, &j.TargetRole,
		&j.DisabledReason, &runImmediately, &queueWhenOffline, &operatorAuthored,
		&j.ActionKind, &j.SpawnProfile, &rolesJSON, &j.SpawnNameTemplate, &j.SpawnInstructionTemplate,
		&j.SpawnConcurrencyPolicy, &j.SpawnMaxLiveWorkers, &j.SpawnWorkerDeadlineSeconds,
		&j.OwnerPeer, &j.OwnerPeerAgent, &j.BodyWheelID, &j.MadeBy.Peer, &j.MadeBy.Act)
	if err != nil {
		return nil, err
	}
	if j.TargetKind == "" {
		j.TargetKind = CronTargetConv
	}
	if err := json.Unmarshal([]byte(rolesJSON), &j.SpawnRoleRefs); err != nil {
		return nil, fmt.Errorf("decode cron job %d spawn roles: %w", j.ID, err)
	}
	j.Enabled = enabled != 0
	j.RunImmediately = runImmediately != 0
	j.QueueWhenOffline = queueWhenOffline != 0
	j.OperatorAuthored = operatorAuthored != 0
	j.CreatedAt = created.Time()
	j.LastRunAt = lastRun.Time()
	return &j, nil
}

// CountPeerCronJobs counts the cron jobs a linked peer scheduled here; with
// agent set, only those that agent of it scheduled.
func CountPeerCronJobs(peer, agent string) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	q, args := `SELECT COUNT(*) FROM agent_cron_jobs WHERE owner_peer = ?`, []any{peer}
	if agent != "" {
		q, args = q+` AND owner_peer_agent = ?`, append(args, agent)
	}
	var n int
	err = d.QueryRow(q, args...).Scan(&n)
	return n, err
}
