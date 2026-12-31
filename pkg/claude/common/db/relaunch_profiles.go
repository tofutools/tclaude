package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const RelaunchProfileVersion = 1

// TemporaryHarnessBuiltinModeSource is the attribution paired with the reversible
// operator override on every relaunch surface.
const TemporaryHarnessBuiltinModeSource = "temporary dashboard unlock"

// AssignedSandboxImplementationSource is the attribution paired with a durable
// operator reassignment of an existing agent's sandbox implementation. It is not
// a resolution tier: no spawn profile chose this posture, an operator replaced it
// after the fact, and the badge must say so rather than keep crediting whichever
// tier supplied the mode this assignment overwrote.
const AssignedSandboxImplementationSource = "operator sandbox assignment"

// AgentRelaunchProfile is mutable launch intent owned by the stable agent.
//
// The Go identifiers on its sandbox-mode fields say harness-builtin; the
// persisted spellings do not (TCL-1023). The column is still `sandbox_mode`,
// its attribution `sandbox_mode_source`, and the durable override key
// `temporary_sandbox_mode`, because renaming a persisted name buys nothing a
// reader of this code gains from the field name and costs a migration plus a
// rewrite of every AgentRelaunchProfile JSON blob already on disk. The same
// holds for the dashboard payload keys and the session-state file's
// `sandboxMode`: those are wire and on-disk compatibility surfaces and keep
// their spelling deliberately.
//
// What the rename does guarantee is narrower and is the property to preserve:
// no Go IDENTIFIER anywhere in the tree calls this axis a bare `sandbox mode`
// any more. A new field or local that does is reintroducing the ambiguity this
// rename removed — the persisted keys are the exception, not the precedent.
// Pointer fields distinguish an observed/selected zero value from unknown
// legacy state. Unknown authority-bearing values are resolved fail-closed by
// the lifecycle layer rather than silently replaced with today's defaults.
type AgentRelaunchProfile struct {
	Version            int     `json:"version"`
	HarnessBuiltinMode *string `json:"sandbox_mode,omitempty"`
	// SandboxImplementation is the durable owner of OS-level confinement.
	// nil is legacy/unknown; harness-builtin is the explicit compatibility
	// default for every new launch.
	SandboxImplementation *string `json:"sandbox_implementation,omitempty"`
	// HarnessBuiltinModeSource names the resolution tier that CHOSE HarnessBuiltinMode — an
	// explicit flag, or the named/group-default/global-default spawn profile
	// that carried it. It is durable because the badge attributes the launch's
	// containment to it, and an agent that has been relaunched a few times must
	// not lose that attribution and fall back to an anonymous "this launch".
	// nil = unknown (legacy record, or a launch that recorded none).
	HarnessBuiltinModeSource *string `json:"sandbox_mode_source,omitempty"`
	// TemporaryHarnessBuiltinMode is a reversible operator override applied only to
	// relaunches of this stable agent. HarnessBuiltinMode above remains the agent's
	// normal posture so clearing this field restores the exact recorded mode
	// instead of trying to reconstruct it from the currently-running session.
	//
	// The override lives in the existing versioned JSON spine rather than a
	// session row because it must survive the stop→resume gap and daemon
	// restarts. Session projection deliberately never copies it from process
	// telemetry; only the explicit operator action sets or clears it.
	TemporaryHarnessBuiltinMode *string `json:"temporary_sandbox_mode,omitempty"`
	ApprovalPolicy              *string `json:"approval_policy,omitempty"`
	ToolGovernance              *string `json:"tools,omitempty"`
	ApprovalAutoReview          *bool   `json:"approval_auto_review,omitempty"`
	ModelProxy                  *string `json:"model_proxy,omitempty"`
	ModelID                     *string `json:"model_id,omitempty"`
	Effort                      *string `json:"effort,omitempty"`
	ContextWindowSize           *int64  `json:"context_window_size,omitempty"`
	// ConfiguredContextWindowMax is the Copilot launch-intent cap. It is
	// deliberately distinct from ContextWindowSize, which is an observed
	// context snapshot used by status/dashboard projections.
	ConfiguredContextWindowMax *int64 `json:"context_window_max,omitempty"`
	// CopilotAPI is the durable "this agent is driven over the Copilot API
	// rather than tmux send-keys" posture. nil means unknown/legacy, which
	// resolves to the send-keys path — so an agent recorded before this field
	// existed relaunches exactly as it did before. See TCL-1053.
	CopilotAPI *bool `json:"copilot_api,omitempty"`
	// CopilotAPISource names the resolution tier that CHOSE CopilotAPI — an
	// explicit request, or the named/group-default/global-default spawn profile
	// that carried it — or the harness default when NOBODY chose and the value
	// above is merely what the resolver landed on.
	//
	// It exists because CopilotAPI alone cannot answer "did anyone choose this".
	// relaunchProfileForSpawn freezes the field NON-NIL for every Copilot launch
	// on purpose, so a relaunch replays "this agent is on send-keys" as a known
	// posture rather than an unknown one a later profile edit could fill in
	// differently. That makes non-nil mean "this launch had a posture", which is
	// a different question from "an operator decided this" — and a from-group
	// snapshot asks the second one. Reading the second off the first records an
	// observed default as a curated decision, which then speaks for its tier at
	// the next deploy and suppresses a group default (TCL-1090).
	//
	// Provenance travels BESIDE the value rather than being encoded in nil-ness
	// precisely because nil-ness is already load-bearing for the freeze above.
	// Making nil mean "unset" here would re-open the field to the tier stack at
	// relaunch and let a later group-default edit move an agent onto the
	// API drive it never chose. nil = unknown (legacy record, or a launch that
	// recorded none). Mirrors HarnessBuiltinModeSource.
	CopilotAPISource *string `json:"copilot_api_source,omitempty"`
	// PiDrive is the durable "this pi agent is driven through tclaude's
	// extension channel rather than tmux send-keys" posture, frozen at birth
	// for a pi agent. nil (legacy, or another harness) is send-keys.
	PiDrive *bool `json:"pi_drive,omitempty"`
	// CodexAppServer is the durable per-conversation Codex drive selection.
	// nil means legacy/unknown and resolves to send-keys.
	CodexAppServer       *bool   `json:"codex_app_server,omitempty"`
	CodexAppServerSource *string `json:"codex_app_server_source,omitempty"`
	// CodexStateRoot is the exact host-side state directory used by the launch
	// wrapper. Source records whether CODEX_HOME or HOME selected it. Both are
	// durable so recovery does not accidentally consult the daemon's own home.
	CodexStateRoot       *string `json:"codex_state_root,omitempty"`
	CodexStateRootSource *string `json:"codex_state_root_source,omitempty"`
	// FastMode preserves an explicit Codex tier across relaunches. nil means
	// inherit config.toml; true/false force fast/standard respectively.
	FastMode *bool `json:"fast_mode,omitempty"`
	// FastModeAtLaunch is the effective Fast state observed from the main Codex
	// config when an inherited launch began. It is display/runtime evidence, not
	// relaunch intent: FastMode remains nil so later launches keep inheriting.
	FastModeAtLaunch       *bool   `json:"fast_mode_at_launch,omitempty"`
	AskUserQuestionTimeout *string `json:"ask_user_question_timeout,omitempty"`
	RemoteControl          *bool   `json:"remote_control,omitempty"`
	AutoMemory             *bool   `json:"auto_memory,omitempty"`
	// PeerMessaging is the durable "leave Claude Code's own cross-session
	// messaging alone" intent. nil means unknown/legacy, which resolves to OFF
	// at the spawn boundary — the same default a fresh launch gets.
	PeerMessaging *bool `json:"peer_messaging,omitempty"`
	// SSHWorkaround is the durable Codex Git-over-SSH compatibility posture.
	// nil means unknown/legacy; false is an explicit opt-out.
	SSHWorkaround *bool `json:"ssh_workaround,omitempty"`
	// SSHWorkaroundSource is SSHWorkaround's attribution, for the same reason and
	// with the same contract as CopilotAPISource above: relaunchProfileForSpawn
	// freezes SSHWorkaround non-nil for EVERY launch (not even harness-gated), so
	// non-nil cannot distinguish a curated opt-out from the resolver's default.
	// nil = unknown (legacy record, or a launch that recorded none).
	SSHWorkaroundSource *string `json:"ssh_workaround_source,omitempty"`
	// AutoCompactWindow is the durable CLAUDE_CODE_AUTO_COMPACT_WINDOW token
	// count ("" = known intent to pin nothing; nil = unknown/legacy). Distinct
	// from ContextWindowSize above, which is an OBSERVED statusline value used to
	// re-derive a 1M model's suffix — this one is operator intent.
	AutoCompactWindow *string `json:"auto_compact_window,omitempty"`
	// ContextFeatures is the durable startup-context trim map (slug → "on" |
	// "off"). A non-nil pointer to a possibly-empty map means "known intent",
	// which is what lets an agent deliberately trimmed back to nothing stay that
	// way across a relaunch instead of reverting to unknown/legacy. See TCL-597.
	ContextFeatures *map[string]string `json:"context_features,omitempty"`
	// MorphProfile labels the spawn profile the last morph applied ("" =
	// free-form or never morphed). PreviousMorphForm is the form that morph
	// replaced, for `agent morph --back`. PendingMorph is a requested morph
	// waiting for the agent to go idle. Session projection never writes these;
	// the merge path copies the existing profile, so they survive it.
	MorphProfile      string             `json:"morph_profile,omitempty"`
	PreviousMorphForm *AgentMorphForm    `json:"previous_morph_form,omitempty"`
	PendingMorph      *AgentPendingMorph `json:"pending_morph,omitempty"`
}

// ConversationResumeProfile is the durable resume identity intrinsic to one
// harness conversation. It is deliberately independent of agents so ordinary
// non-agent conversations and the standalone conv CLI retain their own
// lifetime and never need an agent row.
type ConversationResumeProfile struct {
	Version          int    `json:"version"`
	Harness          string `json:"harness"`
	Cwd              string `json:"cwd"`
	ResumeProvenance string `json:"resume_provenance,omitempty"`
	// ExplicitResumeDir asks the harness to override the transcript's original cwd.
	ExplicitResumeDir bool `json:"explicit_resume_dir,omitempty"`
	// SourceSession* is a projection watermark, not resume authority. It keeps
	// a late hook from an older process generation of the same conversation
	// from rolling durable state backward.
	SourceSessionID        string `json:"source_session_id,omitempty"`
	SourceSessionCreatedAt string `json:"source_session_created_at,omitempty"`
	SourceSessionRowID     int64  `json:"source_session_row_id,omitempty"`
	// FallbackRelaunch preserves the last known launch posture for ordinary,
	// unmanaged conversations. Managed lifecycle always prefers the stable
	// agent's profile; keeping this copy makes the plain conversation/session
	// CLI independent of prunable process rows without turning a conversation
	// snapshot into mutable agent policy.
	FallbackRelaunch *AgentRelaunchProfile `json:"fallback_relaunch,omitempty"`
}

func stringPtr(v string) *string { return &v }
func boolPtr(v bool) *bool       { return &v }
func int64Ptr(v int64) *int64    { return &v }

func encodeRelaunchProfile(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeAgentRelaunchProfile(raw string) (*AgentRelaunchProfile, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var p AgentRelaunchProfile
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("decode agent relaunch profile: %w", err)
	}
	if p.Version != RelaunchProfileVersion {
		return nil, fmt.Errorf("unsupported agent relaunch profile version %d", p.Version)
	}
	return &p, nil
}

func decodeConversationResumeProfile(raw string) (*ConversationResumeProfile, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var p ConversationResumeProfile
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("decode conversation resume profile: %w", err)
	}
	if p.Version != RelaunchProfileVersion {
		return nil, fmt.Errorf("unsupported conversation resume profile version %d", p.Version)
	}
	if p.FallbackRelaunch != nil && p.FallbackRelaunch.Version != RelaunchProfileVersion {
		return nil, fmt.Errorf("unsupported conversation fallback relaunch profile version %d", p.FallbackRelaunch.Version)
	}
	return &p, nil
}

// AgentRelaunchProfileForConv loads the stable actor's durable launch intent.
// nil means the conversation is not an agent or legacy state could not be
// reconstructed; it never falls back to a session row.
func AgentRelaunchProfileForConv(convID string) (*AgentRelaunchProfile, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var raw string
	err = d.QueryRow(`SELECT a.relaunch_profile
		FROM agent_conversations ac
		JOIN agents a ON a.agent_id = ac.agent_id
		WHERE ac.conv_id = ?`, strings.TrimSpace(convID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeAgentRelaunchProfile(raw)
}

// ConversationResumeCwds returns the distinct directories harnessName
// conversations were recorded in.
func ConversationResumeCwds(harnessName string) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT DISTINCT json_extract(profile_json, '$.cwd') FROM conversation_resume_profiles
		WHERE json_extract(profile_json, '$.harness') = ? AND json_extract(profile_json, '$.cwd') != ''`, harnessName)
	if err != nil {
		return nil, fmt.Errorf("list conversation resume directories: %w", err)
	}
	defer rows.Close()
	var cwds []string
	for rows.Next() {
		var cwd string
		if err := rows.Scan(&cwd); err != nil {
			return nil, err
		}
		cwds = append(cwds, cwd)
	}
	return cwds, rows.Err()
}

// ConversationResumeProfileForConv loads conversation-owned resume facts. It
// never consults sessions and works for conversations without an agent.
func ConversationResumeProfileForConv(convID string) (*ConversationResumeProfile, error) {
	profile, _, err := ConversationResumeProfileRaw(convID)
	return profile, err
}

// ConversationResumeProfileRaw returns the stored bytes as a compare-and-swap
// token. Re-encoding can change key order, escaping or unknown fields.
func ConversationResumeProfileRaw(convID string) (*ConversationResumeProfile, string, error) {
	d, err := Open()
	if err != nil {
		return nil, "", err
	}
	var raw string
	err = d.QueryRow(`SELECT profile_json FROM conversation_resume_profiles WHERE conv_id = ?`,
		strings.TrimSpace(convID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	profile, err := decodeConversationResumeProfile(raw)
	return profile, raw, err
}

func SetAgentRelaunchProfile(agentID string, profile AgentRelaunchProfile) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return errors.New("SetAgentRelaunchProfile: agent_id required")
	}
	if profile.Version != RelaunchProfileVersion {
		return fmt.Errorf("SetAgentRelaunchProfile: unsupported version %d", profile.Version)
	}
	raw, err := encodeRelaunchProfile(profile)
	if err != nil {
		return err
	}
	d, err := Open()
	if err != nil {
		return err
	}
	res, err := d.Exec(`UPDATE agents SET relaunch_profile = ? WHERE agent_id = ?`, raw, agentID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("SetAgentRelaunchProfile: agent %s does not exist", agentID)
	}
	return nil
}

// SetAgentCodexAppServerSelectionForConv records an operator's explicit drive
// choice without exposing the whole relaunch-profile writer to lifecycle
// callers. The read/modify/write is transactional so unrelated durable launch
// intent is preserved.
func SetAgentCodexAppServerSelectionForConv(convID string, selected bool, source string) error {
	convID = strings.TrimSpace(convID)
	source = strings.TrimSpace(source)
	if convID == "" || source == "" {
		return errors.New("SetAgentCodexAppServerSelectionForConv: conversation and source required")
	}
	return setAgentRelaunchFieldsForConv(convID, "SetAgentCodexAppServerSelectionForConv", func(p *AgentRelaunchProfile) {
		p.CodexAppServer = boolPtr(selected)
		p.CodexAppServerSource = stringPtr(source)
	})
}

// SetAgentPiDriveForConv records whether a pi agent is driven through
// tclaude's pi extension. The drive has no session column or session-new flag:
// the extension asks agentd (pi_drive.go), which reads it from here, so a
// clone or an imported agent that should keep the drive needs it written on
// its own new agent.
func SetAgentPiDriveForConv(convID string, on bool) error {
	return setAgentRelaunchFieldsForConv(convID, "SetAgentPiDriveForConv", func(p *AgentRelaunchProfile) {
		p.PiDrive = boolPtr(on)
	})
}

// SetAgentToolGovernanceForConv records what a conv's agent may do with its harness's tools. The
// session row does not keep it.
func SetAgentToolGovernanceForConv(convID, tools string) error {
	return setAgentRelaunchFieldsForConv(convID, "SetAgentToolGovernanceForConv", func(p *AgentRelaunchProfile) {
		p.ToolGovernance = &tools
	})
}

// setAgentRelaunchFieldsForConv applies a field change to the conv's agent
// relaunch profile in one transaction, starting an empty profile when the
// agent has none yet, so unrelated durable launch intent is preserved.
func setAgentRelaunchFieldsForConv(convID, caller string, apply func(*AgentRelaunchProfile)) error {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return errors.New(caller + ": conversation required")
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

	var agentID, raw string
	err = tx.QueryRow(`SELECT a.agent_id, a.relaunch_profile
		FROM agent_conversations ac
		JOIN agents a ON a.agent_id = ac.agent_id
		WHERE ac.conv_id = ?`, convID).Scan(&agentID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: conversation %s is not an agent", caller, convID)
	}
	if err != nil {
		return err
	}
	profile, err := decodeAgentRelaunchProfile(raw)
	if err != nil {
		return err
	}
	if profile == nil {
		profile = &AgentRelaunchProfile{Version: RelaunchProfileVersion}
	}
	apply(profile)
	encoded, err := encodeRelaunchProfile(*profile)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agents SET relaunch_profile = ? WHERE agent_id = ?`, encoded, agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetAgentFastModeAtLaunchForConv records runtime evidence for the current
// launch without changing FastMode, which remains the durable relaunch intent.
// A nil observation clears stale evidence when the new launch could not be
// inspected.
func SetAgentFastModeAtLaunchForConv(convID string, observed *bool) error {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return errors.New("SetAgentFastModeAtLaunchForConv: conversation required")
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

	var agentID, raw string
	err = tx.QueryRow(`SELECT a.agent_id, a.relaunch_profile
		FROM agent_conversations ac
		JOIN agents a ON a.agent_id = ac.agent_id
		WHERE ac.conv_id = ?`, convID).Scan(&agentID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("SetAgentFastModeAtLaunchForConv: conversation %s is not an agent", convID)
	}
	if err != nil {
		return err
	}
	profile, err := decodeAgentRelaunchProfile(raw)
	if err != nil {
		return err
	}
	if profile == nil {
		profile = &AgentRelaunchProfile{Version: RelaunchProfileVersion}
	}
	profile.FastModeAtLaunch = observed
	encoded, err := encodeRelaunchProfile(*profile)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agents SET relaunch_profile = ? WHERE agent_id = ?`, encoded, agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetTemporaryHarnessBuiltinMode atomically sets or clears a stable agent's temporary
// sandbox override. When enabling it, normalMode/normalImplementation/
// normalSource freeze the already-resolved normal launch posture if the
// agent's durable fields are still unknown (legacy agents); this prevents the
// first overridden session projection from becoming the only remaining
// sandbox evidence.
//
// A nil override clears the temporary state. A non-nil override is stored
// verbatim after lifecycle-layer validation.
func SetTemporaryHarnessBuiltinMode(
	agentID string,
	normalMode string,
	normalImplementation string,
	normalSource string,
	override *string,
) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return errors.New("SetTemporaryHarnessBuiltinMode: agent_id required")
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

	var raw string
	err = tx.QueryRow(`SELECT relaunch_profile FROM agents WHERE agent_id = ?`,
		agentID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("SetTemporaryHarnessBuiltinMode: unknown agent %s", agentID)
	}
	if err != nil {
		return err
	}
	profile, err := decodeAgentRelaunchProfile(raw)
	if err != nil {
		return err
	}
	if profile == nil {
		profile = &AgentRelaunchProfile{Version: RelaunchProfileVersion}
	}
	if override != nil {
		mode := strings.TrimSpace(*override)
		if mode == "" {
			return errors.New("SetTemporaryHarnessBuiltinMode: override mode required")
		}
		if profile.HarnessBuiltinMode == nil {
			profile.HarnessBuiltinMode = stringPtr(strings.TrimSpace(normalMode))
		}
		if profile.SandboxImplementation == nil {
			profile.SandboxImplementation = stringPtr(strings.TrimSpace(normalImplementation))
		}
		if profile.HarnessBuiltinModeSource == nil {
			profile.HarnessBuiltinModeSource = stringPtr(strings.TrimSpace(normalSource))
		}
		profile.TemporaryHarnessBuiltinMode = &mode
	} else {
		// The restore caller passes the already-resolved normal implementation.
		// Besides keeping a normal clear idempotent, this repairs temporary
		// overrides created by versions that projected harness-builtin over the
		// durable tclaude-layer value; lifecycle recovered that value
		// from the pre-override session history before reaching this write.
		if profile.TemporaryHarnessBuiltinMode != nil &&
			strings.TrimSpace(normalImplementation) != "" {
			profile.SandboxImplementation =
				stringPtr(strings.TrimSpace(normalImplementation))
		}
		profile.TemporaryHarnessBuiltinMode = nil
	}
	encoded, err := encodeRelaunchProfile(*profile)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agents SET relaunch_profile = ? WHERE agent_id = ?`,
		encoded, agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetTemporaryHarnessBuiltinModeForConv is a routing adapter for callers that only
// have a conversation generation. The state itself is always keyed by agent.
func SetTemporaryHarnessBuiltinModeForConv(
	convID string,
	normalMode string,
	normalImplementation string,
	normalSource string,
	override *string,
) error {
	agentID, err := AgentIDForConv(convID)
	if err != nil {
		return err
	}
	if agentID == "" {
		return fmt.Errorf("SetTemporaryHarnessBuiltinModeForConv: conversation %s is not an agent", convID)
	}
	return SetTemporaryHarnessBuiltinMode(
		agentID, normalMode, normalImplementation, normalSource, override,
	)
}

// TemporaryHarnessBuiltinModeForConv reports the active reversible sandbox override
// on a stable agent. ok=false means normal relaunch behavior.
func TemporaryHarnessBuiltinModeForConv(convID string) (mode string, ok bool, err error) {
	agentID, err := AgentIDForConv(convID)
	if err != nil || agentID == "" {
		return "", false, err
	}
	return TemporaryHarnessBuiltinModeForAgent(agentID)
}

// TemporaryHarnessBuiltinModeForAgent reads the override by its actual durable key.
// Conversation-based callers are only routing adapters; rotations must not
// move or duplicate this state.
func TemporaryHarnessBuiltinModeForAgent(agentID string) (mode string, ok bool, err error) {
	d, err := Open()
	if err != nil {
		return "", false, err
	}
	var raw string
	err = d.QueryRow(`SELECT relaunch_profile FROM agents WHERE agent_id = ?`,
		strings.TrimSpace(agentID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	profile, err := decodeAgentRelaunchProfile(raw)
	if err != nil || profile == nil || profile.TemporaryHarnessBuiltinMode == nil {
		return "", false, err
	}
	return strings.TrimSpace(*profile.TemporaryHarnessBuiltinMode), true, nil
}

// ErrTemporarySandboxOverrideActive rejects a durable posture write while the
// reversible dashboard unlock is in force. The two states are layered — the
// override deliberately preserves the normal posture underneath so restore can
// put it back byte-for-byte — so writing the normal posture from under an active
// override would silently change what "restore" restores.
var ErrTemporarySandboxOverrideActive = errors.New(
	"this agent is running under the temporary sandbox unlock; restore its normal sandbox first")

// AssignAgentSandboxImplementation durably rewrites the sandbox posture a stable
// agent will RELAUNCH under: the implementation that owns OS-level confinement,
// the harness-builtin mode that implementation implies, and the attribution for
// that mode.
//
// All three move together because they are one posture. The implementation
// decides what the harness's own sandbox may be — `resource-only` and `off`
// resolve every harness to its no-confinement mode — so recording a new
// implementation while leaving the old mode behind would leave the durable
// record describing a launch that never happens. The caller resolves both values
// through the harness layer (harness.ResolveSandboxImplementationMode) and passes
// the results; this function only persists them atomically.
//
// The source is the operator attribution for the assignment, not a spawn-profile
// tier: the mode is no longer the one any profile chose, and crediting the
// original tier for a posture an operator replaced is the false attribution the
// relaunch profile's HarnessBuiltinModeSource exists to prevent.
func AssignAgentSandboxImplementation(
	agentID string,
	implementation string,
	harnessBuiltinMode string,
	source string,
) error {
	return assignAgentSandboxImplementation(agentID, implementation, harnessBuiltinMode, source, false)
}

// AssignAgentSandboxImplementationLeavingOpenCodeState also forgets the agent's
// OpenCode state allocation, in the same transaction: the allocation says where
// lookups read the conversation, the posture says where the agent runs, and
// they must not disagree after a crash.
func AssignAgentSandboxImplementationLeavingOpenCodeState(
	agentID string,
	implementation string,
	harnessBuiltinMode string,
	source string,
) error {
	return assignAgentSandboxImplementation(agentID, implementation, harnessBuiltinMode, source, true)
}

func assignAgentSandboxImplementation(
	agentID string,
	implementation string,
	harnessBuiltinMode string,
	source string,
	forgetOpenCodeState bool,
) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return errors.New("AssignAgentSandboxImplementation: agent_id required")
	}
	implementation = strings.TrimSpace(implementation)
	if implementation == "" {
		return errors.New("AssignAgentSandboxImplementation: implementation required")
	}
	harnessBuiltinMode = strings.TrimSpace(harnessBuiltinMode)
	if harnessBuiltinMode == "" {
		return errors.New("AssignAgentSandboxImplementation: harness-builtin mode required")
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

	var raw string
	err = tx.QueryRow(`SELECT relaunch_profile FROM agents WHERE agent_id = ?`,
		agentID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("AssignAgentSandboxImplementation: unknown agent %s", agentID)
	}
	if err != nil {
		return err
	}
	profile, err := decodeAgentRelaunchProfile(raw)
	if err != nil {
		return err
	}
	if profile == nil {
		profile = &AgentRelaunchProfile{Version: RelaunchProfileVersion}
	}
	if profile.TemporaryHarnessBuiltinMode != nil {
		return ErrTemporarySandboxOverrideActive
	}
	profile.SandboxImplementation = stringPtr(implementation)
	profile.HarnessBuiltinMode = stringPtr(harnessBuiltinMode)
	profile.HarnessBuiltinModeSource = stringPtr(strings.TrimSpace(source))
	encoded, err := encodeRelaunchProfile(*profile)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agents SET relaunch_profile = ? WHERE agent_id = ?`,
		encoded, agentID); err != nil {
		return err
	}
	if forgetOpenCodeState {
		if _, err := tx.Exec(`DELETE FROM opencode_agent_state_allocations WHERE agent_id = ?`, agentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EditResumeDirectory changes only start-folder facts. Reject a concurrent
// projection or a conversation switch instead of replacing newer launch intent.
func EditResumeDirectory(agentID, convID, expectedRaw, dir, provenance string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	result, err := d.Exec(`UPDATE conversation_resume_profiles SET
 profile_json=json_set(profile_json, '$.cwd', ?, '$.resume_provenance', ?, '$.explicit_resume_dir', json('true')),
 updated_at=?
 WHERE conv_id=? AND profile_json=? AND EXISTS (
 SELECT 1 FROM agents WHERE agent_id=? AND current_conv_id=?
 )`, dir, provenance, dbTime(time.Now().UTC()), convID, expectedRaw, agentID, convID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return errors.New("resume settings changed; refresh the roster and try again")
	}
	return nil
}

func SetConversationResumeProfile(convID string, profile ConversationResumeProfile) error {
	d, err := Open()
	if err != nil {
		return err
	}
	return setConversationResumeProfile(d, convID, profile)
}

func setConversationResumeProfile(q dbExecQuerier, convID string, profile ConversationResumeProfile) error {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return errors.New("SetConversationResumeProfile: conv_id required")
	}
	if profile.Version != RelaunchProfileVersion {
		return fmt.Errorf("SetConversationResumeProfile: unsupported version %d", profile.Version)
	}
	raw, err := encodeRelaunchProfile(profile)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO conversation_resume_profiles (conv_id, profile_json, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(conv_id) DO UPDATE SET profile_json = excluded.profile_json, updated_at = excluded.updated_at`,
		convID, raw, dbTime(time.Now().UTC()))
	return err
}

// SetSessionConfiguredContextWindowMax records the configured Copilot meter
// denominator in the conversation fallback owned by the session's
// conversation. The cap is tclaude launch intent, not a sessions observation
// column, so it must be updated directly alongside the other relaunch facts.
// Managed agents also keep the stable agent profile; this fallback write makes
// a direct `session new --context-window-max` survive the next resume.
func SetSessionConfiguredContextWindowMax(sessionID string, value int64) error {
	return updateSessionFallbackRelaunch(sessionID, func(fallback *AgentRelaunchProfile) {
		max := value
		fallback.ConfiguredContextWindowMax = &max
	})
}

// SetSessionCopilotAPI records whether this session is driven over the Copilot
// API rather than tmux send-keys, in the same conversation fallback and for the
// same reason as SetSessionConfiguredContextWindowMax above: the posture is
// tclaude launch intent with no sessions column of its own, and a direct
// `session new --copilot-api` must survive the next resume.
func SetSessionCopilotAPI(sessionID string, value bool) error {
	return updateSessionFallbackRelaunch(sessionID, func(fallback *AgentRelaunchProfile) {
		api := value
		fallback.CopilotAPI = &api
	})
}

func SetSessionCodexAppServer(sessionID string, value bool) error {
	return updateSessionFallbackRelaunch(sessionID, func(fallback *AgentRelaunchProfile) {
		selected := value
		fallback.CodexAppServer = &selected
	})
}

func SetConversationCodexAppServer(convID, harnessName, cwd string, value bool) error {
	return updateConversationFallbackRelaunch(convID, harnessName, cwd,
		func(fallback *AgentRelaunchProfile) {
			selected := value
			fallback.CodexAppServer = &selected
		})
}

// SetSessionFastMode records explicit Codex service-tier intent. An empty mode
// clears the field back to inherit; on/off become true/false.
func SetSessionFastMode(sessionID, mode string) error {
	return updateSessionFallbackRelaunch(sessionID, func(fallback *AgentRelaunchProfile) {
		switch strings.TrimSpace(mode) {
		case "on":
			value := true
			fallback.FastMode = &value
		case "off":
			value := false
			fallback.FastMode = &value
		default:
			fallback.FastMode = nil
		}
	})
}

// SetConversationCopilotAPI records a conversation's Copilot drive from the
// daemon, at the moment its conversation id first becomes real.
//
// # Why this exists next to SetSessionCopilotAPI
//
// SetSessionCopilotAPI is written by the LAUNCHED PROCESS, keyed by a session
// row, and only after that row and the pane exist. That was adequate while the
// posture drove a dashboard badge. It stopped being adequate when TCL-1058 made
// the same record decide whether a message travels over RPC or is TYPED into
// the pane, because it leaves two holes a routing decision cannot have:
//
//   - a WINDOW. Between the pane coming up and the child's write there is a live,
//     addressable conversation with no recorded posture, and "no record" is
//     indistinguishable from "this agent chose keystrokes".
//   - a PERMANENT LOSS. That write is best-effort by design (it must never fail a
//     healthy launch), and for a conversation with no stable agent profile of its
//     own — every clone, and every direct `session new --copilot-api` — it is the
//     ONLY writer. One lost write leaves the conversation reading as send-keys
//     for the rest of its life.
//
// This is keyed by conv id precisely because it runs before any session row is
// guaranteed to exist. harnessName and cwd seed a conversation profile that has
// none yet; they are ignored when one already does, since the launch's own
// projection owns those fields.
//
// Recorded for a Copilot launch even when false, which is the same rule
// relaunchProfileForSpawn follows and for the same reason: a KNOWN "this agent
// is on send-keys" is a different fact from an unknown one, and only the first
// may be acted on.
func SetConversationCopilotAPI(convID, harnessName, cwd string, value bool) error {
	return updateConversationFallbackRelaunch(convID, harnessName, cwd,
		func(fallback *AgentRelaunchProfile) {
			api := value
			fallback.CopilotAPI = &api
		})
}

// SetConversationCodexStateRoot records the wrapper-visible Codex store for a
// conversation whose stable clone actor may not exist yet. Managed agents also
// freeze the same values in AgentRelaunchProfile at birth.
func SetConversationCodexStateRoot(convID, harnessName, cwd, root, source string) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return errors.New("SetConversationCodexStateRoot: root required")
	}
	return updateConversationFallbackRelaunch(convID, harnessName, cwd,
		func(fallback *AgentRelaunchProfile) {
			fallback.CodexStateRoot = stringPtr(root)
			fallback.CodexStateRootSource = stringPtr(strings.TrimSpace(source))
		})
}

// SetConversationFastModeAtLaunch records the effective state for launches
// whose stable actor may not exist yet (notably clones). It remains runtime
// evidence and never fills the explicit FastMode intent field.
func SetConversationFastModeAtLaunch(convID, harnessName, cwd string, observed *bool) error {
	return updateConversationFallbackRelaunch(convID, harnessName, cwd,
		func(fallback *AgentRelaunchProfile) {
			fallback.FastModeAtLaunch = observed
		})
}

// updateConversationFallbackRelaunch is the conv-keyed twin of
// updateSessionFallbackRelaunch. A conversation with no profile yet is SEEDED
// from harnessName/cwd rather than skipped: the callers that need this run
// before the launch's own projection, so "no row yet" is the ordinary case
// rather than the missing-conversation case updateSessionFallbackRelaunch
// treats as a no-op.
func updateConversationFallbackRelaunch(
	convID, harnessName, cwd string, apply func(*AgentRelaunchProfile),
) error {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return errors.New("updateConversationFallbackRelaunch: conv_id required")
	}
	conversation, err := ConversationResumeProfileForConv(convID)
	if err != nil {
		return err
	}
	if conversation == nil {
		conversation = &ConversationResumeProfile{
			Version: RelaunchProfileVersion,
			Harness: strings.TrimSpace(harnessName),
			Cwd:     strings.TrimSpace(cwd),
		}
	}
	if conversation.FallbackRelaunch == nil {
		conversation.FallbackRelaunch = &AgentRelaunchProfile{Version: RelaunchProfileVersion}
	}
	apply(conversation.FallbackRelaunch)
	return SetConversationResumeProfile(convID, *conversation)
}

// updateSessionFallbackRelaunch loads (or seeds) the conversation resume
// profile owned by sessionID's conversation, lets apply mutate its fallback
// relaunch facts, and writes it back. A session or conversation that does not
// exist is a no-op rather than an error: these are best-effort launch-intent
// records, and failing a launch over one would be the worse trade.
func updateSessionFallbackRelaunch(sessionID string, apply func(*AgentRelaunchProfile)) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	d, err := Open()
	if err != nil {
		return err
	}
	var convID, harnessName, cwd string
	err = d.QueryRow(`SELECT conv_id, harness, cwd FROM sessions WHERE id = ?`, sessionID).
		Scan(&convID, &harnessName, &cwd)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return nil
	}
	conversation, err := ConversationResumeProfileForConv(convID)
	if err != nil {
		return err
	}
	if conversation == nil {
		conversation = &ConversationResumeProfile{
			Version: RelaunchProfileVersion, Harness: strings.TrimSpace(harnessName), Cwd: cwd,
		}
	}
	if conversation.FallbackRelaunch == nil {
		conversation.FallbackRelaunch = &AgentRelaunchProfile{Version: RelaunchProfileVersion}
	}
	apply(conversation.FallbackRelaunch)
	return SetConversationResumeProfile(convID, *conversation)
}

// BackfillDurableRelaunchProfilesFromLatestSession is the explicit legacy
// bridge for records created before v145 (and tests/older binaries that wrote a
// session without the new dual-write). It persists the newest session snapshot
// once; callers then re-read the durable owners. Normal lifecycle reads never
// consume the returned session directly.
func BackfillDurableRelaunchProfilesFromLatestSession(convID string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := projectLatestSessionRelaunchProfilesForConvTx(tx, convID); err != nil {
		return err
	}
	return tx.Commit()
}

// projectSessionRelaunchProfilesTx copies a session's current launch snapshot
// to the durable owners. This is the only session→profile bridge used after
// migration. It is called in the same transaction as launch/status/toggle
// writes, so pruning can never expose an older durable value.
type relaunchProjectionOptions struct {
	LaunchFolder      bool // only the explicit post-launch provenance write
	RemoteControl     bool
	AutoMemory        bool
	PeerMessaging     bool
	ContextFeatures   bool
	AutoCompactWindow bool
}

func projectSessionRelaunchProfilesTx(q dbExecQuerier, sessionID string, opts relaunchProjectionOptions) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	var rowID int64
	var convID, cwd, harnessName, harnessBuiltinMode, sandboxImplementation, approvalPolicy, modelID, effort, askTimeout, provenance string
	var createdAtStamp migrationBridgeTimestamp
	var approvalAutoReview, remoteControl, autoMemory, peerMessaging int
	var contextWindowSize int64
	var contextFeaturesRaw, autoCompactWindow string
	// sessions.context_features arrives in v155 and sessions.auto_compact_window
	// in v156, but this projection also runs from INSIDE the v145 migration,
	// where neither column exists yet. Selecting them unconditionally would break
	// that migration, so each column is probed and substituted with a literal ''
	// when absent — the same probe-before-read discipline the agents-spine checks
	// below use.
	haveContextFeatures, err := sessionsHaveColumn(q, "context_features")
	if err != nil {
		return err
	}
	contextFeaturesColumn := "''"
	if haveContextFeatures {
		contextFeaturesColumn = "context_features"
	}
	haveAutoCompactWindow, err := sessionsHaveColumn(q, "auto_compact_window")
	if err != nil {
		return err
	}
	autoCompactWindowColumn := "''"
	if haveAutoCompactWindow {
		autoCompactWindowColumn = "auto_compact_window"
	}
	// v158. Guarded like the columns above so a projection running against a
	// not-yet-migrated database reads "unknown" rather than failing the write.
	haveHarnessBuiltinModeSource, err := sessionsHaveColumn(q, "sandbox_mode_source")
	if err != nil {
		return err
	}
	harnessBuiltinModeSourceColumn := "''"
	if haveHarnessBuiltinModeSource {
		harnessBuiltinModeSourceColumn = "sandbox_mode_source"
	}
	haveSandboxImplementation, err := sessionsHaveColumn(q, "sandbox_implementation")
	if err != nil {
		return err
	}
	sandboxImplementationColumn := "''"
	if haveSandboxImplementation {
		sandboxImplementationColumn = "sandbox_implementation"
	}
	// v226. Guarded like the columns above so a projection running against a
	// not-yet-migrated database reads "unknown" rather than failing the write.
	havePeerMessaging, err := sessionsHaveColumn(q, "peer_messaging")
	if err != nil {
		return err
	}
	peerMessagingColumn := "0"
	if havePeerMessaging {
		peerMessagingColumn = "peer_messaging"
	}
	var harnessBuiltinModeSource string
	err = q.QueryRow(`SELECT rowid, conv_id, cwd, harness, sandbox_mode, `+sandboxImplementationColumn+`, `+harnessBuiltinModeSourceColumn+`,
		approval_policy, approval_auto_review, model_id, effort_level,
		context_window_size, ask_user_question_timeout, remote_control,
		auto_memory, `+peerMessagingColumn+`, `+contextFeaturesColumn+`, `+autoCompactWindowColumn+`, resume_provenance, created_at
		FROM sessions WHERE id = ?`, sessionID).Scan(
		&rowID, &convID, &cwd, &harnessName, &harnessBuiltinMode, &sandboxImplementation, &harnessBuiltinModeSource,
		&approvalPolicy, &approvalAutoReview, &modelID, &effort,
		&contextWindowSize, &askTimeout, &remoteControl,
		&autoMemory, &peerMessaging, &contextFeaturesRaw, &autoCompactWindow, &provenance, &createdAtStamp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	createdAt := createdAtStamp.Text()
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return nil
	}
	if strings.TrimSpace(harnessName) == "" {
		harnessName = DefaultHarness
	}
	// The durable profiles follow the conv's current launch (currentLaunchOrder:
	// live rows first, then the launch that started last). A row that is not
	// it — the stopped launch's row marked exited after its successor, or a
	// dead row of a conv a live pane has rotated onto with an in-pane /resume
	// (which keeps the pane's older launch time) — leaves them as they are.
	currentLaunch, err := currentLaunchSessionIDTx(q, convID)
	if err != nil {
		return err
	}
	if currentLaunch != "" && currentLaunch != sessionID {
		return nil
	}
	var existingConversation *ConversationResumeProfile
	var existingConversationRaw string
	err = q.QueryRow(`SELECT profile_json FROM conversation_resume_profiles WHERE conv_id = ?`, convID).
		Scan(&existingConversationRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		existingConversation, err = decodeConversationResumeProfile(existingConversationRaw)
		if err != nil {
			return err
		}
	}
	// Capability-incompatible legacy flags are process telemetry, not durable
	// intent. Normalize them while projecting so a stale/hand-edited non-Claude
	// row cannot arm Claude-only features if the stable agent later relaunches.
	if !strings.EqualFold(harnessName, DefaultHarness) {
		remoteControl = 0
		autoMemory = 0
		peerMessaging = 0
		askTimeout = ""
		contextFeaturesRaw = ""
		autoCompactWindow = ""
	}
	// Approval-policy normalization is Codex-specific. OpenCode legitimately
	// represents "no launch-time approval policy" with the empty string.
	if strings.EqualFold(harnessName, "codex") {
		if normalized, ok := conservativeCodexApprovalProjection(approvalPolicy); ok {
			approvalPolicy = normalized
		}
	}
	conversation := ConversationResumeProfile{
		Version: RelaunchProfileVersion, Harness: harnessName,
		Cwd: strings.TrimSpace(cwd), ResumeProvenance: provenance,
		SourceSessionID: sessionID, SourceSessionCreatedAt: createdAt, SourceSessionRowID: rowID,
	}
	if existingConversation != nil && existingConversation.Harness == harnessName {
		conversation.ExplicitResumeDir = existingConversation.ExplicitResumeDir
		// Resumes reuse the session ID. Even a new generation's first
		// SaveSession can still carry the previous launch's provenance
		// because UPSERT leaves it intact. Keep the operator's directory
		// and physical identity together until the pane confirms its cwd.
		if conversation.ExplicitResumeDir && !opts.LaunchFolder {
			conversation.Cwd = existingConversation.Cwd
			conversation.ResumeProvenance = existingConversation.ResumeProvenance
		}
	}
	agent := AgentRelaunchProfile{
		Version:                RelaunchProfileVersion,
		HarnessBuiltinMode:     stringPtr(harnessBuiltinMode),
		ApprovalPolicy:         stringPtr(approvalPolicy),
		ApprovalAutoReview:     boolPtr(approvalAutoReview != 0),
		AskUserQuestionTimeout: stringPtr(askTimeout),
	}
	// Projected as KNOWN whenever the column exists, including empty: a relaunch
	// that re-chose the mode with nothing to attribute must ERASE the previous
	// attribution rather than let it survive onto a mode its tier never chose.
	// Absent column = pre-v158 database = genuinely unknown, so nil.
	if haveHarnessBuiltinModeSource {
		agent.HarnessBuiltinModeSource = stringPtr(harnessBuiltinModeSource)
	}
	if haveSandboxImplementation {
		agent.SandboxImplementation = stringPtr(sandboxImplementation)
	}
	if modelID != "" {
		agent.ModelID = stringPtr(modelID)
	}
	if effort != "" {
		agent.Effort = stringPtr(effort)
	}
	if contextWindowSize > 0 {
		agent.ContextWindowSize = int64Ptr(contextWindowSize)
	}
	if opts.RemoteControl {
		agent.RemoteControl = boolPtr(remoteControl != 0)
	}
	if opts.AutoMemory {
		agent.AutoMemory = boolPtr(autoMemory != 0)
	}
	// Only claim to KNOW the posture when the column was actually there to read,
	// for the same reason ContextFeatures below is guarded: a pre-v226 absent
	// column would otherwise project as "known: messaging off", which is
	// authority this projection never observed.
	if opts.PeerMessaging && havePeerMessaging {
		agent.PeerMessaging = boolPtr(peerMessaging != 0)
	}
	// Only claim to KNOW the trim intent when the column was actually there to
	// read. Pre-v155 the absent column would otherwise project as "known: trims
	// nothing", which is authority this projection never observed.
	if opts.ContextFeatures && haveContextFeatures {
		features := unmarshalStringMapColumn(contextFeaturesRaw, "sessions.context_features")
		if features == nil {
			features = map[string]string{}
		}
		agent.ContextFeatures = &features
	}
	// A pinned window projects unconditionally, like model_id and effort_level:
	// it is observable launch state, and the status line records it on every
	// render (see UpdateSessionAutoCompactWindow), so the freshest non-empty
	// value is always the right one. The EMPTY string is different — it is only
	// authority when the launch path asserted "nothing pinned", which is what the
	// opts flag carries. Pre-v156 the absent column would otherwise project as
	// "known: no window pinned", which this projection never observed.
	switch {
	case strings.TrimSpace(autoCompactWindow) != "":
		agent.AutoCompactWindow = stringPtr(strings.TrimSpace(autoCompactWindow))
	case opts.AutoCompactWindow && haveAutoCompactWindow:
		agent.AutoCompactWindow = stringPtr("")
	}
	if existingConversation != nil && existingConversation.FallbackRelaunch != nil {
		previous := existingConversation.FallbackRelaunch
		sameSourceGeneration := existingConversation.SourceSessionCreatedAt == createdAt &&
			existingConversation.SourceSessionRowID == rowID
		if agent.ModelProxy == nil {
			agent.ModelProxy = previous.ModelProxy
		}
		if agent.ModelID == nil {
			agent.ModelID = previous.ModelID
		}
		if agent.Effort == nil {
			agent.Effort = previous.Effort
		}
		if agent.ContextWindowSize == nil {
			agent.ContextWindowSize = previous.ContextWindowSize
		}
		if agent.ToolGovernance == nil {
			agent.ToolGovernance = previous.ToolGovernance
		}
		if sameSourceGeneration && agent.RemoteControl == nil {
			agent.RemoteControl = previous.RemoteControl
		}
		if sameSourceGeneration && agent.PeerMessaging == nil {
			agent.PeerMessaging = previous.PeerMessaging
		}
		if sameSourceGeneration && agent.AutoMemory == nil {
			agent.AutoMemory = previous.AutoMemory
		}
		if agent.SSHWorkaround == nil {
			agent.SSHWorkaround = previous.SSHWorkaround
		}
		// Carried with the value it explains, never independently: an attribution
		// that outlived its value would name a tier for a posture this record no
		// longer holds.
		if agent.SSHWorkaroundSource == nil {
			agent.SSHWorkaroundSource = previous.SSHWorkaroundSource
		}
		if sameSourceGeneration && agent.ContextFeatures == nil {
			agent.ContextFeatures = previous.ContextFeatures
		}
		if sameSourceGeneration && agent.AutoCompactWindow == nil {
			agent.AutoCompactWindow = previous.AutoCompactWindow
		}
		if sameSourceGeneration && agent.FastMode == nil {
			agent.FastMode = previous.FastMode
		}
	}
	// The two Copilot launch facts carry into the CONVERSATION fallback only,
	// which is why they are applied to a copy here rather than to `agent` in the
	// block above. Both records are written from that one struct, and the
	// direction matters in a way none of the other carries have to think about.
	//
	// Why they must carry at all: neither has a session column, so this
	// projection has nothing to say about them and must not be able to erase
	// them. It did — deterministically, on the first status tick after a launch
	// recorded them — and since TCL-1058 an erased drive is not a lost badge:
	// copilotAPIDriven reads this record to decide whether a message goes over
	// RPC or gets TYPED into the pane, and a missing record is
	// indistinguishable from "this agent chose keystrokes". For a conversation
	// with no stable agent posture of its own — every clone — this fallback is
	// the only holder, so the erasure was permanent.
	//
	// Why they must NOT reach `agent`: that struct is also merged into the
	// STABLE AGENT's relaunch_profile below, where these two fields are frozen
	// at birth by relaunchProfileForSpawn and nothing else may write them. The
	// conversation fallback, by contrast, is written by any launch on the
	// conversation — including the plain-CLI resumes in `pkg/claude/conv`, which
	// cannot produce the API channel at all. Letting that flow upward would let
	// one such resume permanently un-choose a managed agent's drive, inverting
	// the precedence composeAgentRelaunchProfile is built on.
	//
	// Carried unconditionally rather than gated on sameSourceGeneration,
	// because a resume mints a new session row whose FIRST SaveSession projects
	// before session.RecordLaunchPosture re-asserts the posture — a generation
	// gate would leave the record missing across exactly that window, and that
	// window is now a routing decision. It cannot pin a stale value either: a
	// launch that RESOLVED these fields re-asserts them immediately afterwards
	// including their zeros, so a relaunch that genuinely turned the drive off
	// writes false over this a moment later. Since TCL-1076 a launch that could
	// NOT resolve them passes nil to RecordLaunchPosture instead of a zero, and
	// this carry-forward is precisely what preserves the record for it.
	conversationFallback := agent
	if existingConversation != nil && existingConversation.FallbackRelaunch != nil {
		if conversationFallback.CopilotAPI == nil {
			conversationFallback.CopilotAPI = existingConversation.FallbackRelaunch.CopilotAPI
		}
		// CopilotAPI's attribution rides with CopilotAPI, into the same record and
		// no other. Putting it on `agent` instead would flow a conversation-lifetime
		// fact upward into the stable agent's birth-frozen posture — the exact
		// inversion the block comment above exists to prevent (TCL-1059).
		if conversationFallback.CopilotAPISource == nil {
			conversationFallback.CopilotAPISource =
				existingConversation.FallbackRelaunch.CopilotAPISource
		}
		if conversationFallback.CodexAppServer == nil {
			conversationFallback.CodexAppServer = existingConversation.FallbackRelaunch.CodexAppServer
		}
		if conversationFallback.CodexAppServerSource == nil {
			conversationFallback.CodexAppServerSource = existingConversation.FallbackRelaunch.CodexAppServerSource
		}
		if conversationFallback.CodexStateRoot == nil {
			conversationFallback.CodexStateRoot = existingConversation.FallbackRelaunch.CodexStateRoot
		}
		if conversationFallback.CodexStateRootSource == nil {
			conversationFallback.CodexStateRootSource = existingConversation.FallbackRelaunch.CodexStateRootSource
		}
		if conversationFallback.ConfiguredContextWindowMax == nil {
			conversationFallback.ConfiguredContextWindowMax =
				existingConversation.FallbackRelaunch.ConfiguredContextWindowMax
		}
	}
	conversation.FallbackRelaunch = &conversationFallback
	conversationRaw, err := encodeRelaunchProfile(conversation)
	if err != nil {
		return err
	}
	if _, err := q.Exec(`INSERT INTO conversation_resume_profiles (conv_id, profile_json, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(conv_id) DO UPDATE SET profile_json = excluded.profile_json, updated_at = excluded.updated_at`,
		convID, conversationRaw, dbTime(time.Now().UTC())); err != nil {
		return err
	}
	var haveAgentSpine int
	if err := q.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'table' AND name IN ('agents', 'agent_conversations')`).Scan(&haveAgentSpine); err != nil {
		return err
	}
	if haveAgentSpine != 2 {
		return nil
	}
	var haveAgentHeadColumn int
	if err := q.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('agents')
		WHERE name = 'current_conv_id'`).Scan(&haveAgentHeadColumn); err != nil {
		return err
	}
	if haveAgentHeadColumn == 0 {
		return nil
	}

	var agentID, existingAgentRaw string
	err = q.QueryRow(`SELECT ac.agent_id, a.relaunch_profile
		FROM agent_conversations ac
		JOIN agents a ON a.agent_id = ac.agent_id AND a.current_conv_id = ac.conv_id
		WHERE ac.conv_id = ?`, convID).Scan(&agentID, &existingAgentRaw)
	if errors.Is(err, sql.ErrNoRows) {
		// Plain conversations and superseded generations keep their own
		// conversation profile but cannot overwrite current agent intent.
		return nil
	}
	if err != nil {
		return err
	}
	existingAgent, err := decodeAgentRelaunchProfile(existingAgentRaw)
	if err != nil {
		return err
	}
	if existingAgent != nil {
		merged := *existingAgent
		merged.Version = RelaunchProfileVersion
		// A temporary operator override is process posture, not the agent's new
		// normal intent. Keep the normal mode/source frozen while it is active;
		// clearing the override then restores those exact fields. Every other
		// projection remains unchanged.
		if existingAgent.TemporaryHarnessBuiltinMode == nil {
			merged.HarnessBuiltinMode = agent.HarnessBuiltinMode
			// The attribution travels with the mode it explains. Letting it
			// survive a projection that replaced the mode would credit the new
			// mode to whatever chose the old one.
			merged.HarnessBuiltinModeSource = agent.HarnessBuiltinModeSource
			merged.SandboxImplementation = agent.SandboxImplementation
		}
		merged.ApprovalPolicy = agent.ApprovalPolicy
		merged.ApprovalAutoReview = agent.ApprovalAutoReview
		merged.AskUserQuestionTimeout = agent.AskUserQuestionTimeout
		if agent.ToolGovernance != nil {
			merged.ToolGovernance = agent.ToolGovernance
		}
		if agent.ModelProxy != nil {
			merged.ModelProxy = agent.ModelProxy
		}
		if agent.ModelID != nil {
			merged.ModelID = agent.ModelID
		}
		if agent.Effort != nil {
			merged.Effort = agent.Effort
		}
		if agent.ContextWindowSize != nil {
			merged.ContextWindowSize = agent.ContextWindowSize
		}
		if agent.ConfiguredContextWindowMax != nil {
			merged.ConfiguredContextWindowMax = agent.ConfiguredContextWindowMax
		}
		if agent.CopilotAPI != nil {
			merged.CopilotAPI = agent.CopilotAPI
		}
		if agent.PiDrive != nil {
			merged.PiDrive = agent.PiDrive
		}
		if agent.CodexAppServer != nil {
			merged.CodexAppServer = agent.CodexAppServer
		}
		if agent.FastMode != nil {
			merged.FastMode = agent.FastMode
		}
		if agent.RemoteControl != nil {
			merged.RemoteControl = agent.RemoteControl
		}
		if agent.AutoMemory != nil {
			merged.AutoMemory = agent.AutoMemory
		}
		if agent.PeerMessaging != nil {
			merged.PeerMessaging = agent.PeerMessaging
		}
		if agent.SSHWorkaround != nil {
			merged.SSHWorkaround = agent.SSHWorkaround
		}
		if agent.ContextFeatures != nil {
			merged.ContextFeatures = agent.ContextFeatures
		}
		if agent.AutoCompactWindow != nil {
			merged.AutoCompactWindow = agent.AutoCompactWindow
		}
		agent = merged
	}
	agentRaw, err := encodeRelaunchProfile(agent)
	if err != nil {
		return err
	}
	_, err = q.Exec(`UPDATE agents SET relaunch_profile = ? WHERE agent_id = ?`, agentRaw, agentID)
	return err
}

// sessionsHaveColumn probes for a sessions column added AFTER v145 —
// context_features (v155) and auto_compact_window (v156). This projection runs
// inside EVERY SaveSession — i.e. on every hook tick — and ALSO inside the v145
// migration, where neither column exists yet, so the probe cannot simply be
// deleted.
//
// It is deliberately NOT memoized in a package-level latch. Column existence is
// monotonic within one DATABASE, but not within a process: a single process
// legitimately opens several (legacy-import fixtures, old-schema migration
// fixtures, and every test DB), so a process-global "the column exists" latch set
// by one database makes the projection emit `SELECT context_features` against
// another that predates v155 — turning every write into an error. The pragma is
// answered from SQLite's already-loaded schema, so the per-call cost is small;
// any future caching must be keyed by database identity, not by process.
func sessionsHaveColumn(q dbExecQuerier, column string) (bool, error) {
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('sessions')
		WHERE name = ?`, column).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// conservativeCodexApprovalProjection repairs legacy rows whose harness tag
// changed to Codex while retaining a Claude permission-mode token. The mapping
// is deliberately narrow: a known FOREIGN value — an input that was recorded
// but cannot be interpreted under this harness — becomes Codex's least
// automatic posture; arbitrary corrupt values remain untouched so lifecycle
// validation rejects them instead of inventing authority.
//
// A BLANK policy is left blank. Blank is not a foreign input, it is the ABSENCE
// of one, and projecting it to `untrusted` turned "nothing was recorded" into a
// durably recorded posture strictly less capable than what current config
// resolves an unrecorded input to (`never`) — which then prompts on a detached
// pane and is denied the in-sandbox lineage bit the agent needs to delegate.
// Reconstruction re-resolves it instead; see harness.ReconstructApprovalPolicy
// and TCL-990.
func conservativeCodexApprovalProjection(policy string) (string, bool) {
	switch strings.TrimSpace(policy) {
	case "", "never", "untrusted", "on-failure", "on-request":
		return policy, true
	case "inherit", "auto", "default", "acceptEdits", "bypassPermissions", "plan", "delegate", "dontAsk":
		return "untrusted", true
	default:
		return policy, false
	}
}

func projectLatestSessionRelaunchProfilesForConvTx(q dbExecQuerier, convID string) error {
	var haveProfiles int
	if err := q.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'table' AND name = 'conversation_resume_profiles'`).Scan(&haveProfiles); err != nil {
		return err
	}
	if haveProfiles == 0 {
		return nil // enrollment during the pre-v145 migration chain
	}
	// The conv's current launch: the one row the projection accepts.
	sessionID, err := currentLaunchSessionIDTx(q, strings.TrimSpace(convID))
	if err != nil || sessionID == "" {
		return err
	}
	return projectSessionRelaunchProfilesTx(q, sessionID, fullRelaunchProjection)
}

// fullRelaunchProjection projects every opt-gated field too: for a row whose
// launch becomes the conv's as a whole (its head advance, enrollment, an
// in-pane rotation onto it), not a status tick that only knows its own field.
var fullRelaunchProjection = relaunchProjectionOptions{
	RemoteControl: true, AutoMemory: true, PeerMessaging: true, ContextFeatures: true, AutoCompactWindow: true,
}

// currentLaunchSessionIDTx is the conv's current launch, by the order
// currentLaunchOrder states (rows not exited first, then the launch that
// started last, then rowid), computed here with sessionIDsByCreatedAt's exact
// timestamps so it holds on both sides of v181 (the v145 migration projects
// over text timestamps). "" when the conv has no row.
func currentLaunchSessionIDTx(q dbExecQuerier, convID string) (string, error) {
	rows, err := q.Query(`SELECT id, rowid, created_at, status FROM sessions WHERE conv_id = ?`, convID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	best, bestRowID, bestLive := "", int64(0), false
	var bestAt time.Time
	for rows.Next() {
		var id, status string
		var rowID int64
		var at migrationBridgeTimestamp
		if err := rows.Scan(&id, &rowID, &at, &status); err != nil {
			return "", fmt.Errorf("session created_at: %w", err)
		}
		live := status != "exited"
		stamp := at.Time()
		newer := best == "" || (live && !bestLive) ||
			(live == bestLive && (stamp.After(bestAt) || (stamp.Equal(bestAt) && rowID > bestRowID)))
		if newer {
			best, bestRowID, bestLive, bestAt = id, rowID, live, stamp
		}
	}
	return best, rows.Err()
}

// sessionIDsByCreatedAt provides exact chronological ordering on both sides of
// v181: historical callers expose RFC3339Nano text, current callers expose
// Unix-nanosecond INTEGERs. Parsing in Go avoids SQLite's inexact
// floating-point date conversion and uses rowid as the deterministic
// equal-instant tiebreaker.
func sessionIDsByCreatedAt(q dbExecQuerier, convID string) ([]string, error) {
	query := `SELECT id, rowid, created_at FROM sessions`
	var args []any
	if convID != "" {
		query += ` WHERE conv_id = ?`
		args = append(args, convID)
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type sessionStamp struct {
		id    string
		rowID int64
		at    time.Time
	}
	var stamps []sessionStamp
	for rows.Next() {
		var stamp sessionStamp
		var at migrationBridgeTimestamp
		if err := rows.Scan(&stamp.id, &stamp.rowID, &at); err != nil {
			return nil, fmt.Errorf("session created_at: %w", err)
		}
		stamp.at = at.Time()
		stamps = append(stamps, stamp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(stamps, func(i, j int) bool {
		if !stamps[i].at.Equal(stamps[j].at) {
			return stamps[i].at.Before(stamps[j].at)
		}
		return stamps[i].rowID < stamps[j].rowID
	})
	ids := make([]string, len(stamps))
	for i := range stamps {
		ids[i] = stamps[i].id
	}
	return ids, nil
}

// execSessionUpdateAndProject applies an out-of-band session update and its
// durable projection atomically. The SQL text is compile-time caller-owned;
// values remain bound parameters.
func execSessionUpdateAndProject(sessionID string, opts relaunchProjectionOptions, stmt string, args ...any) error {
	return execSessionUpdateAndProjectTimed(sessionID, opts, nil, stmt, args...)
}

func execSessionUpdateAndProjectTimed(
	sessionID string,
	opts relaunchProjectionOptions,
	record func(ContextSnapshotWriteTiming),
	stmt string,
	args ...any,
) (err error) {
	started := time.Now()
	timing := ContextSnapshotWriteTiming{}
	defer func() {
		timing.Total = time.Since(started)
		if record != nil {
			record(timing)
		}
	}()
	stageStarted := time.Now()
	d, err := Open()
	timing.Open = time.Since(stageStarted)
	if err != nil {
		return err
	}
	stageStarted = time.Now()
	tx, err := d.Begin()
	timing.Begin = time.Since(stageStarted)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stageStarted = time.Now()
	if _, err := tx.Exec(stmt, args...); err != nil {
		timing.Update = time.Since(stageStarted)
		return err
	}
	timing.Update = time.Since(stageStarted)
	stageStarted = time.Now()
	if err := projectSessionRelaunchProfilesTx(tx, sessionID, opts); err != nil {
		timing.Projection = time.Since(stageStarted)
		return err
	}
	timing.Projection = time.Since(stageStarted)
	stageStarted = time.Now()
	err = tx.Commit()
	timing.Commit = time.Since(stageStarted)
	return err
}

// seedAgentRelaunchProfileFromSpawnConfigTx records only fields explicitly
// present in the historical request. Profile/group-resolved omissions remain
// nil (unknown) rather than being upgraded into authority by today's defaults.
func seedAgentRelaunchProfileFromSpawnConfigTx(q dbExecQuerier, agentID, raw string) error {
	var spawn struct {
		HarnessBuiltinMode     *string            `json:"sandbox"`
		SandboxImplementation  *string            `json:"sandbox_implementation"`
		ApprovalPolicy         *string            `json:"approval"`
		ToolGovernance         *string            `json:"tools"`
		ApprovalAutoReview     *bool              `json:"auto_review"`
		ModelID                *string            `json:"model"`
		Effort                 *string            `json:"effort"`
		AskUserQuestionTimeout *string            `json:"ask_user_question_timeout"`
		RemoteControl          *bool              `json:"remote_control"`
		AutoMemory             *bool              `json:"auto_memory"`
		PeerMessaging          *bool              `json:"peer_messaging"`
		SSHWorkaround          *bool              `json:"ssh_workaround"`
		ContextFeatures        *map[string]string `json:"context_features"`
	}
	if err := json.Unmarshal([]byte(raw), &spawn); err != nil {
		return nil // audit JSON was historically best-effort; leave it unknown
	}
	p := AgentRelaunchProfile{
		Version:                RelaunchProfileVersion,
		HarnessBuiltinMode:     spawn.HarnessBuiltinMode,
		SandboxImplementation:  spawn.SandboxImplementation,
		ApprovalPolicy:         spawn.ApprovalPolicy,
		ToolGovernance:         spawn.ToolGovernance,
		ApprovalAutoReview:     spawn.ApprovalAutoReview,
		ModelID:                spawn.ModelID,
		Effort:                 spawn.Effort,
		AskUserQuestionTimeout: spawn.AskUserQuestionTimeout,
		RemoteControl:          spawn.RemoteControl,
		AutoMemory:             spawn.AutoMemory,
		PeerMessaging:          spawn.PeerMessaging,
		SSHWorkaround:          spawn.SSHWorkaround,
		ContextFeatures:        spawn.ContextFeatures,
	}
	encoded, err := encodeRelaunchProfile(p)
	if err != nil {
		return err
	}
	_, err = q.Exec(`UPDATE agents SET relaunch_profile = ?
		WHERE agent_id = ? AND relaunch_profile = ''`, encoded, agentID)
	return err
}

// RecordSessionModelProxy freezes the non-secret gateway choice, including an
// explicit empty choice, for both managed and ordinary conversation resumes.
func RecordSessionModelProxy(sessionID, reference string) error {
	if err := updateSessionFallbackRelaunch(sessionID, func(p *AgentRelaunchProfile) { p.ModelProxy = &reference }); err != nil {
		return err
	}
	row, err := LoadSession(sessionID)
	if err != nil {
		return err
	}
	if row == nil || row.ConvID == "" {
		return nil
	}
	actor, err := GetAgentByConv(row.ConvID)
	if err != nil || actor == nil {
		return err
	}
	p, err := AgentRelaunchProfileForConv(row.ConvID)
	if err != nil {
		return err
	}
	if p == nil {
		p = &AgentRelaunchProfile{Version: RelaunchProfileVersion}
	}
	p.ModelProxy = &reference
	return SetAgentRelaunchProfile(actor.AgentID, *p)
}
