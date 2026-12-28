package core

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// SpawnOutcome is the success result of executeSpawn.
type SpawnOutcome struct {
	AgentID     string
	ConvID      string
	Label       string
	TmuxSession string
	Harness     string
	Model       string
	Effort      string
	// FocusMode reports what the auto-focus attempt (if AutoFocus was
	// requested) actually did: "" (not requested, or the pane never came
	// up within the poll), "native" (a real GUI terminal window opened),
	// or "browser" (explicit web-terminal target, or no native window could be
	// popped and the caller should fall back to the in-browser terminal, same as
	// handleDashboardOpenWindowAPI's mode:"browser"). Usually set by the
	// focusSpawn closure; a deferred OpenCode response preserves the explicit
	// browser intent before that closure can run.
	FocusMode string
	// Resolved is the launch shape that actually took effect, per field, with the
	// tier that chose it — the same echo handleGroupSpawn renders on the direct
	// spawn path, built here so EVERY caller has one.
	//
	// Hung on the outcome rather than threaded out to the callers that want it:
	// a caller written next year gets provenance by existing rather than by
	// remembering to ask, which is the only version of this property that stays
	// true. It replaces the narrow copilot_api-only Notes channel TCL-1090 landed
	// as a stopgap; that field's one disclosure is now the CopilotAPI field here.
	Resolved *agentwire.ResolvedLaunch
	// BriefNote says that the agent cannot get at its briefing (spawnParams.briefNote).
	BriefNote string
}

// SpawnFailure is a typed failure from executeSpawn. The HTTP handler
// maps Status/Kind/Msg straight onto writeError; the template
// instantiator ignores the HTTP-specific fields and reports Msg in its
// per-agent result.
type SpawnFailure struct {
	Status int
	Kind   string
	Msg    string
}

// ErrSpawnResponseWritten is the failure a step or gate returns when a shared
// helper it called has already written the response (a refusal, or an
// ask-human approval in flight). writeSpawnFailure writes nothing more for it.
var ErrSpawnResponseWritten = &SpawnFailure{}

// SpawnUnconfirmedKind is a launch that was started but not seen to come up.
const SpawnUnconfirmedKind = "spawn_unconfirmed"

// HarnessOrDefault normalizes a (possibly blank) harness name to a canonical
// name for equality checks: a blank name means the default harness (Claude
// Code), so "" and "claude" compare equal.
func HarnessOrDefault(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return harness.DefaultName
	}
	return name
}
