package db

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/strictjson"
)

const (
	InitialProcessRunStateVersion = int64(1)

	// Runtime JSON uses the same 4 MiB scale as template authoring. Params and
	// one evidence payload use the existing 256 KiB process-snippet envelope
	// scale. Per-call/page caps keep one daemon request bounded while cursors
	// still allow arbitrarily long-lived runs and any number of active runs.
	MaxProcessRunTemplateSnapshotBytes = 4 << 20
	MaxProcessRunCheckpointBytes       = 4 << 20
	MaxProcessRunParamsBytes           = 256 << 10
	MaxProcessRunAuthorizationsBytes   = 256 << 10
	MaxProcessRunEventPayloadBytes     = 256 << 10
	MaxProcessRunEventsPerTransition   = 256
	MaxProcessRunReadPage              = 32
	MaxProcessRunEventReadPage         = 256

	MaxProcessRunIDBytes               = 128
	MaxProcessRunTemplateRef           = 512
	MaxProcessRunStatusBytes           = 64
	MaxProcessRunNodeIDBytes           = model.MaxExecutableNodeIDBytes
	MaxProcessRunEventKind             = 128
	MaxProcessRunEventActor            = 256
	MaxProcessRunAuthorizationProfiles = model.MaxNormalizedNodes
	MaxProcessRunAuthorizationProfile  = MaxProcessRunAuthorizationsBytes - 4
)

const (
	ProcessRunStatusCompleted = "completed"
	ProcessRunStatusFailed    = "failed"
	ProcessRunStatusCanceled  = "canceled"
)

// Run scope kinds and binding states. A scope is fixed when the run starts;
// the only state change the runtime makes on its own is bound → orphaned when
// the bound group or agent goes away, which parks the run for a human.
const (
	ProcessRunScopeNone  = "none"
	ProcessRunScopeGroup = "group"
	ProcessRunScopeAgent = "agent"

	ProcessRunScopeBound    = "bound"
	ProcessRunScopeOrphaned = "orphaned"

	MaxProcessRunScopeAgentID = 128
	MaxProcessRunOwner        = 256
)

var (
	ErrProcessRunNotFound           = errors.New("process run not found")
	ErrProcessRunExists             = errors.New("process run already exists")
	ErrProcessRunVersionConflict    = errors.New("process run state version conflict")
	ErrProcessRunEventSequence      = errors.New("process run evidence sequence conflict")
	ErrProcessRunInvalid            = errors.New("invalid process run data")
	ErrProcessRunCorrupt            = errors.New("process run store is inconsistent")
	ErrProcessRunRescope            = errors.New("process run cannot be re-scoped")
	ErrProcessRunPause              = errors.New("process run cannot be paused or resumed")
	processRuntimeIdentifierPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	// processRuntimeNodeIDPattern also admits subprocess-namespaced node ids:
	// identifier segments joined by "/" ("review/lint").
	processRuntimeNodeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(/[a-z0-9][a-z0-9._-]*)*$`)
)

// ProcessRunVersionConflictError reports both sides of a failed checkpoint
// compare-and-swap. Callers may use errors.Is with ErrProcessRunVersionConflict.
type ProcessRunVersionConflictError struct {
	Expected int64
	Actual   int64
}

func (e *ProcessRunVersionConflictError) Error() string {
	return fmt.Sprintf("%v: expected %d, found %d", ErrProcessRunVersionConflict, e.Expected, e.Actual)
}

func (e *ProcessRunVersionConflictError) Unwrap() error { return ErrProcessRunVersionConflict }

// ProcessRunScope is a run's context binding. GroupID names an agent_groups
// row (names are renameable), AgentID a stable agent identity (it survives
// reincarnate and compact). GroupName is resolved at read time and is "" for
// a group that no longer exists. Owner is the actor ref that started the run
// ("human:operator" or "agent:<agent_id>"); "" for a pre-scope run whose
// creator was never recorded.
type ProcessRunScope struct {
	Kind      string
	GroupID   int64
	GroupName string
	AgentID   string
	Owner     string
	State     string
	// PausedAt is when an operator paused the run (zero while it is free to
	// plan) and PausedBy the actor ref that did. The pause rides the scope
	// read because every gate that consults the binding must also honour it.
	PausedAt time.Time
	PausedBy string
	// MadeBy names the linked machine that set the run up here (schema v391).
	MadeBy PeerMark
	// TaskID is the board task the run is for (group_tasks.id), "" for none.
	// It rides the scope because every run read projects the scope, and it is
	// fixed at creation like the rest of the binding.
	TaskID string
}

// Orphaned reports whether the run's scope target is gone.
func (s ProcessRunScope) Orphaned() bool { return s.State == ProcessRunScopeOrphaned }

// Paused reports whether an operator has paused the run.
func (s ProcessRunScope) Paused() bool { return !s.PausedAt.IsZero() }

// ProcessRunFilter narrows a summary listing. Zero values match everything;
// set fields combine with AND. Performer matches runs bound to that agent and
// runs with a node attempt dispatched to it.
type ProcessRunFilter struct {
	GroupID   int64
	AgentID   string
	Performer string
	TaskID    string
}

// ProcessRun is the canonical cold-load record. CheckpointJSON is returned
// exactly as stored; evidence is intentionally absent and has a separate,
// paginated reader because it is not a state reconstruction source.
type ProcessRun struct {
	ID                        string
	TemplateRef               string
	TemplateSnapshotJSON      json.RawMessage
	ParamsJSON                json.RawMessage
	ProgramAuthorizationsJSON json.RawMessage
	Status                    string
	StateVersion              int64
	CheckpointJSON            json.RawMessage
	Scope                     ProcessRunScope
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
}

// ProcessRunSummary is the bounded metadata projection used by aggregate
// reads. It deliberately excludes every potentially multi-megabyte JSON
// column; callers that need run state must use GetProcessRun for one ID.
type ProcessRunSummary struct {
	ID           string
	TemplateRef  string
	Status       string
	StateVersion int64
	// FailedNode and FailureReason are, for a failed run, the step whose
	// unhandled failure ended it and why (the checkpoint's failure).
	FailedNode    string
	FailureReason string
	Scope         ProcessRunScope
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ProcessRunCreate is the immutable and initial mutable state committed when a
// run is created. InitialEvents, when present, commit with the checkpoint.
type ProcessRunCreate struct {
	ID                        string
	TemplateRef               string
	TemplateSnapshotJSON      json.RawMessage
	ParamsJSON                json.RawMessage
	ProgramAuthorizationsJSON json.RawMessage
	Status                    string
	CheckpointJSON            json.RawMessage
	// Scope binds the run; a zero value is the unscoped ("none") binding.
	// State and GroupName are store-owned and ignored here.
	Scope         ProcessRunScope
	InitialEvents []ProcessRunEvent
	// By is who asks for the run.
	By ChangeBy
}

// ProcessRunEvent is one append-only human-facing evidence row. Sequence is
// positive and monotonically increasing within the run. A transition may leave
// every event sequence zero to assign the next sequence(s) transactionally.
type ProcessRunEvent struct {
	RunID       string
	Sequence    int64
	OccurredAt  time.Time
	NodeID      string
	Kind        string
	PayloadJSON json.RawMessage
	Actor       string
}

// ProcessRunTransition is the only checkpoint mutation shape. The store
// increments ExpectedStateVersion by one and commits every evidence row in the
// same SQLite transaction.
type ProcessRunTransition struct {
	ExpectedStateVersion int64
	Status               string
	CheckpointJSON       json.RawMessage
	Events               []ProcessRunEvent
	// Amendment, when set, applies that proposed amendment in the same
	// transaction: the run's template snapshot becomes its copy.
	Amendment *ProcessRunAmendmentApply
}

// ProcessRunAmendmentApply is the amendment a transition applies.
type ProcessRunAmendmentApply struct {
	ID           int64
	By           string
	TemplateJSON json.RawMessage
}

// NewProcessRunID returns a locally unique, filesystem-safe run identifier.
func NewProcessRunID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic("db: crypto/rand failed generating process run id: " + err.Error())
	}
	return "run_" + hex.EncodeToString(value[:])
}

// DecodeCheckpoint strictly decodes the stored checkpoint into dst. Unknown
// fields are rejected for typed destinations, as are malformed or trailing
// JSON values.
func (r *ProcessRun) DecodeCheckpoint(dst any) error {
	if r == nil {
		return fmt.Errorf("%w: nil process run", ErrProcessRunInvalid)
	}
	return decodeBoundedProcessJSON("checkpoint", r.CheckpointJSON, MaxProcessRunCheckpointBytes, dst)
}

// DecodeParams strictly decodes the run's creation-time parameters into dst.
func (r *ProcessRun) DecodeParams(dst any) error {
	if r == nil {
		return fmt.Errorf("%w: nil process run", ErrProcessRunInvalid)
	}
	return decodeBoundedProcessJSON("params", r.ParamsJSON, MaxProcessRunParamsBytes, dst)
}

// DecodeProgramAuthorizations decodes the immutable, explicit program
// profiles authorized when the run was created. An empty list authorizes no
// program, including a command whose profile is empty.
func (r *ProcessRun) DecodeProgramAuthorizations(dst *[]string) error {
	if r == nil {
		return fmt.Errorf("%w: nil process run", ErrProcessRunInvalid)
	}
	return decodeProcessRunAuthorizations(r.ProgramAuthorizationsJSON, dst)
}

// DecodePayload strictly decodes an evidence payload into dst.
func (e *ProcessRunEvent) DecodePayload(dst any) error {
	if e == nil {
		return fmt.Errorf("%w: nil process run event", ErrProcessRunInvalid)
	}
	return decodeBoundedProcessJSON("event payload", e.PayloadJSON, MaxProcessRunEventPayloadBytes, dst)
}

func decodeBoundedProcessJSON(name string, data []byte, maximum int, dst any) error {
	if dst == nil {
		return fmt.Errorf("%w: %s decode destination is nil", ErrProcessRunInvalid, name)
	}
	if len(data) == 0 || len(data) > maximum {
		return fmt.Errorf("%w: %s must contain 1..%d bytes", ErrProcessRunInvalid, name, maximum)
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("%w: %s contains invalid UTF-8", ErrProcessRunInvalid, name)
	}
	if err := strictjson.Decode(data, dst); err != nil {
		return fmt.Errorf("%w: decode %s: %v", ErrProcessRunInvalid, name, err)
	}
	return nil
}

func validateProcessJSONObject(name string, data []byte, maximum int) error {
	var object map[string]json.RawMessage
	if err := decodeBoundedProcessJSON(name, data, maximum, &object); err != nil {
		return err
	}
	if object == nil {
		return fmt.Errorf("%w: %s must be a JSON object", ErrProcessRunInvalid, name)
	}
	return nil
}

func decodeProcessRunAuthorizations(data []byte, dst *[]string) error {
	if dst == nil {
		return fmt.Errorf("%w: program authorizations decode destination is nil", ErrProcessRunInvalid)
	}
	if len(data) < 2 || len(data) > MaxProcessRunAuthorizationsBytes || !utf8.Valid(data) {
		return fmt.Errorf("%w: program authorizations must contain 2..%d bytes of UTF-8", ErrProcessRunInvalid, MaxProcessRunAuthorizationsBytes)
	}
	var profiles []string
	if err := strictjson.Decode(data, &profiles); err != nil || profiles == nil {
		return fmt.Errorf("%w: decode program authorizations", ErrProcessRunInvalid)
	}
	if len(profiles) > MaxProcessRunAuthorizationProfiles {
		return fmt.Errorf("%w: at most %d program authorization profiles are allowed", ErrProcessRunInvalid, MaxProcessRunAuthorizationProfiles)
	}
	seen := make(map[string]struct{}, len(profiles))
	for _, profile := range profiles {
		if !validProcessRuntimeText(profile, MaxProcessRunAuthorizationProfile, true) {
			return fmt.Errorf("%w: invalid program authorization profile", ErrProcessRunInvalid)
		}
		if _, exists := seen[profile]; exists {
			return fmt.Errorf("%w: duplicate program authorization profile %q", ErrProcessRunInvalid, profile)
		}
		seen[profile] = struct{}{}
	}
	*dst = profiles
	return nil
}

func validateProcessTemplateSnapshotCreate(ref string, snapshot []byte) error {
	if len(ref) == 0 || len(ref) > MaxProcessRunTemplateRef {
		return fmt.Errorf("%w: template ref must contain 1..%d bytes", ErrProcessRunInvalid, MaxProcessRunTemplateRef)
	}
	var tmpl model.Template
	if err := decodeBoundedProcessJSON("template snapshot", snapshot, MaxProcessRunTemplateSnapshotBytes, &tmpl); err != nil {
		return err
	}
	canonical, err := model.CanonicalSemanticJSON(&tmpl)
	if err != nil {
		return fmt.Errorf("%w: canonicalize template snapshot: %v", ErrProcessRunInvalid, err)
	}
	if !bytes.Equal(snapshot, canonical) {
		return fmt.Errorf("%w: template snapshot must be canonical semantic JSON", ErrProcessRunInvalid)
	}
	hash, err := model.SemanticHash(&tmpl)
	if err != nil {
		return fmt.Errorf("%w: hash template snapshot: %v", ErrProcessRunInvalid, err)
	}
	if expected := model.TemplateRef(tmpl.ID, hash); ref != expected {
		return fmt.Errorf("%w: template ref %q does not match snapshot %q", ErrProcessRunInvalid, ref, expected)
	}
	return nil
}

func validProcessRuntimeIdentifier(value string, maximum int, allowEmpty bool) bool {
	if value == "" {
		return allowEmpty
	}
	return len(value) <= maximum && processRuntimeIdentifierPattern.MatchString(value)
}

// validProcessRuntimeNodeID admits an empty id (run-level evidence) or an
// authored, derived, or subprocess-namespaced node id.
func validProcessRuntimeNodeID(value string) bool {
	return value == "" || len(value) <= MaxProcessRunNodeIDBytes && processRuntimeNodeIDPattern.MatchString(value)
}

func validProcessRuntimeText(value string, maximum int, allowEmpty bool) bool {
	if value == "" {
		return allowEmpty
	}
	if len(value) > maximum || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validProcessRunEventTime(value time.Time) bool {
	if value.IsZero() {
		return false
	}
	_, err := timeToUnixNano(value.UTC())
	return err == nil
}

func validateProcessRunCreate(input ProcessRunCreate) error {
	if !validProcessRuntimeIdentifier(input.ID, MaxProcessRunIDBytes, false) {
		return fmt.Errorf("%w: invalid run id", ErrProcessRunInvalid)
	}
	if !validProcessRuntimeIdentifier(input.Status, MaxProcessRunStatusBytes, false) {
		return fmt.Errorf("%w: invalid run status", ErrProcessRunInvalid)
	}
	if err := validateProcessTemplateSnapshotCreate(input.TemplateRef, input.TemplateSnapshotJSON); err != nil {
		return err
	}
	if err := validateProcessJSONObject("params", input.ParamsJSON, MaxProcessRunParamsBytes); err != nil {
		return err
	}
	var authorizations []string
	if err := decodeProcessRunAuthorizations(input.ProgramAuthorizationsJSON, &authorizations); err != nil {
		return err
	}
	if err := validateProcessJSONObject("checkpoint", input.CheckpointJSON, MaxProcessRunCheckpointBytes); err != nil {
		return err
	}
	if err := validateProcessRunScope(input.Scope); err != nil {
		return err
	}
	return validateProcessRunEvents(input.InitialEvents, false)
}

// normalizeProcessRunScope defaults an empty kind to none.
func normalizeProcessRunScope(scope ProcessRunScope) ProcessRunScope {
	if scope.Kind == "" {
		scope.Kind = ProcessRunScopeNone
	}
	return scope
}

func validateProcessRunScope(scope ProcessRunScope) error {
	scope = normalizeProcessRunScope(scope)
	if !validProcessRuntimeText(scope.Owner, MaxProcessRunOwner, true) {
		return fmt.Errorf("%w: invalid run owner", ErrProcessRunInvalid)
	}
	if !validProcessRunScopeBinding(scope.Kind, scope.GroupID, scope.AgentID) {
		return fmt.Errorf("%w: invalid %s scope binding", ErrProcessRunInvalid, scope.Kind)
	}
	if !validProcessRunTaskID(scope.TaskID) {
		return fmt.Errorf("%w: invalid task id", ErrProcessRunInvalid)
	}
	return nil
}

func validProcessRunScopeBinding(kind string, groupID int64, agentID string) bool {
	switch kind {
	case ProcessRunScopeNone:
		return groupID == 0 && agentID == ""
	case ProcessRunScopeGroup:
		return groupID > 0 && agentID == ""
	case ProcessRunScopeAgent:
		return groupID == 0 && agentID != "" && validProcessRuntimeText(agentID, MaxProcessRunScopeAgentID, false)
	}
	return false
}

func validateProcessRunEvents(events []ProcessRunEvent, allowAutoSequence bool) error {
	if len(events) > MaxProcessRunEventsPerTransition {
		return fmt.Errorf("%w: at most %d evidence events may commit per transition", ErrProcessRunInvalid, MaxProcessRunEventsPerTransition)
	}
	autoSequence := allowAutoSequence && len(events) > 0 && events[0].Sequence == 0
	var prior int64
	for index, event := range events {
		if event.RunID != "" {
			return fmt.Errorf("%w: event %d must not set run id", ErrProcessRunInvalid, index)
		}
		if autoSequence && event.Sequence != 0 {
			return fmt.Errorf("%w: transition evidence sequences must be all zero or all caller-assigned", ErrProcessRunEventSequence)
		}
		if !autoSequence && (event.Sequence <= 0 || (index > 0 && event.Sequence <= prior)) {
			return fmt.Errorf("%w: evidence sequences must be positive and strictly increasing", ErrProcessRunEventSequence)
		}
		if !validProcessRunEventTime(event.OccurredAt) {
			return fmt.Errorf("%w: event %d occurrence time must be representable as RFC3339", ErrProcessRunInvalid, index)
		}
		if !validProcessRuntimeNodeID(event.NodeID) {
			return fmt.Errorf("%w: invalid event node id", ErrProcessRunInvalid)
		}
		if !validProcessRuntimeIdentifier(event.Kind, MaxProcessRunEventKind, false) {
			return fmt.Errorf("%w: invalid event kind", ErrProcessRunInvalid)
		}
		if !validProcessRuntimeText(event.Actor, MaxProcessRunEventActor, true) {
			return fmt.Errorf("%w: invalid event actor", ErrProcessRunInvalid)
		}
		if err := validateProcessJSONObject("event payload", event.PayloadJSON, MaxProcessRunEventPayloadBytes); err != nil {
			return err
		}
		prior = event.Sequence
	}
	return nil
}

// CreateProcessRun atomically inserts the initial canonical checkpoint and any
// initial evidence. The state version always starts at one.
func CreateProcessRun(input ProcessRunCreate) error {
	if len(input.ProgramAuthorizationsJSON) == 0 {
		// Pre-runtime integration callers construct no authorization field. Keep
		// that source-compatible while failing closed: an omitted value means the
		// explicit empty authorization set, never authorization inferred from the
		// template.
		input.ProgramAuthorizationsJSON = json.RawMessage(`[]`)
	}
	if err := validateProcessRunCreate(input); err != nil {
		return err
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

	if err := requirePeerTrustTx(tx, input.By); err != nil {
		return err
	}
	mark := input.By.made()
	if strings.HasPrefix(input.Scope.Owner, "peer:") {
		mark = PeerMark{} // a restricted machine's own run, which its owner says already
	}
	now := dbTime(time.Now().UTC())
	scope := normalizeProcessRunScope(input.Scope)
	result, err := tx.Exec(`INSERT INTO process_runs
		(id, template_ref, template_snapshot_json, params_json, program_authorizations_json, status,
		 state_version, checkpoint_json, created_at, updated_at,
		 scope_kind, scope_group_id, scope_agent_id, owner, scope_state, task_id, made_by_peer, made_by_act)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
		input.ID, input.TemplateRef, string(input.TemplateSnapshotJSON), string(input.ParamsJSON), string(input.ProgramAuthorizationsJSON), input.Status,
		InitialProcessRunStateVersion, string(input.CheckpointJSON), now, now,
		scope.Kind, scope.GroupID, scope.AgentID, scope.Owner, ProcessRunScopeBound, input.Scope.TaskID, mark.Peer, mark.Act)
	if err != nil {
		return fmt.Errorf("create process run: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrProcessRunExists
	}
	if err := insertProcessRunEvents(tx, input.ID, input.InitialEvents); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit process run creation: %w", err)
	}
	return nil
}

// TransitionProcessRun performs one optimistic checkpoint transition. A stale
// expected version, evidence conflict, or any other error rolls back the
// checkpoint/status/version update together with every evidence insert.
func TransitionProcessRun(runID string, transition ProcessRunTransition) (int64, error) {
	if !validProcessRuntimeIdentifier(runID, MaxProcessRunIDBytes, false) {
		return 0, fmt.Errorf("%w: invalid run id", ErrProcessRunInvalid)
	}
	if transition.ExpectedStateVersion <= 0 || transition.ExpectedStateVersion == math.MaxInt64 {
		return 0, fmt.Errorf("%w: invalid expected state version", ErrProcessRunInvalid)
	}
	if !validProcessRuntimeIdentifier(transition.Status, MaxProcessRunStatusBytes, false) {
		return 0, fmt.Errorf("%w: invalid run status", ErrProcessRunInvalid)
	}
	if err := validateProcessJSONObject("checkpoint", transition.CheckpointJSON, MaxProcessRunCheckpointBytes); err != nil {
		return 0, err
	}
	if err := validateProcessRunEvents(transition.Events, true); err != nil {
		return 0, err
	}

	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	nextVersion := transition.ExpectedStateVersion + 1
	result, err := tx.Exec(`UPDATE process_runs
		SET status = ?, state_version = ?, checkpoint_json = ?, updated_at = ?
		WHERE id = ? AND state_version = ?`, transition.Status, nextVersion,
		string(transition.CheckpointJSON), dbTime(time.Now().UTC()),
		runID, transition.ExpectedStateVersion)
	if err != nil {
		return 0, fmt.Errorf("update process run checkpoint: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if rows != 1 {
		var actual int64
		if err := tx.QueryRow(`SELECT state_version FROM process_runs WHERE id = ?`, runID).Scan(&actual); errors.Is(err, sql.ErrNoRows) {
			return 0, ErrProcessRunNotFound
		} else if err != nil {
			return 0, err
		}
		return 0, &ProcessRunVersionConflictError{Expected: transition.ExpectedStateVersion, Actual: actual}
	}
	if a := transition.Amendment; a != nil {
		if err := applyProcessRunAmendmentTx(tx, runID, a.ID, a.By, a.TemplateJSON); err != nil {
			return 0, err
		}
	}
	events := transition.Events
	if len(events) > 0 {
		var lastSequence int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(sequence), 0) FROM process_run_events WHERE run_id = ?`, runID).Scan(&lastSequence); err != nil {
			return 0, err
		}
		if events[0].Sequence == 0 {
			if lastSequence > math.MaxInt64-int64(len(events)) {
				return 0, fmt.Errorf("%w: evidence sequence exhausted", ErrProcessRunEventSequence)
			}
			events = append([]ProcessRunEvent(nil), events...)
			for index := range events {
				events[index].Sequence = lastSequence + int64(index) + 1
			}
		} else if events[0].Sequence <= lastSequence {
			return 0, fmt.Errorf("%w: next sequence %d is not after %d", ErrProcessRunEventSequence, events[0].Sequence, lastSequence)
		}
	}
	if err := insertProcessRunEvents(tx, runID, events); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit process run transition: %w", err)
	}
	return nextVersion, nil
}

func insertProcessRunEvents(tx *sql.Tx, runID string, events []ProcessRunEvent) error {
	for _, event := range events {
		result, err := tx.Exec(`INSERT INTO process_run_events
			(run_id, sequence, occurred_at, node_id, kind, payload_json, actor)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(run_id, sequence) DO NOTHING`, runID, event.Sequence,
			dbTime(event.OccurredAt.UTC()), event.NodeID, event.Kind,
			string(event.PayloadJSON), event.Actor)
		if err != nil {
			return fmt.Errorf("append process run evidence sequence %d: %w", event.Sequence, err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return fmt.Errorf("%w: sequence %d", ErrProcessRunEventSequence, event.Sequence)
		}
	}
	return nil
}

type processRunScanner interface{ Scan(...any) error }

func scanProcessRun(scanner processRunScanner) (*ProcessRun, error) {
	var run ProcessRun
	var id, templateRef, snapshot, params, authorizations, status, checkpoint sql.NullString
	var created, updated dbTimestamp
	var stateVersion sql.NullInt64
	var scope processRunScopeColumns
	if err := scanner.Scan(append([]any{&id, &templateRef, &snapshot, &params, &authorizations, &status,
		&stateVersion, &checkpoint, &created, &updated}, scope.targets()...)...); err != nil {
		return nil, err
	}
	if !id.Valid || !templateRef.Valid || !snapshot.Valid || !params.Valid || !authorizations.Valid || !status.Valid ||
		!stateVersion.Valid || !checkpoint.Valid || !created.valid || !updated.valid {
		return nil, ErrProcessRunCorrupt
	}
	run.ID, run.TemplateRef, run.Status = id.String, templateRef.String, status.String
	run.StateVersion = stateVersion.Int64
	if !validProcessRuntimeIdentifier(run.ID, MaxProcessRunIDBytes, false) ||
		!validProcessRuntimeIdentifier(run.Status, MaxProcessRunStatusBytes, false) ||
		run.StateVersion <= 0 {
		return nil, ErrProcessRunCorrupt
	}
	var err error
	if err = validateProcessJSONObject("params", []byte(params.String), MaxProcessRunParamsBytes); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcessRunCorrupt, err)
	}
	var authorizationProfiles []string
	if err := decodeProcessRunAuthorizations([]byte(authorizations.String), &authorizationProfiles); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcessRunCorrupt, err)
	}
	if err := validateProcessJSONObject("checkpoint", []byte(checkpoint.String), MaxProcessRunCheckpointBytes); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcessRunCorrupt, err)
	}
	if run.Scope, err = scope.decode(); err != nil {
		return nil, err
	}
	run.CreatedAt = created.Time()
	run.UpdatedAt = updated.Time()
	run.TemplateSnapshotJSON = json.RawMessage(strings.Clone(snapshot.String))
	run.ParamsJSON = json.RawMessage(strings.Clone(params.String))
	run.ProgramAuthorizationsJSON = json.RawMessage(strings.Clone(authorizations.String))
	run.CheckpointJSON = json.RawMessage(strings.Clone(checkpoint.String))
	return &run, nil
}

// Every variable-sized column is length-gated inside SQLite before the driver
// receives it. CAST(... AS BLOB) makes length count bytes, not Unicode code
// points. A corrupt oversized value becomes NULL and scanProcessRun fails
// closed without materializing it in Go.
const processRunSelect = `SELECT
	CASE WHEN typeof(id) = 'text' AND length(CAST(id AS BLOB)) BETWEEN 1 AND ? THEN id END,
	CASE WHEN typeof(template_ref) = 'text' AND length(CAST(template_ref AS BLOB)) BETWEEN 1 AND ? THEN template_ref END,
	CASE WHEN typeof(template_snapshot_json) = 'text' AND length(CAST(template_snapshot_json AS BLOB)) BETWEEN 1 AND ? THEN template_snapshot_json END,
	CASE WHEN typeof(params_json) = 'text' AND length(CAST(params_json AS BLOB)) BETWEEN 1 AND ? THEN params_json END,
	CASE WHEN typeof(program_authorizations_json) = 'text' AND length(CAST(program_authorizations_json AS BLOB)) BETWEEN 2 AND ? THEN program_authorizations_json END,
	CASE WHEN typeof(status) = 'text' AND length(CAST(status AS BLOB)) BETWEEN 1 AND ? THEN status END,
	CASE WHEN typeof(state_version) = 'integer' AND state_version > 0 THEN state_version END,
	CASE WHEN typeof(checkpoint_json) = 'text' AND length(CAST(checkpoint_json AS BLOB)) BETWEEN 1 AND ? THEN checkpoint_json END,
	CASE WHEN typeof(created_at) = 'integer' THEN created_at END,
	CASE WHEN typeof(updated_at) = 'integer' THEN updated_at END,
	` + processRunScopeColumnsSelect + `
	FROM process_runs`

// processRunScopeColumnsSelect projects the scope binding. The group name is
// resolved through the id at read time because groups are renameable; a
// deleted group reads as NULL → "".
const processRunScopeColumnsSelect = `scope_kind, scope_group_id, scope_agent_id, owner, scope_state,
	paused_at, paused_by, task_id, made_by_peer, made_by_act,
	(SELECT name FROM agent_groups WHERE agent_groups.id = process_runs.scope_group_id AND process_runs.scope_kind = 'group')`

type processRunScopeColumns struct {
	kind, agentID, owner, state, groupName sql.NullString
	groupID                                sql.NullInt64
	pausedAt                               dbTimestamp
	pausedBy                               sql.NullString
	taskID                                 sql.NullString
	madeByPeer, madeByAct                  sql.NullString
}

func (c *processRunScopeColumns) targets() []any {
	return []any{&c.kind, &c.groupID, &c.agentID, &c.owner, &c.state, &c.pausedAt, &c.pausedBy, &c.taskID, &c.madeByPeer, &c.madeByAct, &c.groupName}
}

func (c *processRunScopeColumns) decode() (ProcessRunScope, error) {
	if !c.kind.Valid || !c.groupID.Valid || !c.agentID.Valid || !c.owner.Valid || !c.state.Valid || !c.pausedBy.Valid {
		return ProcessRunScope{}, ErrProcessRunCorrupt
	}
	scope := ProcessRunScope{
		Kind: c.kind.String, GroupID: c.groupID.Int64, GroupName: c.groupName.String,
		AgentID: c.agentID.String, Owner: c.owner.String, State: c.state.String,
		PausedBy: c.pausedBy.String, TaskID: c.taskID.String,
		MadeBy: PeerMark{Peer: c.madeByPeer.String, Act: c.madeByAct.String},
	}
	if c.pausedAt.valid {
		scope.PausedAt = c.pausedAt.time
	}
	if !validProcessRunScopeBinding(scope.Kind, scope.GroupID, scope.AgentID) ||
		!validProcessRuntimeText(scope.Owner, MaxProcessRunOwner, true) ||
		(scope.State != ProcessRunScopeBound && scope.State != ProcessRunScopeOrphaned) {
		return ProcessRunScope{}, ErrProcessRunCorrupt
	}
	return scope, nil
}

func processRunSelectArgs() []any {
	return []any{
		MaxProcessRunIDBytes, MaxProcessRunTemplateRef, MaxProcessRunTemplateSnapshotBytes,
		MaxProcessRunParamsBytes, MaxProcessRunAuthorizationsBytes, MaxProcessRunStatusBytes, MaxProcessRunCheckpointBytes,
	}
}

// GetProcessRun reads the one canonical checkpoint row. It never consults the
// evidence table. A missing run returns ErrProcessRunNotFound.
func GetProcessRun(runID string) (*ProcessRun, error) {
	if !validProcessRuntimeIdentifier(runID, MaxProcessRunIDBytes, false) {
		return nil, fmt.Errorf("%w: invalid run id", ErrProcessRunInvalid)
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	args := append(processRunSelectArgs(), runID)
	run, err := scanProcessRun(d.QueryRow(processRunSelect+` WHERE id = ?`, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrProcessRunNotFound
	}
	return run, err
}

// ListActiveProcessRuns returns a bounded ID-ordered page of canonical
// checkpoints. afterID is an exclusive cursor; pass "" for the first page.
func ListActiveProcessRuns(afterID string, limit int) ([]ProcessRun, error) {
	if afterID != "" && !validProcessRuntimeIdentifier(afterID, MaxProcessRunIDBytes, false) {
		return nil, fmt.Errorf("%w: invalid active-run cursor", ErrProcessRunInvalid)
	}
	if limit <= 0 || limit > MaxProcessRunReadPage {
		return nil, fmt.Errorf("%w: active-run page size must be 1..%d", ErrProcessRunInvalid, MaxProcessRunReadPage)
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	args := append(processRunSelectArgs(), afterID, limit)
	rows, err := d.Query(processRunSelect+`
		WHERE id > ? AND status NOT IN ('completed', 'failed', 'canceled')
		ORDER BY id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	runs := make([]ProcessRun, 0, limit)
	for rows.Next() {
		run, err := scanProcessRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, *run)
	}
	return runs, rows.Err()
}

// ListProcessRunSummaries returns one bounded ID-ordered metadata page,
// including terminal runs. It never selects snapshots, params,
// authorizations, or checkpoints.
func ListProcessRunSummaries(afterID string, limit int, filter ProcessRunFilter) ([]ProcessRunSummary, error) {
	if afterID != "" && !validProcessRuntimeIdentifier(afterID, MaxProcessRunIDBytes, false) {
		return nil, fmt.Errorf("%w: invalid run cursor", ErrProcessRunInvalid)
	}
	if limit <= 0 || limit > MaxProcessRunReadPage {
		return nil, fmt.Errorf("%w: run page size must be 1..%d", ErrProcessRunInvalid, MaxProcessRunReadPage)
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	where, filterArgs := processRunFilterSQL(filter)
	args := append([]any{afterID}, filterArgs...)
	args = append(args, limit)
	return queryProcessRunSummaries(d, `WHERE id > ?`+where+` ORDER BY id LIMIT ?`, limit, args...)
}

// maxProcessRunFailureReason bounds the failure reason a summary carries
// (engine.MaxBlockedReasonBytes, which the checkpoint already holds it to).
const maxProcessRunFailureReason = 1024

// queryProcessRunSummaries runs the bounded metadata projection with the
// given tail (WHERE/ORDER/LIMIT) and its arguments.
func queryProcessRunSummaries(d *sql.DB, tail string, capacity int, tailArgs ...any) ([]ProcessRunSummary, error) {
	args := append([]any{MaxProcessRunIDBytes, MaxProcessRunTemplateRef, MaxProcessRunStatusBytes, MaxProcessRunIDBytes, maxProcessRunFailureReason}, tailArgs...)
	rows, err := d.Query(`SELECT
		CASE WHEN typeof(id) = 'text' AND length(CAST(id AS BLOB)) BETWEEN 1 AND ? THEN id END,
		CASE WHEN typeof(template_ref) = 'text' AND length(CAST(template_ref AS BLOB)) BETWEEN 1 AND ? THEN template_ref END,
		CASE WHEN typeof(status) = 'text' AND length(CAST(status AS BLOB)) BETWEEN 1 AND ? THEN status END,
		CASE WHEN typeof(state_version) = 'integer' AND state_version > 0 THEN state_version END,
		CASE WHEN typeof(created_at) = 'integer' THEN created_at END,
		CASE WHEN typeof(updated_at) = 'integer' THEN updated_at END,
		CASE WHEN status = 'failed' AND json_valid(checkpoint_json) AND typeof(json_extract(checkpoint_json, '$.failure.nodeId')) = 'text'
			THEN substr(json_extract(checkpoint_json, '$.failure.nodeId'), 1, ?) END,
		CASE WHEN status = 'failed' AND json_valid(checkpoint_json) AND typeof(json_extract(checkpoint_json, '$.failure.reason')) = 'text'
			THEN substr(json_extract(checkpoint_json, '$.failure.reason'), 1, ?) END,
		`+processRunScopeColumnsSelect+`
		FROM process_runs `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	runs := make([]ProcessRunSummary, 0, capacity)
	for rows.Next() {
		var id, templateRef, status sql.NullString
		var createdAt, updatedAt dbTimestamp
		var stateVersion sql.NullInt64
		var failedNode, failureReason sql.NullString
		var scopeColumns processRunScopeColumns
		if err := rows.Scan(append([]any{&id, &templateRef, &status, &stateVersion, &createdAt, &updatedAt, &failedNode, &failureReason},
			scopeColumns.targets()...)...); err != nil {
			return nil, err
		}
		scope, err := scopeColumns.decode()
		if err != nil {
			return nil, err
		}
		if !id.Valid || !templateRef.Valid || !status.Valid || !stateVersion.Valid || !createdAt.valid || !updatedAt.valid ||
			!validProcessRuntimeIdentifier(id.String, MaxProcessRunIDBytes, false) ||
			!validProcessRuntimeText(templateRef.String, MaxProcessRunTemplateRef, false) ||
			!validProcessRuntimeIdentifier(status.String, MaxProcessRunStatusBytes, false) {
			return nil, ErrProcessRunCorrupt
		}
		runs = append(runs, ProcessRunSummary{
			ID: id.String, TemplateRef: templateRef.String, Status: status.String,
			FailedNode: failedNode.String, FailureReason: failureReason.String,
			StateVersion: stateVersion.Int64, Scope: scope, CreatedAt: createdAt.Time(), UpdatedAt: updatedAt.Time(),
		})
	}
	return runs, rows.Err()
}

// ListRunnableProcessRunIDs examines one raw ID-ordered active page and returns
// the runnable IDs within it plus an exclusive cursor for the last examined
// row. Applying LIMIT inside the subquery bounds JSON classification even when
// every row requires human reconciliation or a manual decision; snapshots and
// checkpoint bytes are never returned to Go.
func ListRunnableProcessRunIDs(afterID string, limit int) ([]string, string, error) {
	if afterID != "" && !validProcessRuntimeIdentifier(afterID, MaxProcessRunIDBytes, false) {
		return nil, "", fmt.Errorf("%w: invalid runnable-run cursor", ErrProcessRunInvalid)
	}
	if limit <= 0 || limit > MaxProcessRunReadPage {
		return nil, "", fmt.Errorf("%w: runnable-run page size must be 1..%d", ErrProcessRunInvalid, MaxProcessRunReadPage)
	}
	d, err := Open()
	if err != nil {
		return nil, "", err
	}
	// A run is runnable when nothing external is holding it AND it still has
	// work an engine pass could push. The outbox fields are parallel-ready
	// arrays, so an empty (0-length) array, a JSON null, and an absent key all
	// classify as empty via COALESCE(json_array_length(...), 0) = 0.
	//
	// An outstanding program command always excludes the run: it needs explicit
	// reconciliation, not a resume. An outstanding AGENT command does not: it is
	// accounted for by its dispatch record and simply occupies a slot while its
	// performer works, so a sibling ready branch keeps the run runnable. A WAIT
	// command is the same, accounted for by its timer record, and so is a HUMAN
	// command (a step a person performs): it waits on the person, takes no slot
	// and needs no reconcile.
	// An outstanding MESSAGE command makes the run runnable on its own: a message
	// is safe to send again, so a resume picks it up (executor.Prepare) rather
	// than leaving it for reconciliation. A live owner already sending it
	// refuses the resume's claim, so including it then is harmless.
	//
	// An orphaned run (its bound group or agent is gone) is excluded too: it is
	// parked for a human to re-scope, never resumed by the fallback. A paused
	// run likewise waits for the operator's resume.
	//
	// Everything else the run could be parked on is decided by one comparison:
	// the run has pushable work exactly when it holds MORE ready nodes than
	// awaited decision obligations. Every awaited obligation names a node that
	// is itself ready, so a surplus ready node is a task or an engine-owned node
	// nothing external is holding — which is precisely what a resume can push.
	//
	// That single rule covers both parked shapes without naming either one:
	//
	//   - a decision parked on a human is excluded, so the periodic fallback does
	//     not reload and re-prepare it every tick, while a sibling branch holding
	//     a ready task still keeps the run runnable rather than stranded until
	//     some unrelated event resumes it;
	//   - a branch parked on an operator resolution is BLOCKED, not ready, so a
	//     blocked-only run counts zero ready nodes and is likewise excluded —
	//     while a blocked branch beside a live sibling still resumes normally.
	//
	// The nested CASE keeps json_type/json_each off malformed checkpoints, which
	// then count zero ready nodes and are left alone rather than reloaded every
	// tick only to fail at the reconstruction boundary.
	rows, err := d.Query(`SELECT
		CASE WHEN typeof(id) = 'text' AND length(CAST(id AS BLOB)) BETWEEN 1 AND ? THEN id END,
		CASE WHEN json_valid(checkpoint_json) = 1
			AND scope_state = 'bound'
			AND paused_at IS NULL
			AND CASE WHEN json_type(checkpoint_json, '$.commands') = 'array'
					THEN (SELECT COUNT(*) FROM json_each(checkpoint_json, '$.commands')
						WHERE COALESCE(json_extract(value, '$.kind'), '') NOT IN ('agent', 'wait', 'message', 'human'))
					ELSE 0 END = 0
			AND (CASE WHEN json_type(checkpoint_json, '$.commands') = 'array'
					THEN (SELECT COUNT(*) FROM json_each(checkpoint_json, '$.commands')
						WHERE json_extract(value, '$.kind') = 'message')
					ELSE 0 END > 0
				OR CASE WHEN json_type(checkpoint_json, '$.nodes') = 'object'
					THEN (SELECT COUNT(*) FROM json_each(checkpoint_json, '$.nodes')
						WHERE value = 'ready')
					ELSE 0 END
				> COALESCE(json_array_length(checkpoint_json, '$.awaitingDecisions'), 0))
			THEN 1 ELSE 0 END
		FROM (
			SELECT id, checkpoint_json, scope_state, paused_at FROM process_runs
			WHERE id > ? AND status NOT IN ('completed', 'failed', 'canceled')
			ORDER BY id LIMIT ?
		) AS active_page
		ORDER BY id`, MaxProcessRunIDBytes, afterID, limit)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()
	ids := make([]string, 0, limit)
	lastExamined := ""
	examined := 0
	for rows.Next() {
		var id sql.NullString
		var runnable bool
		if err := rows.Scan(&id, &runnable); err != nil {
			return nil, "", err
		}
		if !id.Valid || !validProcessRuntimeIdentifier(id.String, MaxProcessRunIDBytes, false) {
			return nil, "", ErrProcessRunCorrupt
		}
		examined++
		lastExamined = id.String
		if runnable {
			ids = append(ids, id.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if examined < limit {
		lastExamined = ""
	}
	return ids, lastExamined, nil
}

func scanProcessRunEvent(scanner processRunScanner) (ProcessRunEvent, error) {
	var event ProcessRunEvent
	var runID, nodeID, kind, payload, actor sql.NullString
	var occurred dbTimestamp
	var sequence sql.NullInt64
	if err := scanner.Scan(&runID, &sequence, &occurred, &nodeID,
		&kind, &payload, &actor); err != nil {
		return ProcessRunEvent{}, err
	}
	if !runID.Valid || !sequence.Valid || !occurred.valid || !nodeID.Valid ||
		!kind.Valid || !payload.Valid || !actor.Valid {
		return ProcessRunEvent{}, ErrProcessRunCorrupt
	}
	event.RunID, event.Sequence, event.NodeID = runID.String, sequence.Int64, nodeID.String
	event.Kind, event.Actor = kind.String, actor.String
	if !validProcessRuntimeIdentifier(event.RunID, MaxProcessRunIDBytes, false) || event.Sequence <= 0 ||
		!validProcessRuntimeNodeID(event.NodeID) ||
		!validProcessRuntimeIdentifier(event.Kind, MaxProcessRunEventKind, false) ||
		!validProcessRuntimeText(event.Actor, MaxProcessRunEventActor, true) {
		return ProcessRunEvent{}, ErrProcessRunCorrupt
	}
	if err := validateProcessJSONObject("event payload", []byte(payload.String), MaxProcessRunEventPayloadBytes); err != nil {
		return ProcessRunEvent{}, fmt.Errorf("%w: %v", ErrProcessRunCorrupt, err)
	}
	event.OccurredAt = occurred.Time()
	event.PayloadJSON = json.RawMessage(strings.Clone(payload.String))
	return event, nil
}

const processRunEventSelect = `SELECT
	CASE WHEN typeof(run_id) = 'text' AND length(CAST(run_id AS BLOB)) BETWEEN 1 AND ? THEN run_id END,
	CASE WHEN typeof(sequence) = 'integer' AND sequence > 0 THEN sequence END,
	CASE WHEN typeof(occurred_at) = 'integer' THEN occurred_at END,
	CASE WHEN typeof(node_id) = 'text' AND length(CAST(node_id AS BLOB)) <= ? THEN node_id END,
	CASE WHEN typeof(kind) = 'text' AND length(CAST(kind AS BLOB)) BETWEEN 1 AND ? THEN kind END,
	CASE WHEN typeof(payload_json) = 'text' AND length(CAST(payload_json AS BLOB)) BETWEEN 1 AND ? THEN payload_json END,
	CASE WHEN typeof(actor) = 'text' AND length(CAST(actor AS BLOB)) <= ? THEN actor END
	FROM process_run_events`

func processRunEventSelectArgs() []any {
	return []any{
		MaxProcessRunIDBytes, MaxProcessRunNodeIDBytes,
		MaxProcessRunEventKind, MaxProcessRunEventPayloadBytes, MaxProcessRunEventActor,
	}
}

// ListProcessRunEvents returns evidence after afterSequence, oldest first. It
// is deliberately separate from checkpoint reads and always bounded.
func ListProcessRunEvents(runID string, afterSequence int64, limit int) ([]ProcessRunEvent, error) {
	if !validProcessRuntimeIdentifier(runID, MaxProcessRunIDBytes, false) || afterSequence < 0 {
		return nil, fmt.Errorf("%w: invalid evidence cursor", ErrProcessRunInvalid)
	}
	if limit <= 0 || limit > MaxProcessRunEventReadPage {
		return nil, fmt.Errorf("%w: evidence page size must be 1..%d", ErrProcessRunInvalid, MaxProcessRunEventReadPage)
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	args := append(processRunEventSelectArgs(), runID, afterSequence, limit)
	rows, err := d.Query(processRunEventSelect+`
		WHERE run_id = ? AND sequence > ? ORDER BY sequence LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	events := make([]ProcessRunEvent, 0, limit)
	for rows.Next() {
		event, err := scanProcessRunEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

// ListLatestProcessRunNodeEvents returns, for each node, the newest event of
// one of kinds among the run's newest MaxProcessRunEventReadPage such events,
// newest first. It is the bounded read behind per-node "last attempt" facts
// the read model projects without replaying the run's whole evidence.
func ListLatestProcessRunNodeEvents(runID string, kinds ...string) ([]ProcessRunEvent, error) {
	if !validProcessRuntimeIdentifier(runID, MaxProcessRunIDBytes, false) || len(kinds) == 0 {
		return nil, fmt.Errorf("%w: invalid evidence query", ErrProcessRunInvalid)
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	args := append(processRunEventSelectArgs(), runID)
	for _, kind := range kinds {
		args = append(args, kind)
	}
	args = append(args, MaxProcessRunEventReadPage)
	rows, err := d.Query(processRunEventSelect+`
		WHERE run_id = ? AND kind IN (?`+strings.Repeat(", ?", len(kinds)-1)+`)
		ORDER BY sequence DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	var events []ProcessRunEvent
	for rows.Next() {
		event, err := scanProcessRunEvent(rows)
		if err != nil {
			return nil, err
		}
		if seen[event.NodeID] {
			continue
		}
		seen[event.NodeID] = true
		events = append(events, event)
	}
	return events, rows.Err()
}

// DeleteProcessRunsWithoutCheckpointVersion removes run checkpoints (and, via
// the schema's cascade, their evidence rows) whose stored checkpoint does not
// carry the given schema version. This is the sanctioned Take2 wipe for a
// pre-graduation checkpoint schema change: there are deliberately no
// migrators, and filesystem template/authoring state plus every non-runtime
// SQLite table stay untouched. The returned count is the number of run
// checkpoints removed.
func DeleteProcessRunsWithoutCheckpointVersion(version int) (int64, error) {
	if version <= 0 {
		return 0, fmt.Errorf("%w: invalid checkpoint schema version", ErrProcessRunInvalid)
	}
	d, err := Open()
	if err != nil {
		return 0, err
	}
	// IS NOT keeps the predicate true when json_extract yields NULL (missing
	// key or non-JSON bytes), so unversioned and corrupt checkpoints wipe too.
	result, err := d.Exec(`DELETE FROM process_runs
		WHERE json_valid(checkpoint_json) = 0
			OR json_extract(checkpoint_json, '$.version') IS NOT ?`, version)
	if err != nil {
		return 0, fmt.Errorf("wipe incompatible process runs: %w", err)
	}
	return result.RowsAffected()
}

// WipeProcessRuntimeData removes only SQLite run checkpoints and their
// cascading evidence rows. Filesystem template versions, heads, layouts,
// snippets, and every non-runtime SQLite table are intentionally outside this
// operation. The returned count is the number of run checkpoints removed.
func WipeProcessRuntimeData() (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.Exec(`DELETE FROM process_runs`)
	if err != nil {
		return 0, fmt.Errorf("wipe process runtime data: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit process runtime wipe: %w", err)
	}
	return count, nil
}

// ListActiveGroupProcessRunSummaries returns up to limit runs scoped to
// groupID that have not finished, as bounded metadata.
func ListActiveGroupProcessRunSummaries(groupID int64, limit int) ([]ProcessRunSummary, error) {
	if limit <= 0 || limit > MaxProcessRunReadPage {
		return nil, fmt.Errorf("%w: active-run page size must be 1..%d", ErrProcessRunInvalid, MaxProcessRunReadPage)
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryProcessRunSummaries(d, `WHERE scope_group_id = ? AND status NOT IN ('completed', 'failed', 'canceled') ORDER BY id LIMIT ?`,
		limit, groupID, limit)
}

// ProcessTemplatesRun is the set of template ids with at least one run, of
// any status. An editor keeps a template's step ids once it has run: run
// views, decisions and agent messages name the steps by them.
func ProcessTemplatesRun() (map[string]bool, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT DISTINCT substr(template_ref, 1, instr(template_ref, '@') - 1)
		FROM process_runs WHERE typeof(template_ref) = 'text' AND instr(template_ref, '@') > 1`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
