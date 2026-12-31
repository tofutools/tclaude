package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// StewardJob identifies scheduled work without disclosing messages or prompts.
type StewardJob struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type StewardJobs struct {
	Pause  []StewardJob `json:"pause"`
	Resume []StewardJob `json:"resume"`
	Held   []StewardJob `json:"held"`
}

// These are the same predicates used by pauseStandbyJobsTx and resumeStandbyJobsTx.
// An operator-disabled job never appears. Empty target groups keep their marker
// until there is a live recipient. Held rows are already inactive.
func reviewStewardJobs(tx *sql.Tx, from, to string) (StewardJobs, []int64, error) {
	jobs := StewardJobs{Pause: []StewardJob{}, Resume: []StewardJob{}, Held: []StewardJob{}}
	var empty []int64
	rows, err := tx.Query(`SELECT kind,id,name,owner_agent,enabled,COALESCE(group_id,0),group_target,
   EXISTS (SELECT 1 FROM agent_group_members m JOIN agents a ON a.agent_id=m.agent_id
     WHERE m.group_id=j.group_id AND a.retired_at IS NULL AND a.current_conv_id != '')
 FROM (
  SELECT 'cron' kind,id,name,owner_agent,enabled,group_id,target_kind=? group_target
    FROM agent_cron_jobs WHERE (owner_agent=? AND (enabled=1 OR disabled_reason=?))
       OR (owner_agent=? AND disabled_reason=?)
  UNION ALL
  SELECT 'standing-order',id,name,owner_agent,enabled,group_id,target_kind=?
    FROM agent_standing_orders WHERE (owner_agent=? AND (enabled=1 OR disabled_reason=?))
       OR (owner_agent=? AND disabled_reason=?)
 ) j WHERE owner_agent <> '' ORDER BY kind,id`,
		CronTargetGroup, from, CronDisabledReasonGroupRetired, to, CronDisabledReasonStewardStandby,
		StandingTargetGroup, from, StandingDisabledReasonGroupRetired, to, StandingDisabledReasonStewardStandby)
	if err != nil {
		return jobs, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var job StewardJob
		var owner string
		var enabled, targetGroup, live bool
		var group int64
		if err := rows.Scan(&job.Kind, &job.ID, &job.Name, &owner, &enabled, &group, &targetGroup, &live); err != nil {
			return jobs, nil, err
		}
		switch {
		case owner == from && enabled:
			jobs.Pause = append(jobs.Pause, job)
		case owner == from:
			jobs.Held = append(jobs.Held, job)
		case targetGroup && !live:
			jobs.Held = append(jobs.Held, job)
			empty = append(empty, group)
		default:
			jobs.Resume = append(jobs.Resume, job)
		}
	}
	return jobs, empty, rows.Err()
}

// StewardSwitchState is the compare-and-swap precondition for one roster move.
// Do not expose the database fingerprint in the operator's preview.
type StewardSwitchState struct {
	Jobs    StewardJobs
	Version [32]byte
	empty   []int64
}

// ReadStewardSwitchState reads a consistent view without updating the seat.
func ReadStewardSwitchState(groupID int64, from, to string) (StewardSwitchState, error) {
	d, err := Open()
	if err != nil {
		return StewardSwitchState{}, err
	}
	tx, err := d.Begin()
	if err != nil {
		return StewardSwitchState{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return stewardSwitchState(tx, groupID, from, to)
}

func stewardSwitchState(tx *sql.Tx, groupID int64, from, to string) (StewardSwitchState, error) {
	var state StewardSwitchState
	var err error
	state.Jobs, state.empty, err = reviewStewardJobs(tx, from, to)
	if err != nil {
		return state, err
	}
	// Include provenance and scopes, not just the visible names. A grant the
	// operator rewrote while reviewing must never be deleted as a role grant.
	// The roster's nanosecond timestamp also distinguishes A → B → A.
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		// A paused job can be retargeted without a rename. Bind the work,
		// excluding routine last-run telemetry. Orders version their edits.
		{`SELECT id,name,owner_agent,target_kind,target_agent,group_id,target_role,interval_seconds,
             cron_expr,subject,body,enabled,disabled_reason,run_immediately,queue_when_offline,operator_authored,
             action_kind,spawn_profile,spawn_role_refs_json,spawn_name_template,spawn_instruction_template,
             spawn_concurrency_policy,spawn_max_live_workers,spawn_worker_deadline_seconds,
             owner_peer,owner_peer_agent,body_wheel_id FROM agent_cron_jobs
             WHERE owner_agent<>'' AND ((owner_agent=? AND (enabled=1 OR disabled_reason=?))
             OR (owner_agent=? AND disabled_reason=?)) ORDER BY id`, []any{from, CronDisabledReasonGroupRetired, to, CronDisabledReasonStewardStandby}},
		{`SELECT id,revision,row_version FROM agent_standing_orders
             WHERE owner_agent<>'' AND ((owner_agent=? AND (enabled=1 OR disabled_reason=?))
             OR (owner_agent=? AND disabled_reason=?)) ORDER BY id`, []any{from, StandingDisabledReasonGroupRetired, to, StandingDisabledReasonStewardStandby}},
		{`SELECT * FROM steward_roster ORDER BY agent_id`, nil},
		{`SELECT id, name, descr FROM agent_groups WHERE id=?`, []any{groupID}},
		{`SELECT agent_id, current_conv_id, retired_at FROM agents WHERE agent_id IN (?,?) ORDER BY agent_id`, []any{from, to}},
		{`SELECT * FROM agent_group_members WHERE group_id=? OR agent_id IN (?,?) ORDER BY group_id,agent_id`, []any{groupID, from, to}},
		{`SELECT * FROM agent_permissions WHERE agent_id IN (?,?) ORDER BY agent_id,slug`, []any{from, to}},
		{`SELECT * FROM steward_offered_permissions WHERE agent_id IN (?,?) ORDER BY agent_id,slug`, []any{from, to}},
		{`SELECT * FROM agent_sudo_grants WHERE agent_id IN (?,?) AND revoked_at IS NULL ORDER BY id`, []any{from, to}},
		{`SELECT * FROM steward_carried_permissions ORDER BY slug`, nil},
		{`SELECT * FROM steward_carried_sudo WHERE revoked_at IS NULL ORDER BY id`, nil},
	} {
		rows, err := tx.Query(q.sql, q.args...)
		if err != nil {
			return state, err
		}
		if err := hashStewardRows(rows, encoder); err != nil {
			return state, err
		}
	}
	if err := encoder.Encode(state.Jobs); err != nil {
		return state, err
	}
	if err := encoder.Encode(state.empty); err != nil {
		return state, err
	}
	copy(state.Version[:], h.Sum(nil))
	return state, nil
}

func hashStewardRows(rows *sql.Rows, encoder *json.Encoder) error {
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	if err = encoder.Encode(cols); err != nil {
		return err
	}
	values := make([]any, len(cols))
	dest := make([]any, len(cols))
	for i := range dest {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if err := encoder.Encode(values); err != nil {
			return err
		}
	}
	return rows.Err()
}

// StewardMove changes only the reviewed identities. Cleanup removes a non-seat
// holder's role without touching the active agent or its automations.
type StewardMove struct {
	From, To, By          string
	Group                 AgentGroupMember
	Cleanup               bool
	State                 StewardSwitchState
	Remove, Held, Offered []string
	Give                  map[string]PermissionOverride
	Sudo                  []*CarriedSudoGrant
	RoleBy, SudoBy        string
}

var ErrStewardReviewChanged = errors.New("the Steward review changed")

// ApplyStewardMove commits both halves together. A failed membership change,
// grant, pause or resume leaves neither a privileged candidate nor a lost seat.
func ApplyStewardMove(m StewardMove) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	incoming := m.To
	if m.Cleanup {
		incoming = ""
	}
	state, err := stewardSwitchState(tx, m.Group.GroupID, m.From, incoming)
	if err != nil {
		return err
	}
	if state.Version != m.State.Version || m.From == "" || m.To == "" || m.From == m.To {
		return ErrStewardReviewChanged
	}
	var active string
	if err := tx.QueryRow(`SELECT agent_id FROM steward_roster WHERE seat=?`, StewardSeatActive).Scan(&active); err != nil {
		return err
	}
	if m.Cleanup && active != m.To || !m.Cleanup && active != m.From {
		return ErrStewardReviewChanged
	}
	for _, slug := range m.Remove {
		if _, err := tx.Exec(`DELETE FROM agent_permissions WHERE agent_id=? AND slug=?`, m.From, slug); err != nil {
			return err
		}
	}
	if _, err := endInheritedStewardSudoTx(tx, m.From, m.SudoBy); err != nil {
		return err
	}
	if err := closeStewardRecordTx(tx, m.From, m.Held...); err != nil {
		return err
	}
	if err := removeGroupMemberByAgent(tx, m.Group.GroupID, m.From); err != nil {
		return err
	}
	if !m.Cleanup {
		if err := applyPermissionOverridesTx(tx, m.To, m.Give, m.RoleBy, false, true); err != nil {
			return err
		}
		if err := offerStewardPermissionsTx(tx, m.To, m.Offered...); err != nil {
			return err
		}
		m.Group.JoinedAt = time.Now()
		if err := addGroupMemberByAgent(tx, m.To, &m.Group); err != nil {
			return err
		}
		for _, grant := range m.Sudo {
			if _, err := inheritStewardCarriedSudo(tx, m.To, grant, m.SudoBy); err != nil {
				return err
			}
		}
		if err := setActiveStewardTx(tx, m.To, m.By); err != nil {
			return err
		}
		resumed, err := resumeStandbyJobsTx(tx, m.To, m.State.empty)
		if err != nil {
			return err
		}
		if resumed != len(m.State.Jobs.Resume) {
			return ErrStewardReviewChanged
		}
	}
	if err := setStewardStandby(tx, m.From, m.By); err != nil {
		return err
	}
	paused, err := pauseStandbyJobsTx(tx, m.From)
	if err != nil {
		return err
	}
	if paused != len(m.State.Jobs.Pause)+len(m.State.Jobs.Held)-len(m.State.empty) {
		return fmt.Errorf("steward jobs changed: %w", ErrStewardReviewChanged)
	}
	return tx.Commit()
}
