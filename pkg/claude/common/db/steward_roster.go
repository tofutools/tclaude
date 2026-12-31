package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// StewardChatAgents returns IDs eligible for the personal short spelling in
// Chat. A saved alternative has no seat, permissions or channel membership.
// Only read the bound IDs from the local operator's atomic choices file.
func StewardChatAgents() (map[string]bool, error) {
	rows, err := ListStewardRoster()
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		ids[row.AgentID] = true
	}
	root := config.DataDir()
	if root == "" {
		return ids, nil
	}
	data, err := os.ReadFile(filepath.Join(root, "steward-alternatives.json"))
	if errors.Is(err, os.ErrNotExist) {
		return ids, nil
	}
	if err != nil {
		return ids, err
	}
	var choices []struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.Unmarshal(data, &choices); err != nil {
		return ids, err
	}
	for _, choice := range choices {
		if choice.AgentID != "" {
			ids[choice.AgentID] = true
		}
	}
	return ids, nil
}

// Seats on the Steward roster.
const (
	StewardSeatActive  = "active"
	StewardSeatStandby = "standby"
)

// StewardRosterEntry is one agent on the roster.
type StewardRosterEntry struct {
	AgentID string
	Seat    string
	Since   time.Time
	SetBy   string
}

// ActiveStewardAgent returns the agent in the active seat, "" when none is.
func ActiveStewardAgent() (string, error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	var agentID string
	err = d.QueryRow(`SELECT agent_id FROM steward_roster WHERE seat = ?`, StewardSeatActive).Scan(&agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return agentID, err
}

// ListStewardRoster returns the roster, longest-held seat first.
func ListStewardRoster() ([]StewardRosterEntry, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(rows rowScanner) (StewardRosterEntry, error) {
		var entry StewardRosterEntry
		var since int64
		if err := rows.Scan(&entry.AgentID, &entry.Seat, &since, &entry.SetBy); err != nil {
			return StewardRosterEntry{}, err
		}
		entry.Since = time.Unix(0, since)
		return entry, nil
	}, `SELECT agent_id, seat, since, set_by FROM steward_roster ORDER BY since, agent_id`)
}

// PauseStewardStandbyJobs pauses what a Steward going on the roster owns: its
// enabled cron jobs and standing orders, together, as a retirement does. Rows an
// emptied group already paused move to this marker too, or resuming that group
// would run them from a standby. One the human disabled carries no marker, so it
// stays disabled when ResumeStewardStandbyJobs runs. It returns how many it paused.
func PauseStewardStandbyJobs(agentID string) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	value, err := pauseStandbyJobsTx(tx, agentID)
	if err != nil {
		return 0, err
	}
	return value, tx.Commit()
}

func pauseStandbyJobsTx(tx *sql.Tx, agentID string) (int, error) {
	jobs, err := tx.Exec(`UPDATE agent_cron_jobs SET enabled = 0, disabled_reason = ?
		WHERE owner_agent = ? AND (enabled = 1 OR disabled_reason = ?)`,
		CronDisabledReasonStewardStandby, agentID, CronDisabledReasonGroupRetired)
	if err != nil {
		return 0, err
	}
	orders, err := tx.Exec(`UPDATE agent_standing_orders
		SET enabled = 0, disabled_reason = ?, row_version = row_version + 1, updated_at = ?
		WHERE owner_agent = ? AND (enabled = 1 OR disabled_reason = ?)`,
		StandingDisabledReasonStewardStandby, formatStandingTime(time.Now()), agentID, StandingDisabledReasonGroupRetired)
	if err != nil {
		return 0, err
	}
	paused, _ := jobs.RowsAffected()
	pausedOrders, _ := orders.RowsAffected()
	return int(paused + pausedOrders), nil
}

// StewardStandbyTargetGroups lists the groups a standby's paused rows aim at.
func StewardStandbyTargetGroups(agentID string) ([]int64, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(rows rowScanner) (int64, error) {
		var group int64
		if err := rows.Scan(&group); err != nil {
			return 0, err
		}
		return group, nil
	}, `SELECT group_id FROM agent_cron_jobs WHERE owner_agent = ? AND disabled_reason = ? AND target_kind = ?
		UNION SELECT group_id FROM agent_standing_orders WHERE owner_agent = ? AND disabled_reason = ? AND target_kind = ?`,
		agentID, CronDisabledReasonStewardStandby, CronTargetGroup,
		agentID, StandingDisabledReasonStewardStandby, StandingTargetGroup)
}

// ResumeStewardStandbyJobs undoes PauseStewardStandbyJobs for an agent back in
// the seat. The marker is the crux: only what that call paused runs again. A row
// aimed at one of emptyGroups goes back to waiting for its group, not to firing
// at nobody. The last run is left alone, so a long pause does not fire a flood
// of catch-ups. It returns how many run again.
func ResumeStewardStandbyJobs(agentID string, emptyGroups []int64) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	value, err := resumeStandbyJobsTx(tx, agentID, emptyGroups)
	if err != nil {
		return 0, err
	}
	return value, tx.Commit()
}

func resumeStandbyJobsTx(tx *sql.Tx, agentID string, emptyGroups []int64) (int, error) {
	now := formatStandingTime(time.Now())
	for _, group := range emptyGroups {
		if _, err := tx.Exec(`UPDATE agent_cron_jobs SET disabled_reason = ?
			WHERE owner_agent = ? AND disabled_reason = ? AND target_kind = ? AND group_id = ?`,
			CronDisabledReasonGroupRetired, agentID, CronDisabledReasonStewardStandby, CronTargetGroup, group); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`UPDATE agent_standing_orders SET disabled_reason = ?, row_version = row_version + 1, updated_at = ?
			WHERE owner_agent = ? AND disabled_reason = ? AND target_kind = ? AND group_id = ?`,
			StandingDisabledReasonGroupRetired, now, agentID, StandingDisabledReasonStewardStandby, StandingTargetGroup, group); err != nil {
			return 0, err
		}
	}
	jobs, err := tx.Exec(`UPDATE agent_cron_jobs SET enabled = 1, disabled_reason = ''
		WHERE owner_agent = ? AND disabled_reason = ?`, agentID, CronDisabledReasonStewardStandby)
	if err != nil {
		return 0, err
	}
	orders, err := tx.Exec(`UPDATE agent_standing_orders
		SET enabled = 1, disabled_reason = '', row_version = row_version + 1, updated_at = ?
		WHERE owner_agent = ? AND disabled_reason = ?`, now, agentID, StandingDisabledReasonStewardStandby)
	if err != nil {
		return 0, err
	}
	resumed, _ := jobs.RowsAffected()
	resumedOrders, _ := orders.RowsAffected()
	return int(resumed + resumedOrders), nil
}

// SetActiveSteward seats an agent and takes the seat's last holder off the
// roster, all at once. The caller says what became of that holder.
func SetActiveSteward(agentID, by string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := setActiveStewardTx(tx, agentID, by); err != nil {
		return err
	}
	return tx.Commit()
}

func setActiveStewardTx(tx *sql.Tx, agentID, by string) error {
	if _, err := tx.Exec(`DELETE FROM steward_roster WHERE seat = ? OR agent_id = ?`, StewardSeatActive, agentID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO steward_roster (agent_id, seat, since, set_by) VALUES (?, ?, ?, ?)`,
		agentID, StewardSeatActive, dbTime(time.Now()), by); err != nil {
		return err
	}
	return nil
}

// SetStewardStandby puts an agent on the roster, out of the active seat.
func SetStewardStandby(agentID, by string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	return setStewardStandby(d, agentID, by)
}

func setStewardStandby(d dbExecQuerier, agentID, by string) error {
	_, err := d.Exec(`INSERT INTO steward_roster (agent_id, seat, since, set_by) VALUES (?, ?, ?, ?)
		ON CONFLICT(agent_id) DO UPDATE SET seat = excluded.seat, since = excluded.since, set_by = excluded.set_by`,
		agentID, StewardSeatStandby, dbTime(time.Now()), by)
	return err
}

// RemoveStewardStandby deletes only the reviewed standby generation. Keep
// its agent, history, paused work and record of permissions it declined.
func RemoveStewardStandby(seat StewardRosterEntry) error {
	d, err := Open()
	if err != nil {
		return err
	}
	result, err := d.Exec(`DELETE FROM steward_roster WHERE agent_id=? AND seat=? AND since=?
 AND NOT EXISTS (SELECT 1 FROM steward_offered_permissions WHERE agent_id=? AND slug=?)`,
		seat.AgentID, StewardSeatStandby, dbTime(seat.Since), seat.AgentID, StewardRecordOpened)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("the standby changed, refresh the roster")
	}
	return nil
}

// RemoveFromStewardRoster takes an agent off the roster, whatever its seat.
func RemoveFromStewardRoster(agentID string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM steward_roster WHERE agent_id = ?`, agentID)
	return err
}

// ForgetSteward drops everything held about an agent as a Steward: retiring ends
// that for good, and a reinstated agent starts over.
func ForgetSteward(agentID string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM steward_roster WHERE agent_id = ?`, agentID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM steward_offered_permissions WHERE agent_id = ?`, agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// CloseStewardRecord ends an agent's time as a Steward: the record no longer
// counts as open, and the given slugs may be offered again if it returns. A slug
// left in the record is one the operator took off, which stays off.
func CloseStewardRecord(agentID string, slugs ...string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := closeStewardRecordTx(tx, agentID, slugs...); err != nil {
		return err
	}
	return tx.Commit()
}

func closeStewardRecordTx(tx *sql.Tx, agentID string, slugs ...string) error {
	for _, slug := range append(slugs, StewardRecordOpened, StewardRecordPromoted) {
		if _, err := tx.Exec(`DELETE FROM steward_offered_permissions WHERE agent_id = ? AND slug = ?`, agentID, slug); err != nil {
			return err
		}
	}
	return nil
}

// EndInheritedStewardSudo revokes the temporary grants an agent holds only by
// having been a Steward. The stored grants behind them stay, for later Stewards.
func EndInheritedStewardSudo(agentID, inheritedBy string) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	value, err := endInheritedStewardSudoTx(tx, agentID, inheritedBy)
	if err != nil {
		return nil, err
	}
	return value, tx.Commit()
}

func endInheritedStewardSudoTx(tx *sql.Tx, agentID, inheritedBy string) ([]string, error) {
	now := dbTime(time.Now())
	rows, err := tx.Query(`SELECT slug FROM agent_sudo_grants
		WHERE agent_id = ? AND granted_by = ? AND revoked_at IS NULL AND expires_at > ?`, agentID, inheritedBy, now)
	if err != nil {
		return nil, err
	}
	var slugs []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			_ = rows.Close()
			return nil, err
		}
		slugs = append(slugs, slug)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE agent_sudo_grants SET revoked_at = ?
		WHERE agent_id = ? AND granted_by = ? AND revoked_at IS NULL`, now, agentID, inheritedBy); err != nil {
		return nil, err
	}
	return slugs, nil
}
