package db

import (
	"database/sql"
	"errors"
	"time"
)

// What a linked machine that is fully trusted sets up here runs as this node's operator's. Each
// schedule, trigger, standing order, process run and staged deployment therefore keeps which
// machine it is from (made_by_peer), and when the trust in that machine ends or is lowered, all
// of it is paused in the same transaction (pausePeerSetupsTx).

// ErrPeerTrustEnded refuses to store what a linked machine asked for before the trust in it ended.
var ErrPeerTrustEnded = errors.New("the trust in the machine that asked for this has ended")

// ErrTrustPause refuses to switch on what was paused with the trust in a machine: only this
// node's operator does that.
var ErrTrustPause = errors.New("paused when the trust in the machine that set it up ended: only this machine's operator switches it on again")

// DisabledReasonTrustEnded marks what was paused with the trust in the machine that set it up.
// ProcessRunPausedByTrust is who paused such a run.
const (
	DisabledReasonTrustEnded = "trust-ended"
	ProcessRunPausedByTrust  = "system:trust-ended"
)

// What a machine did for its mark.
const (
	PeerActMade    = "made"
	PeerActChanged = "changed" // it changed what this does or whom it reaches
	PeerActEnabled = "enabled" // it switched on what was off
	// peerActBefore, without a machine: from before this was kept, so nobody can tell.
	peerActBefore = "before"
)

// PeerMark names the linked machine that something here is from, and what that machine did.
// Without a machine it is from here, or from before this was kept (peerActBefore).
type PeerMark struct {
	Peer string `json:"peer,omitempty"`
	Act  string `json:"act,omitempty"`
}

// MadeByView is a mark as the operator reads it.
type MadeByView struct {
	Peer string `json:"peer"`
	// Name is what the operator calls the machine, "" when it is no longer trusted.
	Name string `json:"name,omitempty"`
	Act  string `json:"act"`
	// Full: it is fully trusted now, maybe again.
	Full bool `json:"full,omitempty"`
}

// View is nil for what no linked machine set up.
func (m PeerMark) View() *MadeByView {
	if m.Peer == "" {
		return nil
	}
	v := &MadeByView{Peer: m.Peer, Act: m.Act}
	if p, err := GetFederationPeer(m.Peer); err == nil && p != nil {
		v.Name, v.Full = p.Label, p.TrustLevel == FederationTrustUnrestricted
	}
	return v
}

// ChangeBy is who asks for a change: a linked machine (Full: as one that is fully trusted), this
// node's operator, or neither, which is an agent or the daemon.
type ChangeBy struct {
	Peer     string
	Full     bool
	Operator bool
}

// made is the mark of something new.
func (by ChangeBy) made() PeerMark {
	if by.Peer == "" {
		return PeerMark{}
	}
	return PeerMark{Peer: by.Peer, Act: PeerActMade}
}

// after is the mark once by has changed what the thing does or whom it reaches (changed), or
// switched it on. When it runs, and that it is switched off, are no such change. What the
// operator decides is theirs from then on. A machine that isn't fully trusted acts under its own
// grants, and takes over nothing.
func (m PeerMark) after(by ChangeBy, changed, switchedOn bool) PeerMark {
	switch {
	case !changed && !switchedOn:
		return m
	case by.Operator:
		return PeerMark{}
	case !by.Full || by.Peer == m.Peer:
		return m
	case changed:
		return PeerMark{Peer: by.Peer, Act: PeerActChanged}
	}
	return PeerMark{Peer: by.Peer, Act: PeerActEnabled}
}

// MayEndTrustPause: who may switch on what was paused with the trust.
func (by ChangeBy) MayEndTrustPause() bool { return by.Operator || by.Peer != "" && by.Full }

// switchedReason is why something is off once by has switched it to enabled (nil: left as it is).
// An explicit decision clears an automatic pause's marker, but one that came with the end of the
// trust only when it is switched on by the operator, or by a machine that is fully trusted, which then answers for it.
func switchedReason(reason string, enabled *bool, by ChangeBy) (string, error) {
	switch {
	case enabled == nil:
		return reason, nil
	case reason != DisabledReasonTrustEnded:
		return "", nil
	case !*enabled:
		return reason, nil // it is off already
	case !by.MayEndTrustPause():
		return "", ErrTrustPause
	}
	return "", nil
}

// requirePeerTrustTx refuses a change by a machine whose trust has ended since it asked.
func requirePeerTrustTx(tx *sql.Tx, by ChangeBy) error {
	if by.Peer == "" {
		return nil
	}
	var level string
	err := tx.QueryRow(`SELECT trust_level FROM federation_peers WHERE instance_id=?`, by.Peer).Scan(&level)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPeerTrustEnded
	}
	if err != nil {
		return err
	}
	if by.Full && level != FederationTrustUnrestricted {
		return ErrPeerTrustEnded
	}
	return nil
}

// RequirePeerTrust reports ErrPeerTrustEnded when the trust in the machine that asks has ended.
func RequirePeerTrust(by ChangeBy) error {
	if by.Peer == "" {
		return nil
	}
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return requirePeerTrustTx(tx, by)
}

// The kinds of a PeerSetup.
const (
	PeerSetupSchedule      = "schedule"
	PeerSetupTrigger       = "trigger"
	PeerSetupStandingOrder = "standing_order"
	PeerSetupRun           = "run"
	PeerSetupSpawn         = "spawn" // waits in the spawn queue
	PeerSetupWaves         = "waves" // a deployed template whose later agents haven't started
)

// PeerSetup is one thing that a linked machine set up here and that goes on by itself. Off: it was
// off or paused already, and what paused it can't bring it back any more.
type PeerSetup struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Act  string `json:"act"`
	Off  bool   `json:"off,omitempty"`
}

// Ends reports what cannot be switched on again: it is over, not paused.
func (s PeerSetup) Ends() bool { return s.Kind == PeerSetupSpawn || s.Kind == PeerSetupWaves }

type peerSetupQuery struct {
	table, kind, query string
	args               []any
}

const (
	processRunGoesOn     = `status NOT IN ('` + ProcessRunStatusCompleted + `','` + ProcessRunStatusFailed + `','` + ProcessRunStatusCanceled + `')`
	processRunNotByTrust = `(paused_at IS NULL OR COALESCE(paused_by,'')<>'` + ProcessRunPausedByTrust + `')`
	// A restricted machine owns the runs that it starts itself.
	processRunOwnedByPeer = `(owner = 'peer:' || ? OR substr(owner, 1, length(?) + 6) = 'peer:' || ? || '/')`
)

// peerSetupQueries finds what goes on now, and what is off for another reason than the trust. unlinked: the machine isn't trusted at all any more.
func peerSetupQueries(peer string, unlinked bool) []peerSetupQuery {
	runs := peerSetupQuery{"process_runs", PeerSetupRun,
		`SELECT id, template_ref, made_by_act, paused_at IS NOT NULL FROM process_runs WHERE made_by_peer=? AND ` + processRunNotByTrust + ` AND ` + processRunGoesOn + ` ORDER BY created_at, id`,
		[]any{peer}}
	if unlinked {
		runs.query = `SELECT id, template_ref, CASE WHEN made_by_peer=? THEN made_by_act ELSE '` + PeerActMade + `' END, paused_at IS NOT NULL
			FROM process_runs WHERE (made_by_peer=? OR ` + processRunOwnedByPeer + `) AND ` + processRunNotByTrust + ` AND ` + processRunGoesOn + ` ORDER BY created_at, id`
		runs.args = []any{peer, peer, peer, peer, peer}
	}
	return []peerSetupQuery{
		{"agent_cron_jobs", PeerSetupSchedule, `SELECT id, name, made_by_act, enabled=0 FROM agent_cron_jobs WHERE made_by_peer=? AND (enabled=1 OR disabled_reason<>?) ORDER BY id`, []any{peer, DisabledReasonTrustEnded}},
		{"trigger_rules", PeerSetupTrigger, `SELECT id, name, made_by_act, enabled=0 FROM trigger_rules WHERE made_by_peer=? AND (enabled=1 OR disabled_reason<>?) ORDER BY id`, []any{peer, DisabledReasonTrustEnded}},
		{"agent_standing_orders", PeerSetupStandingOrder, `SELECT id, name, made_by_act, enabled=0 FROM agent_standing_orders WHERE made_by_peer=? AND (enabled=1 OR disabled_reason<>?) ORDER BY id`, []any{peer, DisabledReasonTrustEnded}},
		runs,
		{"spawn_queue", PeerSetupSpawn, `SELECT id, name, '` + PeerActMade + `', 0 FROM spawn_queue WHERE requester_peer=? AND state='` + SpawnQueueQueued + `' ORDER BY id`, []any{peer}},
		{"group_wave_choreography", PeerSetupWaves, `SELECT group_id, group_name, '` + PeerActMade + `', 0 FROM group_wave_choreography WHERE made_by_peer=? ORDER BY group_id`, []any{peer}},
	}
}

func peerSetupsTx(tx *sql.Tx, peer string, unlinked bool) ([]PeerSetup, error) {
	out := []PeerSetup{}
	for _, q := range peerSetupQueries(peer, unlinked) {
		// A sparse database lacks some of the tables.
		if ok, err := txTableExists(tx, q.table); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		rows, err := tx.Query(q.query, q.args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			s := PeerSetup{Kind: q.kind}
			if err := rows.Scan(&s.ID, &s.Name, &s.Act, &s.Off); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, s)
		}
		err = errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListPeerSetups lists what stops when the trust in peer is lowered, or with unlinked, when it ends.
func ListPeerSetups(peer string, unlinked bool) ([]PeerSetup, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return peerSetupsTx(tx, peer, unlinked)
}

// OlderSetupsGoOn reports whether something goes on here that is from before this was kept, so that
// it may be from any machine that was fully trusted then.
func OlderSetupsGoOn() (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var found bool
	err = d.QueryRow(`SELECT EXISTS(SELECT 1 FROM agent_cron_jobs WHERE made_by_act=?1 AND owner_peer='' AND enabled=1)
		OR EXISTS(SELECT 1 FROM trigger_rules WHERE made_by_act=?1 AND enabled=1)
		OR EXISTS(SELECT 1 FROM agent_standing_orders WHERE made_by_act=?1 AND enabled=1)
		OR EXISTS(SELECT 1 FROM process_runs WHERE made_by_act=?1 AND owner NOT LIKE 'peer:%' AND paused_at IS NULL AND `+processRunGoesOn+`)`, peerActBefore).Scan(&found)
	return found, err
}

// pausePeerSetupsTx stops what a linked machine set up here, in the transaction in which the
// trust in it is lowered or ends (unlinked), and lists it. Schedules, triggers,
// standing orders and runs are paused; what is off already stays off, and only the operator
// switches it on from now on, no automatic return either. Spawns that wait, and the agents of a
// deployment that haven't started, don't start any more. Agents that run stay.
func pausePeerSetupsTx(tx *sql.Tx, peer string, unlinked bool) ([]PeerSetup, error) {
	stopped, err := peerSetupsTx(tx, peer, unlinked)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	queueReason := SpawnQueuePeerRestricted
	owned, ownedArgs := `made_by_peer=?`, []any{peer}
	if unlinked {
		queueReason = SpawnQueuePeerUnlinked
		owned, ownedArgs = `(made_by_peer=? OR `+processRunOwnedByPeer+`)`, []any{peer, peer, peer, peer}
	}
	for _, q := range []struct {
		table, stmt string
		args        []any
	}{
		{"agent_cron_jobs", `UPDATE agent_cron_jobs SET enabled=0, disabled_reason=? WHERE made_by_peer=?`, []any{DisabledReasonTrustEnded, peer}},
		{"trigger_rules", `UPDATE trigger_rules SET enabled=0, disabled_reason=?, row_version=row_version+1, updated_at=?
			WHERE made_by_peer=? AND (enabled=1 OR disabled_reason<>?)`, []any{DisabledReasonTrustEnded, dbTime(now), peer, DisabledReasonTrustEnded}},
		{"agent_standing_orders", `UPDATE agent_standing_orders SET enabled=0, disabled_reason=?, row_version=row_version+1, updated_at=?
			WHERE made_by_peer=? AND (enabled=1 OR disabled_reason<>?)`, []any{DisabledReasonTrustEnded, formatStandingTime(now), peer, DisabledReasonTrustEnded}},
		{"process_runs", `UPDATE process_runs SET paused_at=COALESCE(paused_at,?), paused_by=?, updated_at=? WHERE ` + owned + ` AND ` + processRunGoesOn,
			append([]any{dbTime(now), ProcessRunPausedByTrust, dbTime(now)}, ownedArgs...)},
		{"spawn_queue", `UPDATE spawn_queue SET state=?, reason=?, request_body=NULL, updated_at=? WHERE requester_peer=? AND state=?`,
			[]any{SpawnQueueFailed, queueReason, dbTime(now), peer, SpawnQueueQueued}},
		{"group_wave_choreography", `DELETE FROM group_wave_choreography WHERE made_by_peer=?`, []any{peer}},
	} {
		if ok, err := txTableExists(tx, q.table); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		if _, err := tx.Exec(q.stmt, q.args...); err != nil {
			return nil, err
		}
	}
	for _, s := range stopped {
		if s.Kind != PeerSetupRun || s.Off {
			continue
		}
		if err := appendProcessRunEventTx(tx, s.ID, ProcessRunEvent{
			OccurredAt: now, Kind: "run_paused", PayloadJSON: []byte(`{}`), Actor: ProcessRunPausedByTrust,
		}); err != nil {
			return nil, err
		}
	}
	return stopped, nil
}

// lowerPeerTrustTx pauses what peer set up here if its trust goes from unrestricted to level. Call
// it before the row changes.
func lowerPeerTrustTx(tx *sql.Tx, peer, level string) ([]PeerSetup, error) {
	if level == FederationTrustUnrestricted {
		return nil, nil
	}
	var was string
	err := tx.QueryRow(`SELECT trust_level FROM federation_peers WHERE instance_id=?`, peer).Scan(&was)
	if errors.Is(err, sql.ErrNoRows) || err == nil && was != FederationTrustUnrestricted {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return pausePeerSetupsTx(tx, peer, false)
}

// rebindPeerMarksTx: a machine that changed its key keeps its trust, and what it set up here.
func rebindPeerMarksTx(tx *sql.Tx, old, next string) error {
	for _, table := range []string{"agent_cron_jobs", "trigger_rules", "agent_standing_orders", "process_runs", "group_wave_choreography", "pending_spawns"} {
		if ok, err := txTableExists(tx, table); err != nil {
			return err
		} else if !ok {
			continue
		}
		if _, err := tx.Exec(`UPDATE `+table+` SET made_by_peer=? WHERE made_by_peer=?`, next, old); err != nil {
			return err
		}
	}
	// The runs that a restricted machine started itself name it as their owner.
	if ok, err := txTableExists(tx, "process_runs"); err != nil || !ok {
		return err
	}
	_, err := tx.Exec(`UPDATE process_runs SET owner='peer:' || ? || substr(owner, length(?) + 6) WHERE `+processRunOwnedByPeer,
		next, old, old, old, old)
	return err
}

// MarkProcessRunChanged records that by changed what a run does or whom it reaches. If the trust
// in that machine has ended meanwhile, the run is paused, as it would have been.
func MarkProcessRunChanged(runID string, by ChangeBy) error {
	if !by.Operator && !by.Full {
		return nil
	}
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var was PeerMark
	if err := tx.QueryRow(`SELECT made_by_peer, made_by_act FROM process_runs WHERE id=?`, runID).Scan(&was.Peer, &was.Act); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrProcessRunNotFound
		}
		return err
	}
	mark := was.after(by, true, false)
	if _, err := tx.Exec(`UPDATE process_runs SET made_by_peer=?, made_by_act=? WHERE id=?`, mark.Peer, mark.Act, runID); err != nil {
		return err
	}
	if err := requirePeerTrustTx(tx, by); errors.Is(err, ErrPeerTrustEnded) {
		now := dbTime(time.Now().UTC())
		if _, err := tx.Exec(`UPDATE process_runs SET paused_at=COALESCE(paused_at,?), paused_by=?, updated_at=? WHERE id=? AND `+processRunGoesOn,
			now, ProcessRunPausedByTrust, now, runID); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return tx.Commit()
}
