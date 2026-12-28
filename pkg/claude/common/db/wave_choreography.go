package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
)

// WaveAccess is what one agent of a deploy gets at its birth.
type WaveAccess struct {
	Owner     bool                          `json:"owner,omitempty"`
	Overrides map[string]PermissionOverride `json:"overrides,omitempty"`
}

// WaveChoreography is the persisted, self-healing runtime state of one group's
// in-flight staged deploy (JOH-244). A template whose agents span more than one
// `wave` spawns its first wave synchronously at deploy, then defers the rest:
// this row carries everything the daemon's background wave runner needs to
// spawn the remaining waves — gated on each prior wave settling — WITHOUT the
// deploy HTTP call blocking on those beats. Because the whole choreography is
// durable, a daemon restart mid-deploy re-arms the pending waves from it (the
// repo's self-healing-over-migrations principle, applied to runtime state).
//
// One row per group (group_id PK). No row = no pending choreography (a
// single-wave deploy never creates one; the last wave landing deletes it).
// DeleteAgentGroup drops it in its cleanup transaction.
//
// The struct is stored as a single JSON `state` blob (marshalled sans the
// GroupID/GroupName/UpdatedAt columns, which are stored + read separately), so
// the shape can evolve without a schema change.
type WaveChoreography struct {
	// Access is what each agent of the roster gets, by its name in the template, as it was
	// worked out when an agent deployed it; one that is missing gets no wave. Nil for a deploy of the operator's, and for one
	// from before this was kept.
	Access map[string]WaveAccess `json:"access"`

	GroupID   int64  `json:"-"`
	GroupName string `json:"-"`

	// --- static plan (set once at deploy) ---

	// TemplateName is the source template, for logging + surfacing.
	TemplateName string `json:"template_name"`
	TemplateID   int64  `json:"template_id,omitempty"`
	// EffectiveSandbox is the immutable policy value resolved once when the
	// template run starts. Later waves consume this snapshot after daemon
	// restart without consulting mutable global/group profile assignments.
	EffectiveSandbox *sandboxpolicy.Snapshot `json:"effective_sandbox,omitempty"`
	// GroupContext is the already-normalized group context every spawned
	// agent's briefing carries, subject to include_group_context. A
	// choreography persisted before the mission split has the mission/task
	// folded in here and AssignmentContext empty.
	GroupContext string `json:"group_context"`
	// AssignmentContext is the mission/task block every spawned agent is
	// briefed with whatever include_group_context says.
	AssignmentContext string `json:"assignment_context,omitempty"`
	// Cwd is the group's default working directory for every spawn.
	Cwd string `json:"cwd,omitempty"`
	// WorktreePath/WorktreeBranch optionally point spawned agents at a shared
	// code worktree while they launch from Cwd. Used by the dashboard's
	// template-deploy picker for the same sub-repo worktree flow as single spawn.
	WorktreePath   string `json:"worktree_path,omitempty"`
	WorktreeBranch string `json:"worktree_branch,omitempty"`
	// PerAgentWorktrees, when set, creates a fresh worktree for each later-wave
	// agent before spawning it. Stored in the JSON state so delayed waves match
	// the synchronous first wave without a schema migration.
	PerAgentWorktrees *WavePerAgentWorktrees `json:"per_agent_worktrees,omitempty"`
	// ProofToken/ProofDirs carry the spawn-dir write proof for delayed waves.
	// They live in the JSON state so no schema migration is needed.
	ProofToken        string   `json:"proof_token,omitempty"`
	ProofDirs         []string `json:"proof_dirs,omitempty"`
	CodexGitCommonDir string   `json:"codex_git_common_dir,omitempty"`
	// Caller is the conv that deployed (reply-to / spawned-by attribution for
	// later-wave spawns + the work-pattern deliveries). May be "" (human).
	Caller string `json:"caller,omitempty"`
	// Granter is the display label of the deploying identity (owner/permission
	// grants for later-wave agents).
	Granter string `json:"granter,omitempty"`
	// Assignment is the normalized per-run task/mission text, interpolated into
	// the work pattern's {{task}}/{{mission}} at final-wave delivery.
	Assignment string `json:"assignment,omitempty"`
	// Process is the template's process spec, rendered into each later-wave
	// agent's "## Process" block (a no-op when empty).
	Process []ProcessPhase `json:"process,omitempty"`
	// WorkPattern is the template's work pattern, delivered once the FINAL wave
	// is up (the roster is only complete then).
	WorkPattern []WorkPatternEntry `json:"work_pattern,omitempty"`
	// Waves is the full ordered wave plan (including wave 0, already spawned).
	// NextWave indexes the next entry to spawn.
	Waves []WaveGroup `json:"waves"`
	// MaxWaitSeconds caps how long each wave's idle-gate waits before the next
	// wave spawns anyway.
	MaxWaitSeconds int `json:"max_wait_seconds"`
	// SuppressOwner drops the per-agent template owner flag for every wave of
	// this deploy — set when the roster is deployed INTO an existing group
	// (reinforce mode), which never transfers ownership. Carried on the
	// choreography so LATER waves honour it too, not just the synchronous first
	// wave. Stored in the JSON `state` blob, so no schema change (omitempty keeps
	// pre-existing create-new choreographies byte-identical on the wire).
	SuppressOwner bool `json:"suppress_owner,omitempty"`

	// --- progress cursor (advanced as waves land) ---

	// NextWave is the index into Waves of the NEXT wave to spawn.
	NextWave int `json:"next_wave"`
	// GatingConvs are the conv-ids of the most-recently-spawned wave — the gate
	// the runner waits on before spawning Waves[NextWave].
	GatingConvs []string `json:"gating_convs"`
	// Activated is the subset of GatingConvs the runner has observed actively
	// WORKING at least once. A freshly-spawned agent is idle (it hasn't started
	// its turn), so the gate releases a conv only once it has been seen working
	// AND then gone idle — "has had its beat". Persisted so the observation
	// survives a restart.
	Activated []string `json:"activated"`
	// SpawnedConvs maps every spawned agent's template-name → conv, accumulated
	// across waves, for the final work-pattern routing.
	SpawnedConvs map[string]string `json:"spawned_convs"`
	// SpawnedOrder is the conv spawn order across all waves (the "all"
	// work-pattern target + broadcast audience).
	SpawnedOrder []string `json:"spawned_order"`
	// WaveDeadline is the max-wait deadline for the CURRENT gate (Waves at
	// NextWave-1). Past it, the runner spawns the next wave regardless.
	WaveDeadline time.Time `json:"wave_deadline"`

	UpdatedAt time.Time `json:"-"`

	// MadeByPeer is the linked machine that deployed the template, "" for none. It has a column of
	// its own, not a place in the state.
	MadeByPeer string `json:"-"`
}

// WaveGroup is one wave of the plan: a wave number and the template agents that
// spawn together in it, in ordinal order.
type WaveGroup struct {
	Wave   int                  `json:"wave"`
	Agents []GroupTemplateAgent `json:"agents"`
}

// WavePerAgentWorktrees is the persisted per-agent worktree creation policy for
// staged template deploys.
type WavePerAgentWorktrees struct {
	Repo          string `json:"repo"`
	FromBranch    string `json:"from_branch,omitempty"`
	BranchPrefix  string `json:"branch_prefix,omitempty"`
	WorktreeAsCwd bool   `json:"worktree_as_cwd,omitempty"`
	// Borrow is what the agent that asked for the deployment showed that it can
	// read of what the repository borrows from; nil when it wasn't asked. The
	// daemon sets it, never a request. See repogit.Options.
	Borrow *[]string `json:"borrow,omitempty"`
}

// PendingWaves is the count of waves not yet spawned (NextWave..end).
func (c *WaveChoreography) PendingWaves() int {
	n := len(c.Waves) - c.NextWave
	if n < 0 {
		return 0
	}
	return n
}

// UpsertWaveChoreography writes (creates or replaces) a group's choreography
// row. The whole struct is marshalled into the `state` blob; group_id /
// group_name / updated_at are the queryable columns.
func UpsertWaveChoreography(c *WaveChoreography) error {
	return StartWaveChoreography(c, ChangeBy{Peer: c.MadeByPeer})
}

// StartWaveChoreography is UpsertWaveChoreography for a deployment that by has just asked for.
func StartWaveChoreography(c *WaveChoreography, by ChangeBy) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requirePeerTrustTx(tx, by); err != nil {
		return err
	}
	c.MadeByPeer = by.Peer
	blob, err := json.Marshal(c)
	if err != nil {
		return err
	}
	now := dbTime(time.Now().UTC())
	if _, err := tx.Exec(`
		INSERT INTO group_wave_choreography (group_id, group_name, state, made_by_peer, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(group_id) DO UPDATE SET
			group_name = excluded.group_name,
			state      = excluded.state,
			made_by_peer = excluded.made_by_peer,
			updated_at = excluded.updated_at`,
		c.GroupID, c.GroupName, string(blob), c.MadeByPeer, now); err != nil {
		return err
	}
	return tx.Commit()
}

// AdvanceWaveChoreography stores the progress of a deployment that is still on, and reports
// whether it is: its group may have been deleted meanwhile, or the trust in the machine that
// deployed it have ended.
func AdvanceWaveChoreography(c *WaveChoreography) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	blob, err := json.Marshal(c)
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE group_wave_choreography SET group_name=?, state=?, updated_at=? WHERE group_id=?`,
		c.GroupName, string(blob), dbTime(time.Now().UTC()), c.GroupID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// GetWaveChoreography returns a group's choreography row, or (nil, nil) when
// the group has none.
func GetWaveChoreography(groupID int64) (*WaveChoreography, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	c, err := scanWaveChoreography(d.QueryRow(
		`SELECT group_id, group_name, state, made_by_peer, updated_at FROM group_wave_choreography WHERE group_id = ?`, groupID))
	if err == nil && c != nil {
		resolveWaveTemplateName(d, c)
	}
	return c, err
}

// ListWaveChoreographies returns every pending choreography row — the wave
// runner's per-tick worklist. Ordered by group_id for determinism.
func ListWaveChoreographies() ([]*WaveChoreography, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(
		`SELECT group_id, group_name, state, made_by_peer, updated_at FROM group_wave_choreography ORDER BY group_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*WaveChoreography{}
	for rows.Next() {
		c, err := scanWaveChoreography(rows)
		if err != nil {
			return nil, err
		}
		resolveWaveTemplateName(d, c)
		out = append(out, c)
	}
	return out, rows.Err()
}

func resolveWaveTemplateName(d *sql.DB, c *WaveChoreography) {
	if c.TemplateID <= 0 {
		return
	}
	var name string
	if err := d.QueryRow(`SELECT name FROM group_templates WHERE id = ?`, c.TemplateID).Scan(&name); err == nil {
		c.TemplateName = name
	}
}

// DeleteWaveChoreography removes a group's choreography row (the last wave
// landed, or the deploy was cancelled). Idempotent.
func DeleteWaveChoreography(groupID int64) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM group_wave_choreography WHERE group_id = ?`, groupID)
	return err
}

func scanWaveChoreography(s rowScanner) (*WaveChoreography, error) {
	var groupID int64
	var groupName, state, madeByPeer string
	var updatedAt dbTimestamp
	if err := s.Scan(&groupID, &groupName, &state, &madeByPeer, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var c WaveChoreography
	if err := json.Unmarshal([]byte(state), &c); err != nil {
		return nil, err
	}
	c.GroupID = groupID
	c.GroupName = groupName
	c.MadeByPeer = madeByPeer
	c.UpdatedAt = updatedAt.Time()
	// Non-nil slices/maps so callers can range/index safely.
	if c.GatingConvs == nil {
		c.GatingConvs = []string{}
	}
	if c.Activated == nil {
		c.Activated = []string{}
	}
	if c.SpawnedConvs == nil {
		c.SpawnedConvs = map[string]string{}
	}
	if c.SpawnedOrder == nil {
		c.SpawnedOrder = []string{}
	}
	return &c, nil
}
