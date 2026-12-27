package db

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// RetireAgentAuthorizationOutcome reports every durable authority row removed
// by one retirement transaction.
type RetireAgentAuthorizationOutcome struct {
	GroupsLeft    []string
	OwnerGroupIDs []int64
	PermsRevoked  int64
	SudoRevoked   int64
	CronDisabled  int64
	// StandingOrdersDisabled counts the agent-owned standing orders paused by
	// this retirement. Reported separately from CronDisabled because the two
	// carry different operator consequences: a paused rhythm stops nudging,
	// while a paused standing order stops injecting high-authority text into
	// other agents' context.
	StandingOrdersDisabled int64
	// Removed lists the rows that went with the agent (RetireOptions.Cascade):
	// its own cron jobs, standing orders and trigger rules, and the cron jobs
	// and standing orders addressed to it. Empty when the caller kept them.
	Removed []AgentDependent
	Retired bool
}

// RetireOptions are the choices a retirement takes beyond who and why.
type RetireOptions struct {
	// Cascade removes the agent's dependents (ListAgentDependents) in the
	// same transaction, instead of disabling the cron jobs and standing orders
	// it owns and leaving the rest.
	Cascade bool
	// OwnedOnly limits the cascade to the rows the agent owns, leaving the
	// cron jobs and standing orders others address to it. It is for an agent
	// that retires another: its reach is the target, not everyone's schedules.
	OwnedOnly bool
}

// RetireAgentAuthorizationByConv atomically removes every permanent
// permission override, sudo grant, group membership and ownership, disables
// owned cron jobs, then marks convID's actor retired. Coupling the state
// transition to every SQLite authority row closes post-revoke grant windows:
// conditional writers either commit before this transaction and are removed
// by it, or observe retired_at afterward and refuse the write. Any failure
// rolls the complete authority and enrollment state back for a truthful,
// retry-safe response.
func RetireAgentAuthorizationByConv(convID, by, reason string) (RetireAgentAuthorizationOutcome, error) {
	return retireAgentAuthorizationByConv(convID, by, reason, false)
}

// RetireAgentAuthorizationAtGeneration refuses stale generations inside the
// same SQLite write transaction that revokes authority. /clear hooks can rotate
// in a separate process, outside the daemon's in-process launch mutex.
func RetireAgentAuthorizationAtGeneration(convID, by, reason string) (RetireAgentAuthorizationOutcome, error) {
	return retireAgentAuthorizationByConv(convID, by, reason, true)
}
func retireAgentAuthorizationByConv(convID, by, reason string, requireCurrent bool) (RetireAgentAuthorizationOutcome, error) {
	return retireAgentAuthorization(convID, by, reason, requireCurrent, RetireOptions{}, nil)
}

// RetireAgentAuthorizationWithOptions is RetireAgentAuthorizationByConv with
// the operator's choices, at the generation given when requireCurrent is set.
func RetireAgentAuthorizationWithOptions(convID, by, reason string, requireCurrent bool, opts RetireOptions) (RetireAgentAuthorizationOutcome, error) {
	return retireAgentAuthorization(convID, by, reason, requireCurrent, opts, nil)
}

// RetireFederationVisitor couples local grant revocation and the continuation
// checkpoint in one commit, so recovery cannot observe half a departure.
func RetireFederationVisitor(conv, local, peer, offer string, identity FederationIdentity) (RetireAgentAuthorizationOutcome, error) {
	return retireAgentAuthorization(conv, "system:federation-move", "moved to "+peer, true, RetireOptions{}, func(tx *sql.Tx) error { return departFederationIdentityTx(tx, conv, local, peer, offer, identity) })
}
func retireAgentAuthorization(convID, by, reason string, requireCurrent bool, opts RetireOptions, departure func(*sql.Tx) error) (RetireAgentAuthorizationOutcome, error) {
	var out RetireAgentAuthorizationOutcome
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return out, fmt.Errorf("revoke permission grants: conv_id required")
	}
	d, err := Open()
	if err != nil {
		return out, fmt.Errorf("revoke permission grants: %w", err)
	}
	agentID, err := AgentIDForConv(convID)
	if err != nil {
		return out, fmt.Errorf("revoke permission grants: resolve agent: %w", err)
	}
	if agentID == "" {
		return out, nil
	}

	tx, err := d.Begin()
	if err != nil {
		return out, fmt.Errorf("revoke permission grants: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if requireCurrent {
		// Take the database writer lock before inspecting the live generation; no
		// hook process can rotate it between this predicate and the retire commit.
		res, err := tx.Exec(`UPDATE agents SET current_conv_id=current_conv_id WHERE agent_id=? AND current_conv_id=? AND retired_at IS NULL`, agentID, convID)
		if err != nil {
			return out, fmt.Errorf("pin retirement generation: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return out, err
		}
		if n != 1 {
			return out, fmt.Errorf("source generation changed or is no longer active")
		}
	}

	if by != "system:federation-move" {
		if err := terminalFederationPresenceTx(tx, agentID); err != nil {
			return out, err
		}
	}
	rows, err := tx.Query(`SELECT g.name FROM agent_groups g
		JOIN agent_group_members m ON m.group_id = g.id
		WHERE m.agent_id = ? ORDER BY g.name`, agentID)
	if err != nil {
		return out, fmt.Errorf("list groups: %w", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("list groups: %w", err)
		}
		out.GroupsLeft = append(out.GroupsLeft, name)
	}
	if err := rows.Close(); err != nil {
		return out, fmt.Errorf("list groups: %w", err)
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("list groups: %w", err)
	}

	rows, err = tx.Query(`SELECT group_id FROM agent_group_owners WHERE agent_id = ? ORDER BY group_id`, agentID)
	if err != nil {
		return out, fmt.Errorf("list group ownerships: %w", err)
	}
	for rows.Next() {
		var groupID int64
		if err := rows.Scan(&groupID); err != nil {
			_ = rows.Close()
			return out, fmt.Errorf("list group ownerships: %w", err)
		}
		out.OwnerGroupIDs = append(out.OwnerGroupIDs, groupID)
	}
	if err := rows.Close(); err != nil {
		return out, fmt.Errorf("list group ownerships: %w", err)
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("list group ownerships: %w", err)
	}

	// Unassign the agent's live tasks as retired before the memberships go,
	// so their history says why rather than "assignee left the group".
	if err := unassignAgentGroupTasksTx(tx, agentID, "system:retire", "assignee retired", time.Now()); err != nil {
		return out, fmt.Errorf("unassign tasks: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM agent_group_owners WHERE agent_id = ?`, agentID); err != nil {
		return out, fmt.Errorf("unjoin group ownerships: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM agent_group_members WHERE agent_id = ?`, agentID); err != nil {
		return out, fmt.Errorf("unjoin groups: %w", err)
	}
	// Kept group permissions (a move that kept them) end with the agent: a
	// reinstated actor or a returning visitor must not get them back.
	if _, err := tx.Exec(`DELETE FROM agent_retained_group_permissions WHERE agent_id = ?`, agentID); err != nil {
		return out, fmt.Errorf("drop kept group permissions: %w", err)
	}
	if err := syncGroupSourcedSettings(tx, agentID, 0); err != nil {
		return out, fmt.Errorf("unjoin groups: rebind sandbox group: %w", err)
	}
	if opts.Cascade {
		// Before the disables below, which then find nothing of the agent's
		// left to pause.
		if out.Removed, err = deleteAgentDependentsTx(tx, agentID, opts.OwnedOnly); err != nil {
			return RetireAgentAuthorizationOutcome{}, err
		}
	}
	res, err := tx.Exec(`UPDATE agent_cron_jobs
		SET enabled = 0, disabled_reason = ?
		WHERE owner_agent = ? AND (enabled <> 0 OR disabled_reason NOT IN (?, ?))`,
		CronDisabledReasonAgentRetired, agentID, CronDisabledReasonAgentRetired, DisabledReasonTrustEnded)
	if err != nil {
		return RetireAgentAuthorizationOutcome{}, fmt.Errorf("disable cron jobs: %w", err)
	}
	out.CronDisabled, _ = res.RowsAffected()

	// Standing orders owned by the retiring actor are paused in the SAME
	// transaction, for the same reason the cron rows are: a retirement must not
	// leave behind an authority the actor no longer has. The read path already
	// filters orders whose owner is retired, but that filter is invisible —
	// `orders ls` would keep showing the order as enabled while it silently
	// never fired. Stamping the marker makes the state legible and, because
	// only rows carrying it are ever auto-restored, a reinstate cannot
	// resurrect an order the human had disabled by hand.
	//
	// The `enabled <> 0 OR disabled_reason <> ?` guard mirrors the cron
	// statement: re-running a retirement is idempotent, and an order already
	// paused for this reason is not counted twice.
	res, err = tx.Exec(`UPDATE agent_standing_orders
		SET enabled = 0, disabled_reason = ?, row_version = row_version + 1, updated_at = ?
		WHERE owner_agent = ? AND (enabled <> 0 OR disabled_reason NOT IN (?, ?))`,
		StandingDisabledReasonAgentRetired, formatStandingTime(time.Now()),
		agentID, StandingDisabledReasonAgentRetired, DisabledReasonTrustEnded)
	if err != nil {
		return RetireAgentAuthorizationOutcome{}, fmt.Errorf("disable standing orders: %w", err)
	}
	out.StandingOrdersDisabled, _ = res.RowsAffected()

	// A deny outlives the retirement: it stands again when the agent is
	// reinstated. A move to another node takes all, as the agent's entries are
	// settled anew where it arrives.
	kept := PermEffectDeny
	if strings.HasPrefix(by, "system:federation-") {
		kept = ""
	}
	res, err = tx.Exec(`DELETE FROM agent_permissions WHERE agent_id = ? AND effect <> ?`, agentID, kept)
	if err != nil {
		return RetireAgentAuthorizationOutcome{}, fmt.Errorf("revoke permission grants: %w", err)
	}
	out.PermsRevoked, _ = res.RowsAffected()

	res, err = tx.Exec(`UPDATE agent_sudo_grants SET revoked_at = ?
		WHERE agent_id = ? AND revoked_at IS NULL`, dbTime(time.Now()), agentID)
	if err != nil {
		return RetireAgentAuthorizationOutcome{}, fmt.Errorf("revoke sudo grants: %w", err)
	}
	out.SudoRevoked, _ = res.RowsAffected()

	byAgent, _ := agentIDForConvTx(tx, by)
	res, err = tx.Exec(`UPDATE agents
		SET retired_at = ?, retired_by = ?, retire_reason = ?, retired_by_agent = ?
		WHERE agent_id = ? AND retired_at IS NULL`,
		dbTime(time.Now()), by, reason, byAgent, agentID)
	if err != nil {
		return RetireAgentAuthorizationOutcome{}, fmt.Errorf("retire: %w", err)
	}
	retiredRows, _ := res.RowsAffected()
	out.Retired = retiredRows > 0

	if departure != nil {
		if err := departure(tx); err != nil {
			return out, err
		}
	}
	if err := tx.Commit(); err != nil {
		return RetireAgentAuthorizationOutcome{}, fmt.Errorf("commit retirement revocation: %w", err)
	}
	return out, nil
}
