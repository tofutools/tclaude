package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/aboutpic"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
	"github.com/tofutools/tclaude/pkg/claude/common/reflink"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
)

// ErrGroupNotFound is returned by CollectGroupExport when the named
// group does not exist.
var ErrGroupNotFound = errors.New("group not found")

// ErrImportConversationCollision means an import plan became stale after its
// daemon preflight: one of the final conversation ids now belongs to a local
// actor or plain conv_index row. Callers should inspect again and retry so
// archive authority is never attached across conversation identities.
var ErrImportConversationCollision = errors.New("import conversation collision")

// group_export.go is the DB half of per-group export / import. It owns
// the raw SQL that reads every group- and conv-scoped table into a
// groupexport.Export, and the single transaction that writes one back.
//
// The .jsonl files and the on-disk container are NOT this file's
// concern — the daemon's groups_export.go handles file I/O, the conv-id
// collision/remap decision, and path rewriting. This file is given a
// fully-resolved GroupImportPlan and applies it transactionally.
//
// Tables carried (every table keyed to the group or to a member's
// conv-id): agent_groups, agent_group_members, agent_group_owners,
// agent_group_audit, agent_permissions, agents (as enrollments), agent_workdir,
// agent_head_aliases, agent_conv_succession,
// agent_spawn_history, agent_clone_history, agent_cron_jobs,
// agent_cron_runs, agent_messages. Deliberately NOT carried: agent_sudo_grants
// (sudo is temporary, so an export never holds it), conv_index
// and conv_embeddings (rebuilt from the .jsonl on scan), sessions and
// notify_state (live tmux runtime), usage_cache / git_cache (DB-global
// caches), agent_group_links (cross-group — deferred to a future
// multi-group export).

// CollectGroupExport gathers every DB row belonging to the named group
// into a groupexport.Export. The returned Convs carry ConvID, SourceCwd
// and Title only — the daemon fills in the .jsonl Content. Returns an
// error wrapping ErrGroupNotFound when no such group exists.
func CollectGroupExport(name string) (*groupexport.Export, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	g, err := GetAgentGroupByName(name)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, fmt.Errorf("%w: %q", ErrGroupNotFound, name)
	}

	home, _ := os.UserHomeDir()
	exp := &groupexport.Export{
		FormatVersion: groupexport.FormatVersion,
		ExportedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		SchemaVersion: schemaVersion(d),
		SourceGroup:   g.Name,
		SourceHome:    home,
		SourceOS:      runtime.GOOS,
	}
	var groupCreatedAt, groupArchivedAt dbTimestamp

	// --- the group row ---
	// default_model is intentionally NOT selected: the vestigial column was
	// dropped (JOH-220), so a v2 export omits it. exp.Group.DefaultModel
	// stays "" and is left out of the manifest (omitempty).
	var environmentJSON, defaultPrompts string
	var missionRow AgentGroup
	if err := d.QueryRow(`
		SELECT descr, default_context, environment_json, default_prompts, attachment_url, attachment_label,
		       max_members, created_at, archived_at, mission, mission_header, chat_start_channel
		FROM agent_groups WHERE id = ?`, g.ID).Scan(
		&exp.Group.Descr, &exp.Group.DefaultContext,
		&environmentJSON, &defaultPrompts,
		&exp.Group.AttachmentURL, &exp.Group.AttachmentLabel,
		&exp.Group.MaxMembers, &groupCreatedAt, &groupArchivedAt,
		&missionRow.Mission, &missionRow.MissionHeader, &exp.Group.ChatStartChannel); err != nil {
		return nil, fmt.Errorf("collect group row: %w", err)
	}
	// The export format predates the mission split and carries no mission:
	// fold a split group's mission block back into the exported context, so
	// an imported force is briefed with it exactly as before the split (it
	// imports as a legacy group, mission inside its context).
	if block := missionRow.MissionBlock(); block != "" {
		if standing := strings.TrimSpace(exp.Group.DefaultContext); standing != "" {
			exp.Group.DefaultContext = standing + "\n\n" + block
		} else {
			exp.Group.DefaultContext = block
		}
	}
	exp.Group.Environment, err = unmarshalEnvironmentColumn(environmentJSON)
	if err != nil {
		return nil, fmt.Errorf("collect group environment: %w", err)
	}
	exp.Group.DefaultPrompts = UnmarshalPromptRefs(defaultPrompts)
	for _, name := range exp.Group.DefaultPrompts {
		p, err := GetSavedPrompt(name)
		if err != nil {
			return nil, fmt.Errorf("collect saved prompt %q: %w", name, err)
		}
		if p != nil {
			exp.SavedPrompts = append(exp.SavedPrompts, groupexport.SavedPrompt{Name: p.Name, Body: p.Body})
		}
	}
	// The board's setup (options, custom columns), never its tasks.
	if exp.Taskboard, err = groupTaskboardSetupTx(d, g.ID); err != nil {
		return nil, fmt.Errorf("collect board setup: %w", err)
	}
	exp.Group.CreatedAt = exportTimestamp(groupCreatedAt)
	exp.Group.ArchivedAt = exportTimestamp(groupArchivedAt)
	if exp.Group.Permissions, err = collectGroupPermissions(d, g.ID); err != nil {
		return nil, fmt.Errorf("collect group permissions: %w", err)
	}

	// --- group-scoped tables ---
	if exp.Members, err = collectMembers(d, g.ID); err != nil {
		return nil, err
	}
	if exp.Owners, err = collectOwners(d, g.ID); err != nil {
		return nil, err
	}
	if exp.Audit, err = collectAudit(d, g.ID); err != nil {
		return nil, err
	}
	if exp.Messages, err = collectMessages(d, g.ID); err != nil {
		return nil, err
	}
	cronJobs, cronJobIDs, err := collectCronJobs(d, g.ID)
	if err != nil {
		return nil, err
	}
	exp.CronJobs = cronJobs
	if exp.CronRuns, err = collectCronRuns(d, cronJobIDs); err != nil {
		return nil, err
	}

	// --- conv-scoped tables (keyed to the member conv-ids) ---
	convIDs := make([]string, len(exp.Members))
	for i, m := range exp.Members {
		convIDs[i] = m.ConvID
	}
	if exp.Permissions, err = collectPermissions(d, convIDs); err != nil {
		return nil, err
	}
	if exp.Enrollments, err = collectEnrollments(d, convIDs); err != nil {
		return nil, err
	}
	if exp.About, err = collectAbout(d, convIDs); err != nil {
		return nil, err
	}
	if exp.Workdirs, err = collectWorkdirs(d, convIDs); err != nil {
		return nil, err
	}
	if exp.HeadAliases, err = collectHeadAliases(d, convIDs); err != nil {
		return nil, err
	}
	if exp.Successions, err = collectSuccessions(d, convIDs); err != nil {
		return nil, err
	}
	if exp.SpawnHist, err = collectSpawnHist(d, convIDs); err != nil {
		return nil, err
	}
	if exp.CloneHist, err = collectCloneHist(d, convIDs); err != nil {
		return nil, err
	}

	// --- conv stubs (the daemon fills Content / Missing) ---
	exp.Convs = collectConvStubs(d, convIDs)

	return exp, nil
}

func collectGroupPermissions(d *sql.DB, groupID int64) ([]groupexport.GroupPermission, error) {
	rows, err := d.Query(`SELECT slug, scope_json, grant_rule, granted_at, granted_by FROM agent_group_permissions WHERE group_id = ? ORDER BY slug`, groupID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []groupexport.GroupPermission{}
	for rows.Next() {
		var p groupexport.GroupPermission
		var grantedAt dbTimestamp
		if err := rows.Scan(&p.Slug, &p.ScopeJSON, &p.Rule, &grantedAt, &p.GrantedBy); err != nil {
			return nil, err
		}
		p.GrantedAt = exportTimestamp(grantedAt)
		out = append(out, p)
	}
	return out, rows.Err()
}

// inClause builds an "IN (?, ?, …)" fragment plus the matching []any
// args for a slice of conv-ids. Returns ("IN (NULL)", nil) for an empty
// slice — a clause that matches nothing, so a memberless group collects
// cleanly with no special-casing at every call site.
func inClause(ids []string) (string, []any) {
	if len(ids) == 0 {
		return "IN (NULL)", nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return "IN (" + strings.Repeat("?, ", len(ids)-1) + "?)", args
}

func exportTimestamp(value dbTimestamp) string {
	return value.RFC3339Nano()
}

func collectMembers(d *sql.DB, groupID int64) ([]groupexport.Member, error) {
	// Membership is agent-keyed (JOH-26); export each member by its actor's
	// current conv so re-import re-adds it by conv (which re-resolves to an
	// actor on the target).
	rows, err := d.Query(`
		SELECT ag.current_conv_id, m.role, m.descr, m.joined_at
		FROM agent_group_members m JOIN agents ag ON ag.agent_id = m.agent_id
		WHERE m.group_id = ? ORDER BY ag.current_conv_id`, groupID)
	if err != nil {
		return nil, fmt.Errorf("collect members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.Member
	for rows.Next() {
		var m groupexport.Member
		var joinedAt dbTimestamp
		if err := rows.Scan(&m.ConvID, &m.Role, &m.Descr, &joinedAt); err != nil {
			return nil, fmt.Errorf("scan member: %w", err)
		}
		m.JoinedAt = exportTimestamp(joinedAt)
		out = append(out, m)
	}
	return out, rows.Err()
}

func collectOwners(d *sql.DB, groupID int64) ([]groupexport.Owner, error) {
	rows, err := d.Query(`
		SELECT ag.current_conv_id, o.granted_at, o.granted_by
		FROM agent_group_owners o JOIN agents ag ON ag.agent_id = o.agent_id
		WHERE o.group_id = ? ORDER BY ag.current_conv_id`, groupID)
	if err != nil {
		return nil, fmt.Errorf("collect owners: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.Owner
	for rows.Next() {
		var o groupexport.Owner
		var grantedAt dbTimestamp
		if err := rows.Scan(&o.ConvID, &grantedAt, &o.GrantedBy); err != nil {
			return nil, fmt.Errorf("scan owner: %w", err)
		}
		o.GrantedAt = exportTimestamp(grantedAt)
		out = append(out, o)
	}
	return out, rows.Err()
}

func collectAudit(d *sql.DB, groupID int64) ([]groupexport.AuditEntry, error) {
	rows, err := d.Query(`
		SELECT old_name, new_name, by_conv, at
		FROM agent_group_audit WHERE group_id = ? ORDER BY id`, groupID)
	if err != nil {
		return nil, fmt.Errorf("collect audit: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.AuditEntry
	for rows.Next() {
		var a groupexport.AuditEntry
		var at dbTimestamp
		if err := rows.Scan(&a.OldName, &a.NewName, &a.ByConv, &at); err != nil {
			return nil, fmt.Errorf("scan audit: %w", err)
		}
		a.At = exportTimestamp(at)
		out = append(out, a)
	}
	return out, rows.Err()
}

func collectMessages(d *sql.DB, groupID int64) ([]groupexport.Message, error) {
	rows, err := d.Query(`
		SELECT id, from_conv, to_conv, subject, body, created_at, delivered_at,
		       read_at, parent_id, to_recipients, cc_recipients, original_to_conv,
		       EXISTS (SELECT 1 FROM operator_agent_messages o WHERE o.message_id = agent_messages.id)
		FROM agent_messages WHERE group_id = ? AND `+notChatWake+` ORDER BY id`, groupID)
	if err != nil {
		return nil, fmt.Errorf("collect messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.Message
	for rows.Next() {
		var m groupexport.Message
		var createdAt, deliveredAt, readAt dbTimestamp
		if err := rows.Scan(&m.ID, &m.FromConv, &m.ToConv, &m.Subject, &m.Body,
			&createdAt, &deliveredAt, &readAt, &m.ParentID,
			&m.ToRecipients, &m.CcRecipients, &m.OriginalToConv, &m.OperatorAuthored); err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		m.CreatedAt = exportTimestamp(createdAt)
		m.DeliveredAt = exportTimestamp(deliveredAt)
		m.ReadAt = exportTimestamp(readAt)
		out = append(out, m)
	}
	return out, rows.Err()
}

func collectCronJobs(d *sql.DB, groupID int64) ([]groupexport.CronJob, []string, error) {
	// owner/target are agent-keyed (JOH-26 PR3a); resolve each back to its
	// actor's CURRENT conv so the export stays conv-portable. LEFT JOIN +
	// COALESCE keeps a group-target job (target_agent '') or an owner-less job
	// rather than dropping it. A linked peer's jobs belong to the link, not the
	// group: exported, they would come back as this node's own.
	rows, err := d.Query(`
		SELECT j.id, j.name, j.target_kind, COALESCE(ow.current_conv_id, ''), COALESCE(tg.current_conv_id, ''),
		       j.interval_seconds, j.subject, j.body, j.body_wheel_id, j.action_kind,j.spawn_profile,j.spawn_role_refs_json,
		       j.spawn_name_template,j.spawn_instruction_template,j.spawn_concurrency_policy,
		       j.spawn_max_live_workers,j.spawn_worker_deadline_seconds,
		       j.enabled, j.run_immediately, j.queue_when_offline, j.operator_authored, j.created_at, j.last_run_at, j.last_run_status
		FROM agent_cron_jobs j
		LEFT JOIN agents ow ON ow.agent_id = j.owner_agent
		LEFT JOIN agents tg ON tg.agent_id = j.target_agent
		WHERE j.group_id = ? AND j.owner_peer = '' ORDER BY j.id`, groupID)
	if err != nil {
		return nil, nil, fmt.Errorf("collect cron jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.CronJob
	var ids []string
	for rows.Next() {
		var j groupexport.CronJob
		var spawnRolesJSON string
		var createdAt, lastRunAt dbTimestamp
		if err := rows.Scan(&j.ID, &j.Name, &j.TargetKind, &j.OwnerConv, &j.TargetConv,
			&j.IntervalSeconds, &j.Subject, &j.Body, &j.BodyWheelID, &j.ActionKind, &j.SpawnProfile, &spawnRolesJSON,
			&j.SpawnNameTemplate, &j.SpawnInstructionTemplate, &j.SpawnConcurrencyPolicy,
			&j.SpawnMaxLiveWorkers, &j.SpawnWorkerDeadlineSeconds,
			&j.Enabled, &j.RunImmediately, &j.QueueWhenOffline, &j.OperatorAuthored, &createdAt,
			&lastRunAt, &j.LastRunStatus); err != nil {
			return nil, nil, fmt.Errorf("scan cron job: %w", err)
		}
		j.CreatedAt = exportTimestamp(createdAt)
		if err := json.Unmarshal([]byte(spawnRolesJSON), &j.SpawnRoleRefs); err != nil {
			return nil, nil, fmt.Errorf("decode cron job %d spawn roles: %w", j.ID, err)
		}
		if j.ActionKind == CronActionMessage {
			// Keep legacy archives byte-shape-compatible: message is the durable
			// default, so only spawn jobs need the new action payload serialized.
			j.ActionKind = ""
			j.SpawnProfile = ""
			j.SpawnRoleRefs = nil
			j.SpawnNameTemplate = ""
			j.SpawnInstructionTemplate = ""
			j.SpawnConcurrencyPolicy = ""
			j.SpawnMaxLiveWorkers = 0
			j.SpawnWorkerDeadlineSeconds = 0
		}
		j.LastRunAt = exportTimestamp(lastRunAt)
		out = append(out, j)
		ids = append(ids, fmt.Sprintf("%d", j.ID))
	}
	return out, ids, rows.Err()
}

func collectCronRuns(d *sql.DB, jobIDs []string) ([]groupexport.CronRun, error) {
	if len(jobIDs) == 0 {
		return nil, nil
	}
	clause, args := inClause(jobIDs)
	rows, err := d.Query(`
		SELECT job_id, fired_at, status, error_msg
		FROM agent_cron_runs WHERE job_id `+clause+` ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("collect cron runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.CronRun
	for rows.Next() {
		var r groupexport.CronRun
		var firedAt dbTimestamp
		if err := rows.Scan(&r.JobID, &firedAt, &r.Status, &r.ErrorMsg); err != nil {
			return nil, fmt.Errorf("scan cron run: %w", err)
		}
		r.FiredAt = exportTimestamp(firedAt)
		out = append(out, r)
	}
	return out, rows.Err()
}

func collectPermissions(d *sql.DB, convIDs []string) ([]groupexport.Permission, error) {
	clause, args := inClause(convIDs)
	rows, err := d.Query(`
		SELECT ag.current_conv_id, p.slug, p.effect, p.scope_json, p.grant_rule, p.granted_at, p.granted_by
		FROM agent_permissions p JOIN agents ag ON ag.agent_id = p.agent_id
		WHERE ag.current_conv_id `+clause+` ORDER BY ag.current_conv_id, p.slug`, args...)
	if err != nil {
		return nil, fmt.Errorf("collect permissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.Permission
	for rows.Next() {
		var p groupexport.Permission
		var grantedAt dbTimestamp
		if err := rows.Scan(&p.ConvID, &p.Slug, &p.Effect, &p.ScopeJSON, &p.Rule, &grantedAt, &p.GrantedBy); err != nil {
			return nil, fmt.Errorf("scan permission: %w", err)
		}
		p.GrantedAt = exportTimestamp(grantedAt)
		out = append(out, p)
	}
	return out, rows.Err()
}

// collectEnrollments emits one Enrollment record per exported member conv,
// sourced from the actor layer (JOH-26 PR3c removed agent_enrollment). The
// archive keeps the legacy `enrollments` shape for cross-version compatibility:
// an older importer still reads it into agent_enrollment, and a current importer
// translates it back onto the actor. Actor facts (created_via, retire state,
// pending_name) are carried on the actor's CURRENT conv.
func collectEnrollments(d *sql.DB, convIDs []string) ([]groupexport.Enrollment, error) {
	clause, args := inClause(convIDs)
	rows, err := d.Query(`
		SELECT ac.conv_id, ag.created_at, ag.created_via, ag.retired_at,
		       ag.retired_by, ag.retire_reason, ag.pending_name
		FROM agent_conversations ac
		JOIN agents ag ON ag.agent_id = ac.agent_id
		WHERE ac.conv_id `+clause+` ORDER BY ac.conv_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("collect enrollments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.Enrollment
	for rows.Next() {
		var e groupexport.Enrollment
		var enrolledAt, retiredAt dbTimestamp
		if err := rows.Scan(&e.ConvID, &enrolledAt, &e.EnrolledVia, &retiredAt,
			&e.RetiredBy, &e.RetireReason, &e.PendingName); err != nil {
			return nil, fmt.Errorf("scan enrollment: %w", err)
		}
		e.EnrolledAt = exportTimestamp(enrolledAt)
		e.RetiredAt = exportTimestamp(retiredAt)
		out = append(out, e)
	}
	return out, rows.Err()
}

func collectWorkdirs(d *sql.DB, convIDs []string) ([]groupexport.Workdir, error) {
	clause, args := inClause(convIDs)
	rows, err := d.Query(`
		SELECT conv_id, updated_at
		FROM agent_workdir WHERE conv_id `+clause+` ORDER BY conv_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("collect workdirs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.Workdir
	for rows.Next() {
		var w groupexport.Workdir
		var updatedAt dbTimestamp
		if err := rows.Scan(&w.ConvID, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan workdir: %w", err)
		}
		w.UpdatedAt = exportTimestamp(updatedAt)
		out = append(out, w)
	}
	return out, rows.Err()
}

func collectHeadAliases(d *sql.DB, convIDs []string) ([]groupexport.HeadAlias, error) {
	clause, args := inClause(convIDs)
	rows, err := d.Query(`
		SELECT handle, anchor_conv_id, created_at, by_conv
		FROM agent_head_aliases WHERE anchor_conv_id `+clause+` ORDER BY handle`, args...)
	if err != nil {
		return nil, fmt.Errorf("collect head aliases: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.HeadAlias
	for rows.Next() {
		var h groupexport.HeadAlias
		var createdAt dbTimestamp
		if err := rows.Scan(&h.Handle, &h.AnchorConvID, &createdAt, &h.ByConv); err != nil {
			return nil, fmt.Errorf("scan head alias: %w", err)
		}
		h.CreatedAt = exportTimestamp(createdAt)
		out = append(out, h)
	}
	return out, rows.Err()
}

func collectSuccessions(d *sql.DB, convIDs []string) ([]groupexport.Succession, error) {
	clause, args := inClause(convIDs)
	// A succession is in scope if EITHER endpoint is a member conv —
	// the member may be the reincarnated-from or the reincarnated-to.
	rows, err := d.Query(`
		SELECT old_conv_id, new_conv_id, reason, succeeded_at
		FROM agent_conv_succession
		WHERE old_conv_id `+clause+` OR new_conv_id `+clause+`
		ORDER BY old_conv_id`, append(args, args...)...)
	if err != nil {
		return nil, fmt.Errorf("collect successions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.Succession
	for rows.Next() {
		var s groupexport.Succession
		var succeededAt dbTimestamp
		if err := rows.Scan(&s.OldConvID, &s.NewConvID, &s.Reason, &succeededAt); err != nil {
			return nil, fmt.Errorf("scan succession: %w", err)
		}
		s.SucceededAt = exportTimestamp(succeededAt)
		out = append(out, s)
	}
	return out, rows.Err()
}

func collectSpawnHist(d *sql.DB, convIDs []string) ([]groupexport.SpawnHist, error) {
	clause, args := inClause(convIDs)
	// spawner is agent-keyed (JOH-26 PR3a); resolve to the actor's current conv
	// and filter against the member conv set (current convs), mirroring
	// collectPermissions.
	rows, err := d.Query(`
		SELECT ag.current_conv_id, h.spawned_at
		FROM agent_spawn_history h JOIN agents ag ON ag.agent_id = h.spawner_agent_id
		WHERE ag.current_conv_id `+clause+` ORDER BY h.spawned_at`, args...)
	if err != nil {
		return nil, fmt.Errorf("collect spawn history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.SpawnHist
	for rows.Next() {
		var s groupexport.SpawnHist
		var spawnedAt dbTimestamp
		if err := rows.Scan(&s.SpawnerConvID, &spawnedAt); err != nil {
			return nil, fmt.Errorf("scan spawn history: %w", err)
		}
		s.SpawnedAt = exportTimestamp(spawnedAt)
		out = append(out, s)
	}
	return out, rows.Err()
}

func collectCloneHist(d *sql.DB, convIDs []string) ([]groupexport.CloneHist, error) {
	clause, args := inClause(convIDs)
	// source is agent-keyed (JOH-26 PR3a); resolve to the actor's current conv
	// and filter against the member conv set, mirroring collectPermissions.
	rows, err := d.Query(`
		SELECT ag.current_conv_id, h.cloned_at
		FROM agent_clone_history h JOIN agents ag ON ag.agent_id = h.source_agent_id
		WHERE ag.current_conv_id `+clause+` ORDER BY h.cloned_at`, args...)
	if err != nil {
		return nil, fmt.Errorf("collect clone history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []groupexport.CloneHist
	for rows.Next() {
		var c groupexport.CloneHist
		var clonedAt dbTimestamp
		if err := rows.Scan(&c.SourceConvID, &clonedAt); err != nil {
			return nil, fmt.Errorf("scan clone history: %w", err)
		}
		c.ClonedAt = exportTimestamp(clonedAt)
		out = append(out, c)
	}
	return out, rows.Err()
}

// collectConvStubs builds one Conv per member conv-id, filling SourceCwd
// and Title from conv_index where a row exists. Content and Missing are
// left for the daemon, which locates and reads the .jsonl. A member with
// no conv_index row still gets a stub (empty SourceCwd / Title) — the
// daemon resolves it from disk.
func collectConvStubs(d *sql.DB, convIDs []string) []groupexport.Conv {
	out := make([]groupexport.Conv, 0, len(convIDs))
	for _, id := range convIDs {
		c := groupexport.Conv{ConvID: id}
		var cwd, title string
		if err := d.QueryRow(`
			SELECT project_path, custom_title FROM conv_index WHERE conv_id = ?`, id).
			Scan(&cwd, &title); err == nil {
			c.SourceCwd = cwd
			c.Title = title
		}
		out = append(out, c)
	}
	return out
}

// GroupImportPlan is the fully-resolved input to ImportGroup. The daemon
// builds it: it has decided the target group name, resolved the target
// directory, and detected which member conv-ids collide locally — so
// ConvRemap maps EVERY source member conv-id to its final id (identity
// when there is no collision, a freshly minted id when there is).
type GroupImportPlan struct {
	Export *groupexport.Export
	// By is who asks for the import: its schedules get the mark of a linked machine.
	By         ChangeBy
	TargetName string            // resolved group name (--as value, or the source name)
	TargetCwd  string            // absolute --into path; every imported path column is set to this
	ConvRemap  map[string]string // imported conv/succession id → final conv-id
	// ClaimedConversationPaths proves the daemon exclusively created these
	// exact destinations before this transaction. A live conv monitor may have
	// indexed such a path already; no other indexed path is accepted.
	ClaimedConversationPaths map[string]string // final conv-id → exact O_EXCL-created destination path
	// InstalledConversations are final conv-ids a harness's own history
	// import minted and indexed for this import, so their conv_index rows
	// are this import's, not a collision.
	InstalledConversations map[string]bool
	// MemberPostures is the launch posture each member takes on this node,
	// keyed by final conv-id. Nothing in an archive supplies it: the daemon
	// resolves it, and it commits with the members so that no imported member
	// can exist with only the baseline to resume on.
	MemberPostures map[string]GroupImportMemberPosture
	ByConv         string // caller conv-id for the audit log ("" = human)
	// CanonicalizePermissionScope is supplied by the daemon, which owns the
	// permission registry. ImportGroup requires it for every non-empty archived
	// scope so direct DB callers cannot bypass registry and selector validation.
	CanonicalizePermissionScope func(slug, raw string) (string, error)
}

// GroupImportMemberPosture is one imported member's launch posture.
type GroupImportMemberPosture struct {
	// AgentID, when set, is the identity the member's actor takes, for state
	// installed before this transaction. Empty mints one.
	AgentID  string
	Relaunch AgentRelaunchProfile
	// Sandbox gets the new group as its resolution group here, because the
	// group does not exist until this transaction creates it.
	Sandbox sandboxpolicy.Snapshot
	// ResumeIn, when set, is the folder in which the conversation starts here, whatever its
	// history says.
	ResumeIn string
	// Harness goes with ResumeIn.
	Harness string
}

// GroupImportResult summarises a completed import.
type GroupImportResult struct {
	GroupID            int64
	GroupName          string
	AgentCount         int
	MessageCount       int
	HeadAliasesSkipped []string // handles skipped because they already existed locally
	PromptsImported    []string // embedded saved prompts created here
	PromptsKeptLocal   []string // embedded saved prompts whose local same-named version differs and was kept
	PromptsDropped     []string // default-prompt names neither embedded nor present here
	ChatRenamed        []string // chat channels that got another name, "old as new"
}

// ImportGroup applies a GroupImportPlan in a single transaction: it
// creates the group and inserts every carried row, remapping conv-ids
// through plan.ConvRemap and setting every path column to plan.TargetCwd.
// The agent_transfer_log row is written inside the same transaction, so a
// rollback leaves no trace — no group, no rows, no log entry.
//
// It does NOT touch the filesystem; the daemon stages and moves the
// .jsonl files around this call.
func ImportGroup(plan GroupImportPlan) (*GroupImportResult, error) {
	if plan.Export == nil {
		return nil, errors.New("ImportGroup: nil export")
	}
	attachmentURL, attachmentLabel, err := reflink.NormalizeOptional(
		plan.Export.Group.AttachmentURL, plan.Export.Group.AttachmentLabel)
	if err != nil {
		return nil, fmt.Errorf("ImportGroup: invalid group attachment: %w", err)
	}
	plan.Export.Group.AttachmentURL, plan.Export.Group.AttachmentLabel = attachmentURL, attachmentLabel
	d, err := Open()
	if err != nil {
		return nil, err
	}
	pictures := importedPictures(plan.Export)
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := requirePeerTrustTx(tx, plan.By); err != nil {
		return nil, err
	}
	c := &importCtx{tx: tx, plan: plan, exp: plan.Export, pictures: pictures}
	if err := c.run(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("import commit: %w", err)
	}
	committed = true
	if plan.Export.Chat != nil {
		chatReadChanges.Add(1)
		chatChanged()
	}
	return &GroupImportResult{
		GroupID:            c.newGroupID,
		GroupName:          plan.TargetName,
		AgentCount:         len(plan.Export.Members),
		MessageCount:       len(plan.Export.Messages),
		HeadAliasesSkipped: c.skippedAliases,
		PromptsImported:    c.promptsImported,
		PromptsKeptLocal:   c.promptsKept,
		PromptsDropped:     c.promptsDropped,
		ChatRenamed:        c.chatRenamed,
	}, nil
}

// importCtx threads the open transaction, the plan, and the running
// group-id through the per-table insert steps.
type importCtx struct {
	tx             *sql.Tx
	plan           GroupImportPlan
	exp            *groupexport.Export
	newGroupID     int64
	skippedAliases []string
	// Saved-prompt outcomes of defaultPrompts, reported to the operator.
	promptsImported, promptsKept, promptsDropped []string
	chatRenamed                                  []string
	// pictures are the agents' own, by conversation in the export.
	pictures map[string]*aboutpic.Pictures
	// createdActors tracks the actor ids freshly minted by THIS import, so the
	// enrollment metadata replay only restores archived facts (created_at,
	// pending_name, retire triple) onto rows this import created — never onto a
	// pre-existing local actor. Collision detection remaps every locally-present
	// conv to a fresh id, so in practice every resolved actor is import-created;
	// this guard makes that invariant load-bearing rather than incidental, and
	// closes the check/import TOCTOU window where a conv could appear locally
	// between the daemon's pre-flight scan and this transaction.
	createdActors map[string]bool
}

func (c *importCtx) permissionScope(slug, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if c.plan.CanonicalizePermissionScope == nil {
		return "", errors.New("permission scope validation is required")
	}
	canonical, err := c.plan.CanonicalizePermissionScope(slug, raw)
	if err != nil {
		return "", err
	}
	return canonical, nil
}

// ensureActor resolves (allocating when absent) the actor owning conv, recording
// in createdActors whether THIS import minted it. All import steps that touch an
// actor route through here so that by the time enrollments() replays archived
// metadata, createdActors is complete — see the importCtx.createdActors note.
func (c *importCtx) ensureActor(conv, via string) (string, error) {
	if ImportedSender(conv) {
		return "", fmt.Errorf("%q is no conversation", conv)
	}
	pre, err := c.checkConversationCollision(conv)
	if err != nil {
		return "", err
	}
	agentID, err := ensureAgentWithIDForConvTx(c.tx, conv, via, c.plan.MemberPostures[conv].AgentID)
	if err != nil {
		return "", err
	}
	if pre == "" && agentID != "" {
		if c.createdActors == nil {
			c.createdActors = map[string]bool{}
		}
		c.createdActors[agentID] = true
	}
	return agentID, nil
}

func (c *importCtx) checkConversationCollision(conv string) (string, error) {
	pre, err := agentIDForConvTx(c.tx, conv)
	if err != nil {
		return "", err
	}
	if pre != "" && !c.createdActors[pre] {
		// Production preflight remaps every actor already present locally. If
		// one appears before this IMMEDIATE import transaction begins, attaching
		// archive authority to that unrelated actor would cross identities (and
		// could revive authority on a retired actor after reinstatement). Abort
		// the whole import instead; the caller can inspect again and retry with a
		// fresh remap.
		return "", fmt.Errorf("%w: actor collision for conv %s", ErrImportConversationCollision, conv)
	}
	if pre == "" {
		// conv_index is the SQLite source of truth for ordinary local
		// conversations that have not enrolled as agents. Check it inside the
		// same IMMEDIATE transaction that will mint the imported actor. Only the
		// exact destination already claimed O_EXCL by this import may be its own
		// live-monitor row; an indexed conversation under any other path aborts.
		var indexedPath string
		err := c.tx.QueryRow(`SELECT full_path FROM conv_index WHERE conv_id = ?`, conv).Scan(&indexedPath)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("check conversation index for %s: %w", conv, err)
		}
		claimedPath, claimed := c.plan.ClaimedConversationPaths[conv]
		if err == nil && !c.plan.InstalledConversations[conv] && (!claimed || indexedPath != claimedPath) {
			return "", fmt.Errorf("%w: indexed conv %s", ErrImportConversationCollision, conv)
		}
	}
	return pre, nil
}

// rc remaps a single conv-id through the plan (identity when absent).
func (c *importCtx) rc(id string) string {
	if v, ok := c.plan.ConvRemap[id]; ok {
		return v
	}
	return id
}

// rl remaps the conv-ids in a recipient list (to_recipients /
// cc_recipients). A JSON list is decoded, remapped id by id and encoded
// again, so an id written with JSON escapes cannot slip past the remap and
// decode, on insert, to a local conversation outside the file. Anything else
// falls back to substring replacement: conv-ids are 36-char UUIDs, so a plain
// replace cannot mis-hit.
func (c *importCtx) rl(s string) string {
	var ids []string
	if strings.TrimSpace(s) != "" && json.Unmarshal([]byte(s), &ids) == nil {
		for i, id := range ids {
			ids[i] = c.rc(id)
		}
		if out, err := json.Marshal(ids); err == nil {
			return string(out)
		}
	}
	for old, fresh := range c.plan.ConvRemap {
		if old != fresh && old != "" {
			s = strings.ReplaceAll(s, old, fresh)
		}
	}
	return s
}

// taskboard gives the new group the file's board setup, which the daemon
// checked (or took out, when the import leaves it out).
func (c *importCtx) taskboard() error {
	return applyGroupTaskboardSetupTx(c.tx, c.newGroupID, c.exp.Taskboard, "import", time.Now())
}

func (c *importCtx) run() error {
	// Re-check the target name inside the transaction — closes the
	// window between the daemon's pre-flight check and this insert.
	var exists int
	if err := c.tx.QueryRow(`SELECT COUNT(*) FROM agent_groups WHERE name = ?`,
		c.plan.TargetName).Scan(&exists); err != nil {
		return fmt.Errorf("import: check name: %w", err)
	}
	if exists > 0 {
		return fmt.Errorf("%w: %q", ErrGroupNameTaken, c.plan.TargetName)
	}

	if err := c.group(); err != nil {
		return err
	}
	for _, step := range []func() error{
		c.members, c.owners, c.audit, c.permissions, c.enrollments, c.about,
		c.workdirs, c.headAliases, c.successions,
		c.spawnHist, c.cloneHist, c.cronJobsAndRuns, c.messages,
		c.transferLog, c.backfillAgentCompanions, c.scrubRetiredActorAuthority,
		c.memberPostures, c.taskboard, c.chat,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// memberPostures records each member's launch posture on its actor.
func (c *importCtx) memberPostures() error {
	for conv, posture := range c.plan.MemberPostures {
		if posture.ResumeIn != "" {
			relaunch := posture.Relaunch
			if err := setConversationResumeProfile(c.tx, conv, ConversationResumeProfile{
				Version: RelaunchProfileVersion, Harness: posture.Harness, Cwd: posture.ResumeIn, FallbackRelaunch: &relaunch,
			}); err != nil {
				return fmt.Errorf("import: record where a member starts: %w", err)
			}
		}
		agentID, err := agentIDForConvTx(c.tx, conv)
		if err != nil {
			return fmt.Errorf("import: member posture actor: %w", err)
		}
		if agentID == "" {
			// A conversation no member owns: nothing launches it as an agent.
			continue
		}
		relaunch, err := encodeRelaunchProfile(posture.Relaunch)
		if err != nil {
			return fmt.Errorf("import: encode member posture: %w", err)
		}
		snapshot := posture.Sandbox
		snapshot.ResolutionGroupID = c.newGroupID
		sandbox, err := marshalEffectiveSandboxSnapshot(&snapshot)
		if err != nil {
			return fmt.Errorf("import: encode member sandbox: %w", err)
		}
		if _, err := c.tx.Exec(
			`UPDATE agents SET relaunch_profile = ?, effective_sandbox_config = ? WHERE agent_id = ?`,
			relaunch, sandbox, agentID); err != nil {
			return fmt.Errorf("import: record member posture: %w", err)
		}
	}
	return nil
}

// scrubRetiredActorAuthority preserves archived retirement metadata without
// reviving any authority rows carried by an old/inconsistent export. Only
// actors minted by this import are eligible; pre-existing actor collisions are
// rejected by ensureActor before any row can attach. The whole scrub shares the
// import transaction, so failure rolls back the group and every imported row.
func (c *importCtx) scrubRetiredActorAuthority() error {
	now := dbTime(time.Now().UTC())
	for agentID := range c.createdActors {
		var retiredAt dbTimestamp
		if err := c.tx.QueryRow(`SELECT retired_at FROM agents WHERE agent_id = ?`, agentID).Scan(&retiredAt); err != nil {
			return fmt.Errorf("import: inspect actor retirement: %w", err)
		}
		if !retiredAt.valid {
			continue
		}
		for _, stmt := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM agent_group_owners WHERE agent_id = ?`, []any{agentID}},
			{`DELETE FROM agent_group_members WHERE agent_id = ?`, []any{agentID}},
			{`DELETE FROM agent_permissions WHERE agent_id = ? AND effect <> ?`, []any{agentID, PermEffectDeny}},
			{`DELETE FROM agent_retained_group_permissions WHERE agent_id = ?`, []any{agentID}},
			{`UPDATE agent_sudo_grants SET revoked_at = ? WHERE agent_id = ? AND revoked_at IS NULL`, []any{now, agentID}},
			{`UPDATE agent_cron_jobs SET enabled = 0, disabled_reason = ? WHERE owner_agent = ? AND enabled = 1`, []any{CronDisabledReasonAgentRetired, agentID}},
			// Same scrub for standing orders: an import must not be able to
			// introduce an ACTIVE high-authority instruction owned by an actor
			// that is already retired in the importing database.
			{`UPDATE agent_standing_orders SET enabled = 0, disabled_reason = ?, row_version = row_version + 1, updated_at = ? WHERE owner_agent = ? AND enabled = 1`, []any{StandingDisabledReasonAgentRetired, now, agentID}},
		} {
			if _, err := c.tx.Exec(stmt.query, stmt.args...); err != nil {
				return fmt.Errorf("import: scrub retired actor authority: %w", err)
			}
		}
	}
	return nil
}

// backfillAgentCompanions fills the v77 agent_id companion columns on the
// just-imported rows, run after every carried table is present and enrollments() has
// rebuilt agent_conversations (the resolution spine) under the import's remapped
// conv-ids. Mirrors the v76 message-import derivation, generalised to every v77
// companion. onlyEmpty=true keeps it additive — it never blanks a pre-existing
// local row whose actor has since been unmapped.
func (c *importCtx) backfillAgentCompanions() error {
	for _, spec := range v77AgentColumns {
		if _, err := c.tx.Exec(backfillAgentColSQL(spec.table, spec.agentCol, spec.convCols, true)); err != nil {
			return fmt.Errorf("import: backfill %s.%s: %w", spec.table, spec.agentCol, err)
		}
	}
	return nil
}

func (c *importCtx) group() error {
	g := c.exp.Group
	environmentJSON, err := marshalEnvironmentColumn(g.Environment)
	if err != nil {
		return fmt.Errorf("import: group environment: %w", err)
	}
	createdAt := g.CreatedAt
	if createdAt == "" {
		createdAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	// default_model is not inserted: the vestigial column was dropped
	// (JOH-220). A pre-v2 archive that still carried one is handled by
	// legacyDefaultModelProfile below, which synthesizes a default spawn
	// profile from it rather than resurrecting the column.
	res, err := c.tx.Exec(`
		INSERT INTO agent_groups
			(name, descr, default_cwd, default_context, environment_json, attachment_url,
			 attachment_label, max_members, created_at, archived_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.plan.TargetName, g.Descr, c.plan.TargetCwd, g.DefaultContext,
		environmentJSON, g.AttachmentURL, g.AttachmentLabel, g.MaxMembers, requiredImportDBTime(createdAt), nullableDBTimeText(g.ArchivedAt))
	if err != nil {
		return fmt.Errorf("import: create group: %w", err)
	}
	if c.newGroupID, err = res.LastInsertId(); err != nil {
		return fmt.Errorf("import: group id: %w", err)
	}
	for _, permission := range g.Permissions {
		scopeJSON, err := c.permissionScope(permission.Slug, permission.ScopeJSON)
		if err != nil {
			return fmt.Errorf("import: group permission %q scope: %w", permission.Slug, err)
		}
		grantedAt := permission.GrantedAt
		if grantedAt == "" {
			grantedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		if _, err := c.tx.Exec(`INSERT OR IGNORE INTO agent_group_permissions
			(group_id, slug, granted_at, granted_by, scope_json, grant_rule) VALUES (?, ?, ?, ?, ?, ?)`,
			c.newGroupID, permission.Slug, requiredImportDBTime(grantedAt), permission.GrantedBy, scopeJSON, GrantRule(permission.Rule).forScope(scopeJSON)); err != nil {
			return fmt.Errorf("import: group permission %q: %w", permission.Slug, err)
		}
	}
	if err := c.defaultPrompts(); err != nil {
		return err
	}
	if g.ChatStartChannel == ChatStartNone {
		// A channel's id is set with the chat that brings the channel.
		if err := c.chatStartChannel(ChatStartNone); err != nil {
			return err
		}
	}
	return c.legacyDefaultModelProfile()
}

func (c *importCtx) chatStartChannel(channel string) error {
	if _, err := c.tx.Exec(`UPDATE agent_groups SET chat_start_channel = ? WHERE id = ?`, channel, c.newGroupID); err != nil {
		return fmt.Errorf("import: group's channel for new agents: %w", err)
	}
	return nil
}

// defaultPrompts restores the group's saved-prompt defaults: embedded prompts
// missing here are created, a local prompt of the same name is kept as is, and
// a reference that resolves to neither is dropped.
func (c *importCtx) defaultPrompts() error {
	bodies := map[string]string{}
	for _, p := range c.exp.SavedPrompts {
		bodies[p.Name] = p.Body
	}
	kept := []string{}
	for _, name := range normalizeProfileRoleRefs(c.exp.Group.DefaultPrompts, "") {
		var local string
		err := c.tx.QueryRow(`SELECT body FROM saved_prompts WHERE name = ?`, name).Scan(&local)
		switch {
		case err == nil:
			if body, ok := bodies[name]; ok && body != local {
				c.promptsKept = append(c.promptsKept, name)
			}
		case errors.Is(err, sql.ErrNoRows):
			body, ok := bodies[name]
			if !ok {
				c.promptsDropped = append(c.promptsDropped, name)
				continue
			}
			if _, err := c.tx.Exec(`INSERT INTO saved_prompts (name, body) VALUES (?, ?)`, name, body); err != nil {
				return fmt.Errorf("import: saved prompt %q: %w", name, err)
			}
			c.promptsImported = append(c.promptsImported, name)
		default:
			return fmt.Errorf("import: saved prompt %q: %w", name, err)
		}
		kept = append(kept, name)
	}
	if len(kept) == 0 {
		return nil
	}
	if _, err := c.tx.Exec(`UPDATE agent_groups SET default_prompts = ? WHERE id = ?`, MarshalPromptRefs(kept), c.newGroupID); err != nil {
		return fmt.Errorf("import: group default prompts: %w", err)
	}
	return nil
}

func requiredImportDBTime(value string) any {
	if value == "" {
		return dbTime(time.Now().UTC())
	}
	return dbTimeText(value)
}

// legacyDefaultModelProfile preserves the spawn default of a PRE-v2
// (format v1) archive. Such an archive carries the retired per-group
// default_model (JOH-220); the current schema has no column for it, so the
// importer turns a non-empty value into a synthesized claude spawn profile
// — mirroring the v62 forward migration — and points the freshly imported
// group's default_profile at it, so the older export's effective spawn
// default does not silently regress. A v2 export leaves DefaultModel "",
// making this a no-op. The synthesized profile name is deduped against
// existing profiles, so a re-import (or a name already taken by a real
// profile) takes a numeric suffix instead of colliding.
func (c *importCtx) legacyDefaultModelProfile() error {
	model := strings.TrimSpace(c.exp.Group.DefaultModel)
	if model == "" {
		return nil
	}
	name, err := uniqueSpawnProfileName(c.tx, "group-default-"+c.plan.TargetName)
	if err != nil {
		return fmt.Errorf("import: pick legacy default-model profile name: %w", err)
	}
	now := dbTime(time.Now().UTC())
	// harness 'claude': a legacy default_model passed the Claude-only model
	// gate by construction. Only name/harness/model are set; every other
	// field takes its column default.
	res, err := c.tx.Exec(
		`INSERT INTO spawn_profiles (name, harness, model, created_at, updated_at)
		 VALUES (?, 'claude', ?, ?, ?)`,
		name, model, now, now)
	if err != nil {
		return fmt.Errorf("import: synthesize legacy default-model profile: %w", err)
	}
	profileID, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("import: synthesized profile id: %w", err)
	}
	if _, err := c.tx.Exec(
		`UPDATE agent_groups SET default_profile = ?, default_profile_id = ? WHERE id = ?`,
		name, profileID, c.newGroupID); err != nil {
		return fmt.Errorf("import: point group at legacy default-model profile: %w", err)
	}
	return nil
}

func (c *importCtx) members() error {
	for _, m := range c.exp.Members {
		conv := c.rc(m.ConvID)
		agentID, err := c.ensureActor(conv, "import")
		if err != nil {
			return fmt.Errorf("import: member %s actor: %w", m.ConvID, err)
		}
		if _, err := c.tx.Exec(`
			INSERT INTO agent_group_members (group_id, agent_id, role, descr, joined_at)
			VALUES (?, ?, ?, ?, ?)`,
			c.newGroupID, agentID, m.Role, m.Descr, requiredImportDBTime(m.JoinedAt)); err != nil {
			return fmt.Errorf("import: member %s: %w", m.ConvID, err)
		}
	}
	return nil
}

func (c *importCtx) owners() error {
	for _, o := range c.exp.Owners {
		conv := c.rc(o.ConvID)
		agentID, err := c.ensureActor(conv, "import")
		if err != nil {
			return fmt.Errorf("import: owner %s actor: %w", o.ConvID, err)
		}
		if _, err := c.tx.Exec(`
			INSERT INTO agent_group_owners (group_id, agent_id, granted_at, granted_by)
			VALUES (?, ?, ?, ?)`,
			c.newGroupID, agentID, requiredImportDBTime(o.GrantedAt), o.GrantedBy); err != nil {
			return fmt.Errorf("import: owner %s: %w", o.ConvID, err)
		}
	}
	return nil
}

func (c *importCtx) audit() error {
	for _, a := range c.exp.Audit {
		if _, err := c.tx.Exec(`
			INSERT INTO agent_group_audit (group_id, old_name, new_name, by_conv, at)
			VALUES (?, ?, ?, ?, ?)`,
			c.newGroupID, a.OldName, a.NewName, c.rc(a.ByConv), requiredImportDBTime(a.At)); err != nil {
			return fmt.Errorf("import: audit row: %w", err)
		}
	}
	return nil
}

func (c *importCtx) permissions() error {
	for _, p := range c.exp.Permissions {
		scopeJSON, err := c.permissionScope(p.Slug, p.ScopeJSON)
		if err != nil {
			return fmt.Errorf("import: permission %s/%s scope: %w", p.ConvID, p.Slug, err)
		}
		if p.Effect == PermEffectDeny && scopeJSON != "" {
			return fmt.Errorf("import: deny permission %s/%s cannot carry a scope", p.ConvID, p.Slug)
		}
		conv := c.rc(p.ConvID)
		agentID, err := c.ensureActor(conv, "import")
		if err != nil {
			return fmt.Errorf("import: permission %s/%s actor: %w", p.ConvID, p.Slug, err)
		}
		if _, err := c.tx.Exec(`
			INSERT INTO agent_permissions (agent_id, slug, effect, granted_at, granted_by, scope_json, grant_rule)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			agentID, p.Slug, p.Effect, requiredImportDBTime(p.GrantedAt), p.GrantedBy, scopeJSON, GrantRule(p.Rule).forScope(scopeJSON)); err != nil {
			return fmt.Errorf("import: permission %s/%s: %w", p.ConvID, p.Slug, err)
		}
	}
	return nil
}

// enrollments translates the archive's legacy enrollment records onto the actor
// layer (JOH-26 PR3c). Each becomes an ensure-actor plus a carry of the actor
// facts the membership/permission imports don't cover: the spawn-time
// pending_name and, defensively, any retire state. ensureAgentForConvTx is
// idempotent, so it composes with the actor the members/permissions imports
// already created for this conv.
func (c *importCtx) enrollments() error {
	for _, e := range c.exp.Enrollments {
		conv := c.rc(e.ConvID)
		via := e.EnrolledVia
		if via == "" {
			via = "import"
		}
		agentID, err := c.ensureActor(conv, via)
		if err != nil {
			return fmt.Errorf("import: enrollment %s actor: %w", e.ConvID, err)
		}
		// Restore the archived actor facts onto the row — but ONLY when this
		// import minted it. ensureActor (and the members import before it) stamp
		// `now` / "import" for a freshly-created actor, so the archived
		// created_at / pending_name / retire triple are authoritative for it.
		// For a pre-existing local actor — reachable only via the check/import
		// TOCTOU, since collision detection remaps every locally-present conv to a
		// fresh id — these UPDATEs would clobber live metadata, so skip them.
		if !c.createdActors[agentID] {
			continue
		}
		if e.EnrolledAt != "" {
			if _, err := c.tx.Exec(`UPDATE agents SET created_at = ? WHERE agent_id = ?`,
				requiredImportDBTime(e.EnrolledAt), agentID); err != nil {
				return fmt.Errorf("import: enrollment %s created_at: %w", e.ConvID, err)
			}
		}
		if e.PendingName != "" {
			if _, err := c.tx.Exec(`UPDATE agents SET pending_name = ? WHERE agent_id = ?`,
				e.PendingName, agentID); err != nil {
				return fmt.Errorf("import: enrollment %s pending_name: %w", e.ConvID, err)
			}
		}
		if e.RetiredAt != "" {
			if _, err := c.tx.Exec(`UPDATE agents
				SET retired_at = ?, retired_by = ?, retire_reason = ? WHERE agent_id = ?`,
				requiredImportDBTime(e.RetiredAt), e.RetiredBy, e.RetireReason, agentID); err != nil {
				return fmt.Errorf("import: enrollment %s retire: %w", e.ConvID, err)
			}
		}
	}
	return nil
}

func (c *importCtx) workdirs() error {
	// Every imported agent's working directory is the import target —
	// the source machine's path is deliberately discarded. worktree_root
	// and branch are cleared: the import does not recreate worktrees.
	for _, w := range c.exp.Workdirs {
		if _, err := c.tx.Exec(`
			INSERT INTO agent_workdir (conv_id, dir, updated_at, worktree_root, branch)
			VALUES (?, ?, ?, '', '')`,
			c.rc(w.ConvID), c.plan.TargetCwd, requiredImportDBTime(w.UpdatedAt)); err != nil {
			return fmt.Errorf("import: workdir %s: %w", w.ConvID, err)
		}
	}
	return nil
}

func (c *importCtx) headAliases() error {
	// agent_head_aliases.handle is a global primary key and a
	// human-meaningful name. Per the import's naming rule — conv-ids are
	// mechanical (silently remapped), names are not — a handle that
	// already exists locally is NOT silently renamed: the row is skipped
	// (INSERT OR IGNORE) and reported. The imported agent works fine
	// without its handle alias; the human can re-point it.
	for _, h := range c.exp.HeadAliases {
		res, err := c.tx.Exec(`
			INSERT OR IGNORE INTO agent_head_aliases
				(handle, anchor_conv_id, created_at, by_conv)
			VALUES (?, ?, ?, ?)`,
			h.Handle, c.rc(h.AnchorConvID), requiredImportDBTime(h.CreatedAt), c.rc(h.ByConv))
		if err != nil {
			return fmt.Errorf("import: head alias %s: %w", h.Handle, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			c.skippedAliases = append(c.skippedAliases, h.Handle)
		}
	}
	return nil
}

func (c *importCtx) successions() error {
	// old_conv_id is the table's primary key; a non-remapped endpoint
	// could already have a succession row locally — INSERT OR IGNORE
	// keeps the import all-or-nothing-safe without a hard failure.
	for _, s := range c.exp.Successions {
		oldConv, newConv := c.rc(s.OldConvID), c.rc(s.NewConvID)
		if _, err := c.checkConversationCollision(oldConv); err != nil {
			return fmt.Errorf("import: succession %s old endpoint: %w", s.OldConvID, err)
		}
		if _, err := c.checkConversationCollision(newConv); err != nil {
			return fmt.Errorf("import: succession %s new endpoint: %w", s.NewConvID, err)
		}
		if _, err := c.tx.Exec(`
			INSERT OR IGNORE INTO agent_conv_succession
				(old_conv_id, new_conv_id, reason, succeeded_at)
			VALUES (?, ?, ?, ?)`,
			oldConv, newConv, s.Reason, requiredImportDBTime(s.SucceededAt)); err != nil {
			return fmt.Errorf("import: succession %s: %w", s.OldConvID, err)
		}
	}
	return nil
}

func (c *importCtx) spawnHist() error {
	// History is keyed on the spawner's actor (JOH-26 PR3a); resolve the
	// remapped conv to its agent, mirroring members()/permissions().
	for _, s := range c.exp.SpawnHist {
		agentID, err := c.ensureActor(c.rc(s.SpawnerConvID), "import")
		if err != nil {
			return fmt.Errorf("import: spawn history actor: %w", err)
		}
		if _, err := c.tx.Exec(`
			INSERT INTO agent_spawn_history (spawner_agent_id, spawned_at)
			VALUES (?, ?)`, agentID, requiredImportDBTime(s.SpawnedAt)); err != nil {
			return fmt.Errorf("import: spawn history: %w", err)
		}
	}
	return nil
}

func (c *importCtx) cloneHist() error {
	// History is keyed on the source's actor (JOH-26 PR3a); resolve the
	// remapped conv to its agent.
	for _, h := range c.exp.CloneHist {
		agentID, err := c.ensureActor(c.rc(h.SourceConvID), "import")
		if err != nil {
			return fmt.Errorf("import: clone history actor: %w", err)
		}
		if _, err := c.tx.Exec(`
			INSERT INTO agent_clone_history (source_agent_id, cloned_at)
			VALUES (?, ?)`, agentID, requiredImportDBTime(h.ClonedAt)); err != nil {
			return fmt.Errorf("import: clone history: %w", err)
		}
	}
	return nil
}

// rcToAgent remaps an exported conv (c.rc) then resolves it to its owning
// actor, returning "" for an empty conv (a group-target or owner-less cron ref)
// so the agent-keyed column stays empty rather than minting a bogus actor for
// "". Used by the cron import to populate owner_agent / target_agent (JOH-26
// PR3a).
func (c *importCtx) rcToAgent(convID string) (string, error) {
	conv := c.rc(convID)
	if conv == "" {
		return "", nil
	}
	return c.ensureActor(conv, "import")
}

func (c *importCtx) cronJobsAndRuns() error {
	// Cron jobs carry an autoincrement id that cron_runs reference; the
	// import assigns fresh ids, so old→new is captured here and applied
	// to the run rows.
	jobIDMap := make(map[int64]int64, len(c.exp.CronJobs))
	for _, j := range c.exp.CronJobs {
		spawnRolesJSON, err := json.Marshal(j.SpawnRoleRefs)
		if err != nil {
			return fmt.Errorf("import: cron job %q spawn roles: %w", j.Name, err)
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
		ownerAgent, err := c.rcToAgent(j.OwnerConv)
		if err != nil {
			return fmt.Errorf("import: cron job %q owner actor: %w", j.Name, err)
		}
		targetAgent, err := c.rcToAgent(j.TargetConv)
		if err != nil {
			return fmt.Errorf("import: cron job %q target actor: %w", j.Name, err)
		}
		// Preserve the conv/group discriminator so a group fan-out job doesn't
		// round-trip as a (broken, empty-target) conv job. Older archives carry
		// no target_kind — default it to the v41 column default ("conv").
		kind := j.TargetKind
		if kind == "" {
			kind = CronTargetConv
		}
		res, err := c.tx.Exec(`
			INSERT INTO agent_cron_jobs
				(name, target_kind, owner_agent, target_agent, group_id, interval_seconds,
				 subject,body,body_wheel_id,action_kind,spawn_profile,spawn_role_refs_json,spawn_name_template,
				 spawn_instruction_template,spawn_concurrency_policy,spawn_max_live_workers,
				 spawn_worker_deadline_seconds,enabled,run_immediately,queue_when_offline,operator_authored,made_by_peer,made_by_act,created_at,last_run_at,last_run_status)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			j.Name, kind, ownerAgent, targetAgent, c.newGroupID,
			j.IntervalSeconds, j.Subject, j.Body, j.BodyWheelID, actionKind, j.SpawnProfile, string(spawnRolesJSON),
			j.SpawnNameTemplate, j.SpawnInstructionTemplate, policy,
			maxLive, j.SpawnWorkerDeadlineSeconds,
			j.Enabled, j.RunImmediately, j.QueueWhenOffline, j.OperatorAuthored, c.plan.By.made().Peer, c.plan.By.made().Act, requiredImportDBTime(j.CreatedAt),
			nullableDBTimeText(j.LastRunAt), j.LastRunStatus)
		if err != nil {
			return fmt.Errorf("import: cron job %q: %w", j.Name, err)
		}
		newID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("import: cron job id: %w", err)
		}
		jobIDMap[j.ID] = newID
	}
	for _, r := range c.exp.CronRuns {
		newJobID, ok := jobIDMap[r.JobID]
		if !ok {
			continue // run for a job not in this export — skip
		}
		if _, err := c.tx.Exec(`
			INSERT INTO agent_cron_runs (job_id, fired_at, status, error_msg)
			VALUES (?, ?, ?, ?)`, newJobID, requiredImportDBTime(r.FiredAt), r.Status, r.ErrorMsg); err != nil {
			return fmt.Errorf("import: cron run: %w", err)
		}
	}
	return nil
}

func (c *importCtx) messages() error {
	// agent_messages.id is autoincrement and parent_id chains replies by
	// it. Insert every message first, capturing old→new ids, then a
	// second pass rewrites parent_id; a parent outside the exported set
	// collapses to 0 ("top of thread").
	msgIDMap := make(map[int64]int64, len(c.exp.Messages))
	for _, m := range c.exp.Messages {
		// Derive the actor refs from the REMAPPED convs, the same COALESCE
		// join InsertAgentMessage and migrateV75toV76 use — so an imported
		// message agrees with a freshly-sent one. agent_conversations is
		// already populated for this import: enrollments() (+ successions())
		// run before messages() and ensureAgentForConvTx every imported conv,
		// so a message whose remapped conv is an actor resolves here; a
		// non-actor conv falls through COALESCE to ''.
		//
		// The audience-agent companions (JOH-284) are derived the same way but
		// per-element over the remapped conv arrays (a scalar subquery can't map
		// a JSON array), so they're computed in Go — keeping an imported message
		// just as pruning-safe as a freshly-sent one.
		toRecipientsJSON := c.rl(m.ToRecipients)
		ccRecipientsJSON := c.rl(m.CcRecipients)
		res, err := c.tx.Exec(`
			INSERT INTO agent_messages
				(group_id, from_conv, to_conv, from_agent, to_agent, subject, body, created_at,
				 delivered_at, read_at, parent_id, to_recipients, cc_recipients,
				 to_recipient_agents, cc_recipient_agents, original_to_conv)
			VALUES (?, ?, ?,
			 COALESCE((SELECT agent_id FROM agent_conversations WHERE conv_id = ?), ''),
			 COALESCE((SELECT agent_id FROM agent_conversations WHERE conv_id = ?), ''),
			 ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
			c.newGroupID, c.rc(m.FromConv), c.rc(m.ToConv), c.rc(m.FromConv), c.rc(m.ToConv),
			m.Subject, m.Body, requiredImportDBTime(m.CreatedAt), nullableDBTimeText(m.DeliveredAt), nullableDBTimeText(m.ReadAt), toRecipientsJSON,
			ccRecipientsJSON,
			recipientAgentsJSON(c.tx, recipientsFromJSON(toRecipientsJSON)),
			recipientAgentsJSON(c.tx, recipientsFromJSON(ccRecipientsJSON)),
			c.rc(m.OriginalToConv))
		if err != nil {
			return fmt.Errorf("import: message %d: %w", m.ID, err)
		}
		newID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("import: message id: %w", err)
		}
		msgIDMap[m.ID] = newID
	}
	for _, m := range c.exp.Messages {
		if m.ParentID == 0 {
			continue
		}
		newParent, ok := msgIDMap[m.ParentID]
		if !ok {
			continue // parent outside the export — leave parent_id 0
		}
		if _, err := c.tx.Exec(`UPDATE agent_messages SET parent_id = ? WHERE id = ?`,
			newParent, msgIDMap[m.ID]); err != nil {
			return fmt.Errorf("import: message parent link: %w", err)
		}
	}
	return nil
}

func (c *importCtx) transferLog() error {
	remaps := map[string]string{}
	for old, fresh := range c.plan.ConvRemap {
		if old != fresh {
			remaps[old] = fresh
		}
	}
	remapJSON := "{}"
	if len(remaps) > 0 {
		if b, err := json.Marshal(remaps); err == nil {
			remapJSON = string(b)
		}
	}
	_, err := insertTransferLog(c.tx, TransferLogEntry{
		Kind:          TransferKindImport,
		At:            time.Now().UTC(),
		FormatVersion: c.exp.FormatVersion,
		SourceGroup:   c.exp.SourceGroup,
		SourceHome:    c.exp.SourceHome,
		SourceOS:      c.exp.SourceOS,
		ResultGroup:   c.plan.TargetName,
		TargetDir:     c.plan.TargetCwd,
		ConvRemaps:    remapJSON,
		AgentCount:    len(c.exp.Members),
		MessageCount:  len(c.exp.Messages),
		ByConv:        c.plan.ByConv,
	})
	if err != nil {
		return fmt.Errorf("import: transfer log: %w", err)
	}
	return nil
}
