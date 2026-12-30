package testharness

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/conv"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// Flow wraps a World with a small Given/When/Then DSL so flow tests
// read as a sequence of intent-named calls rather than raw HTTP +
// JSON plumbing. A test reads top-to-bottom:
//
//	f := newFlow(t)              // setup
//	f.HaveGroup("alpha")         // Given
//	sp := f.AsHuman().Spawn(…)   // When
//	f.AssertSentContains(…)      // Then
//
// testharness can't import agentd (would cycle), so the test owns
// the mux + peer wrappers and passes them in via NewFlow.
type Flow struct {
	T     *testing.T
	World *World
	Mux   http.Handler

	humanWrap     func(*http.Request) *http.Request
	agentWrap     func(*http.Request, string) *http.Request
	currPeer      func(*http.Request) *http.Request
	currAgentConv string
}

// NewFlow wires a World + http.Handler + the agentd peer wrappers.
// `human` and `agent` are normally `agentd.AsHumanPeer` and
// `agentd.AsAgentPeer`. The default scope is human; per-call
// AsHuman / AsAgent override it.
func NewFlow(
	t *testing.T,
	w *World,
	mux http.Handler,
	human func(*http.Request) *http.Request,
	agent func(*http.Request, string) *http.Request,
) *Flow {
	t.Helper()
	return &Flow{
		T:         t,
		World:     w,
		Mux:       mux,
		humanWrap: human,
		agentWrap: agent,
		currPeer:  human,
	}
}

// SpawnerLike mirrors the agentd.Spawner interface here to avoid an
// import cycle (agentd_test imports testharness, so testharness
// can't import agentd directly). Go interfaces are structural; any
// concrete type satisfying agentd.Spawner satisfies this too, so a
// flowtest.NewFlow can do `agentd.Spawn = mocks.Spawner` directly.
type SpawnerLike interface {
	SpawnNew(args clcommon.SpawnArgs) error
	SpawnResume(args clcommon.SpawnArgs) error
}

// Mocks bundles the default boundary impls for the v2 simulators.
// Tests assign these to the production package vars
// (clcommon.Default, agentd.Spawn) at setup, with t.Cleanup
// restoring the originals.
type Mocks struct {
	// Tmux is a TmuxSim — answers has-session against an alive table,
	// routes send-keys to the attached CCSim, models kill-session.
	// Drop-in for clcommon.Default.
	Tmux clcommon.Tmux

	// Spawner builds CCSims on SpawnNew and re-attaches them on
	// SpawnResume. Drop-in for agentd.Spawn. Production poll loops
	// see SessionRow + alive flag the moment SpawnNew returns.
	Spawner SpawnerLike

	// SandboxLayer deterministically answers and records the interactive-pane
	// and relay-free-server host-capability probes. flowtest.NewFlow installs
	// its methods through agentd's existing paired test seam.
	SandboxLayer *SandboxLayerSim
}

// DefaultMocks builds the canonical mock set against this World.
// flowtest.NewFlow does the package-var swap with t.Cleanup.
func (w *World) DefaultMocks(t *testing.T) Mocks {
	t.Helper()
	return Mocks{
		Tmux:         w.Tmux,
		Spawner:      &simSpawner{t: t, w: w},
		SandboxLayer: w.SandboxLayer,
	}
}

// simSpawner is the SpawnerLike implementation backed by CCSim +
// TmuxSim. SpawnNew creates a fresh CCSim, writes the SessionRow the
// hook callback would have written in prod, and registers in
// TmuxSim. SpawnResume locates an existing CCSim or hydrates from
// disk and re-attaches under a fresh resume label.
type simSpawner struct {
	t *testing.T
	w *World
}

func saveSessionWithResumeProvenance(row *db.SessionRow) error {
	if row.ResumeProvenance == "" && row.Cwd != "" {
		// Many non-lifecycle flow tests intentionally use synthetic absolute
		// paths such as /work. Mirror production's legacy/unusable state when
		// such a path cannot be physically identified; resume-specific fixtures
		// use real directories and therefore receive valid provenance.
		if captured, err := resumeprovenance.Capture(row.Cwd); err == nil {
			if encoded, encodeErr := resumeprovenance.Encode(captured); encodeErr == nil {
				row.ResumeProvenance = encoded
			}
		}
	}
	return db.SaveSession(row)
}

// recordLaunchPosture mirrors the OUT-OF-BAND writes production's `tclaude
// session new` performs immediately after its session row lands: the launch
// postures that SaveSession's UPSERT deliberately does not own
// (auto-memory, the startup-context trims, the auto-compaction window).
//
// Without this the simulator is faithful for one hop and lies on the second: a
// relaunch reads the SOURCE conv's recorded posture, so a successor whose row was
// never annotated reads "nothing recorded" and the posture silently evaporates at
// generation 2 — for every field on this list, including ones that work correctly
// in production. That made multi-hop carry untestable, which is exactly where
// these regressions hide.
//
// Gated on the Claude Code harness the same way the production writes are, so a
// Codex/OpenCode spawn records nothing.
func recordLaunchPosture(label string, args clcommon.SpawnArgs) error {
	if args.RouteHelperLaunchGeneration != "" {
		if err := db.SetSessionExitLaunchGeneration(label, args.RouteHelperLaunchGeneration); err != nil {
			return err
		}
	}
	if args.Harness != "" && args.Harness != harness.DefaultName {
		// As session.RecordLaunchPosture: the pinned window is recorded for
		// every harness that honours one.
		if h, ok := harness.Get(args.Harness); ok && h.SupportsAutoCompactWindow() {
			return db.SetSessionAutoCompactWindow(label, args.AutoCompactWindow)
		}
		return nil
	}
	if err := db.SetSessionPeerMessaging(label, args.PeerMessaging); err != nil {
		return err
	}
	if err := db.SetSessionAutoMemory(label, args.AutoMemory); err != nil {
		return err
	}
	if err := db.SetSessionContextFeatures(label, args.ContextFeatures); err != nil {
		return err
	}
	return db.SetSessionAutoCompactWindow(label, args.AutoCompactWindow)
}

// resolveLaunchOSSandbox mirrors what production's session/new.go records at
// the launch boundary: whether the OS sandbox will ACTUALLY confine this agent,
// and what decided that (TCL-729). Omitting it here would leave simulated rows
// claiming no verdict for launches that always have one in production, and a
// dashboard read path exercised against those rows would quietly under-report.
//
// It resolves against the flow test's temp $HOME, so a test that writes a
// settings.json gets the same answer a real launch under that config would.
// An unknown harness tag simply records nothing, which is what a harness with
// no verdict does anyway.
// It is implementation-aware for the same reason production is: an outer-layer
// launch's verdict is about TCLAUDE's wall, not the harness's, and production
// replaces the harness verdict wholesale for one (session/new.go). Deriving it
// from the harness mode instead would record `off` for a tclaude-layer launch
// — the harness's inner wall is deliberately stood down there — and hand the
// dashboard badge the exact opposite of the truth.
//
// The modelled outer launch is the host-open, host-inherited-root one, which is
// what a spawn resolves to when its profile declares no network or socket
// rules. A constructed-root (isolated/filtered) launch's verdict is not
// modelled; flow tests asserting those postures drive the real resolvers
// directly. Host capability is likewise not re-probed here: SandboxLayerSim
// already governs whether a launch reaches a spawner at all.
func resolveLaunchOSSandbox(
	harnessName, harnessBuiltinMode, chosenBy, cwd, implementation string,
) harness.LaunchOSSandbox {
	h, err := harness.Resolve(harnessName)
	if err != nil {
		return harness.LaunchOSSandbox{}
	}
	switch normalized, implErr := sandboxpolicy.NormalizeImplementation(implementation); {
	case implErr != nil:
	case normalized == sandboxpolicy.ImplementationTclaudeLayer:
		return session.TclaudeLayerLaunchOSSandboxForHarness(
			h.Name,
			sandboxpolicy.NetworkHostOpen,
			sandboxpolicy.RootHostInherited,
			sandboxpolicy.NetworkEngineUnset,
		)
	}
	return harness.ResolveLaunchOSSandbox(h, harnessBuiltinMode, chosenBy, cwd)
}

// launchHarnessBuiltinMode is what a simulated spawner PERSISTS as its session row's
// sandbox mode, and it exists because `args.Sandbox` is the REQUESTED mode
// while production records the mode the selected implementation launches
// under. `tclaude session new` — the process these spawners stand in for —
// runs the request through harness.ResolveSandboxImplementationMode before it
// writes the row, so a simulator that persisted the request would leave flow
// tests asserting a posture no production row ever holds (TCL-989).
//
// A harness or implementation the resolver rejects records the requested mode
// unchanged: the launch boundaries refuse those combinations long before a row
// is written, so there is no production value to mirror, and failing here would
// turn a validation test into a simulator panic.
func launchHarnessBuiltinMode(harnessName, harnessBuiltinMode, implementation string) string {
	h, err := harness.Resolve(harnessName)
	if err != nil {
		return harnessBuiltinMode
	}
	normalized, err := sandboxpolicy.NormalizeImplementation(implementation)
	if err != nil {
		return harnessBuiltinMode
	}
	resolved, err := harness.ResolveSandboxImplementationMode(h, harnessBuiltinMode, normalized)
	if err != nil {
		return harnessBuiltinMode
	}
	return resolved
}

// SpawnNew builds the harness-appropriate pane sim, writes the SessionRow
// the production hook callback would have written, and registers in
// TmuxSim. harness=="codex" routes to a CodexSim + a harness="codex" row;
// everything else (""/"claude") keeps the CCSim path byte-for-byte as
// before the seam, so the production Spawner signature is satisfied with no
// behaviour change for Claude Code.
func (s *simSpawner) SpawnNew(args clcommon.SpawnArgs) error {
	if err := CheckSpawnDirProofMarker(args); err != nil {
		return err
	}
	if err := checkOpenCodeManagedLaunch(args); err != nil {
		return err
	}
	if args.Harness == codexHarnessName {
		return s.spawnNewCodex(args)
	}
	if args.Harness == CopilotHarnessName {
		return s.spawnNewCopilot(args)
	}
	if args.Harness == geminiHarnessName {
		return s.spawnNewGemini(args)
	}
	if args.Harness == piHarnessName {
		return s.spawnNewPi(args)
	}
	label := args.Label
	// The launch-enrollment spawn path presets the conv-id (claude
	// --session-id); honor it so the sim's .jsonl + SessionRow use the id the
	// daemon already enrolled against. An empty SessionID keeps the historical
	// behaviour of minting a fresh id (a human `session new`, or the legacy
	// inject-after-connect path where the conv-id comes from the hook).
	var cc *CCSim
	if args.SessionID != "" {
		cc = NewCCSimWithID(s.t, s.w.HomeDir, args.SessionID, args.Cwd)
	} else {
		cc = NewCCSim(s.t, s.w.HomeDir, args.Cwd)
	}
	// The session row's ID is the agent's TCLAUDE_SESSION_ID — the
	// stable key the hook callback tracks conv-id rotations against.
	cc.SessionID = label
	// Model a pane whose TUI is not reading input yet, when the test asked for
	// one. Set before Start so the very first injected submit is swallowed.
	cc.SetInputUnreadyForEnters(s.w.SpawnInputUnreadyEnters)
	if err := cc.Start(); err != nil {
		return err
	}
	// Launch-arg rename + welcome (the launch-enrollment path): real `claude
	// --name` writes a custom-title turn at startup — byte-identical to its
	// /rename — and the positional [prompt] lands as the first user turn.
	// Mirror both so the production read paths (conv_index title resolution;
	// the agent's first turn) see what a launch-enrolled CC would have
	// written, with NO tmux send-keys. Empty on the legacy / human path.
	if args.Name != "" {
		if err := cc.WriteCustomTitle(args.Name); err != nil {
			return err
		}
	}
	if args.InitialPrompt != "" {
		if err := cc.WriteUserTurn(args.InitialPrompt); err != nil {
			return err
		}
	}
	// Capture the effort, model and sandbox the spawn path threaded
	// through, keyed by the new conv-id, so a flow test can assert them —
	// the same way the cwd is observable via the SessionRow written below.
	s.w.RecordSpawnEffort(cc.ConvID, args.Effort)
	s.w.RecordSpawnModel(cc.ConvID, args.Model)
	s.w.RecordSpawnSandbox(cc.ConvID, args.Sandbox)
	s.w.RecordSpawnSandboxPolicy(cc.ConvID, args.EffectiveSandbox)
	s.w.RecordSpawnAskTimeout(cc.ConvID, args.AskUserQuestionTimeout)
	s.w.RecordSpawnApproval(cc.ConvID, args.Approval)
	s.w.RecordSpawnAutoReview(cc.ConvID, args.AutoReview)
	s.w.RecordSpawnTrustDir(cc.ConvID, args.TrustDir)
	s.w.RecordSpawnRemoteControl(cc.ConvID, args.RemoteControl)
	s.w.RecordSpawnAutoMemory(cc.ConvID, args.AutoMemory)
	s.w.RecordSpawnPeerMessaging(cc.ConvID, args.PeerMessaging)
	s.w.RecordSpawnContextFeatures(cc.ConvID, args.ContextFeatures)
	s.w.RecordSpawnAutoCompactWindow(cc.ConvID, args.AutoCompactWindow)
	s.w.RecordSpawnCopilotAPI(cc.ConvID, args.CopilotAPI)
	s.w.RecordSpawnSandboxImplementation(cc.ConvID, args.SandboxImplementation)
	s.w.RecordSpawnCwdWriteProof(cc.ConvID, args.CwdWriteProof)
	s.w.RecordSpawnDirWriteProof(cc.ConvID, args.DirWriteProof)
	s.w.RecordSpawnGitWorktreeWriteDirs(cc.ConvID, args.GitWorktreeWriteDirs)
	s.w.RecordSpawnCodexGitCommonDir(cc.ConvID, args.CodexGitCommonDir)
	s.w.RecordSpawnCodexGitCommonDirPinned(cc.ConvID, args.CodexGitCommonDirPinned)
	s.w.RecordSpawnName(cc.ConvID, args.Name)
	s.w.RecordSpawnInitialPrompt(cc.ConvID, args.InitialPrompt)
	s.w.RecordSpawnRouteHelper(cc.ConvID, RouteHelperLaunch{
		AgentID: args.RouteHelperAgentID, ConvID: args.RouteHelperConvID,
		LaunchGeneration: args.RouteHelperLaunchGeneration, Credential: args.RouteHelperCredential,
		GroupIDs: args.RouteHelperGroupIDs,
	})
	// Use cc.Cwd (post-default-substitution) so the SessionRow agrees
	// with the .jsonl's actual on-disk location. Otherwise an empty
	// body.Cwd leaves the row with cwd="" and downstream cwd lookups
	// can't derive the project dir.
	//
	// SkipSpawnRow models a forked `tclaude session new` whose SessionRow write
	// lags past the daemon's conv-id poll: the pane (CCSim + .jsonl + tmux
	// registration) still exists, but the row the daemon polls for never lands
	// in time. The pane is still registered so it behaves like a real
	// slow-to-record launch, not a dead one.
	if !s.w.SkipSpawnRow {
		harnessBuiltinMode := launchHarnessBuiltinMode(args.Harness, args.Sandbox, args.SandboxImplementation)
		launchOSSandbox := resolveLaunchOSSandbox(
			args.Harness, harnessBuiltinMode, args.SandboxChosenBy, cc.Cwd, args.SandboxImplementation)
		if err := saveSessionWithResumeProvenance(&db.SessionRow{
			ID:                       label,
			TmuxSession:              label,
			ConvID:                   cc.ConvID,
			Cwd:                      cc.Cwd,
			Status:                   "running",
			Harness:                  args.Harness,
			HarnessBuiltinMode:       harnessBuiltinMode,
			SandboxImplementation:    args.SandboxImplementation,
			HarnessBuiltinModeSource: args.SandboxChosenBy,
			OSSandboxState:           launchOSSandbox.State,
			OSSandboxSource:          launchOSSandbox.Source,
			OSSandboxUnverified:      launchOSSandbox.Unverified,
			EffectiveSandbox:         args.EffectiveSandbox,
			ApprovalPolicy:           args.Approval,
			ApprovalAutoReview:       args.AutoReview,
			// Mirror production's session/new.go, which records the resolved
			// ask-timeout on the row so a relaunch (resume/clone/reincarnate) can
			// preserve it (schema v97). "" for a Codex/omitted spawn.
			AskUserQuestionTimeout: args.AskUserQuestionTimeout,
		}); err != nil {
			return err
		}
		if err := recordLaunchPosture(label, args); err != nil {
			return err
		}
	}
	// SpawnPaneDiesAtLaunch is the inverse case: the row (above) landed, but the
	// harness exited on startup, so only a retained dead pane survives. Production
	// writes the row before it creates the tmux session, so this ordering is
	// faithful — the row exists and, on the launch-enrollment path, already
	// carries the preset conv-id, while nothing is actually running.
	if s.w.SpawnPaneDiesAtLaunch {
		cc.Shutdown()
		s.w.Tmux.MarkAlive(label)
		if s.w.SpawnPaneDeathOutput != "" {
			s.w.Tmux.SetDeadPaneOutput(label, s.w.SpawnPaneDeathOutput)
		}
		code := 1
		if reads := s.w.SpawnPaneStatusSettlesAfterReads; reads > 0 {
			// Retain the corpse the way tmux first exposes one: dead pane, no
			// status yet. The reap lands on a later read.
			s.w.Tmux.MarkPaneDeadPendingReap(label, &code, "", reads)
			return nil
		}
		s.w.Tmux.MarkPaneDead(label, &code, "")
		return nil
	}
	if held := s.w.SpawnPaneHeld; held != nil {
		s.w.CCs.Set(label, cc)
		go func() {
			<-held
			s.w.Tmux.Register(label, cc.Cwd, cc)
		}()
		return nil
	}
	s.w.Tmux.Register(label, cc.Cwd, cc)
	s.w.CCs.Set(label, cc)
	return nil
}

// SpawnResume re-attaches the matching sim by harness. A Codex conv
// relaunches its CodexSim (located by conv-id, or hydrated from the
// on-disk rollout); everything else re-attaches a CCSim exactly as before.
func (s *simSpawner) SpawnResume(args clcommon.SpawnArgs) error {
	if err := CheckSpawnDirProofMarker(args); err != nil {
		return err
	}
	if args.Harness == codexHarnessName {
		return s.spawnResumeCodex(args)
	}
	if args.Harness == CopilotHarnessName {
		return s.spawnResumeCopilot(args)
	}
	if args.Harness == geminiHarnessName {
		return s.spawnResumeGemini(args)
	}
	if args.Harness == piHarnessName {
		return s.spawnResumePi(args)
	}
	convID := args.ConvID
	cc := s.w.CCs.GetByConvID(convID)
	if cc == nil {
		cc = HydrateCCSim(s.t, s.w.HomeDir, convID, args.Cwd)
		s.w.CCs.SetByConvID(cc)
	}
	cc.SetInputUnreadyForEnters(s.w.SpawnInputUnreadyEnters)
	s.w.Tmux.endExitedPanes(cc)
	if err := cc.Start(); err != nil {
		return err
	}
	// Launch-arg rename + first turn, same as SpawnNew: `claude --resume <id>
	// --name <n> '<prompt>'` writes a custom-title turn and submits the
	// positional as a turn on the RESUMED conversation, with no tmux send-keys.
	// This is the clone-copy path's enrollment (TCL-732) — the clone forks its
	// source's jsonl, so its name and handoff have to ride the resume argv.
	// Empty on the legacy / human resume path.
	if args.Name != "" {
		if err := cc.WriteCustomTitle(args.Name); err != nil {
			return err
		}
	}
	if args.InitialPrompt != "" {
		if err := cc.WriteUserTurn(args.InitialPrompt); err != nil {
			return err
		}
	}
	// Same observability as SpawnNew: capture the effort, model and sandbox
	// the resume path threaded through, keyed by the conv-id, so flow tests
	// can assert inheritance on resume / clone-copy paths. RemoteControl rides
	// here too so a JOH-261 flow test can assert the relaunch re-armed (or, for
	// an unarmed source / Codex, did not carry) --remote-control.
	s.w.RecordSpawnEffort(convID, args.Effort)
	s.w.RecordSpawnModel(convID, args.Model)
	s.w.RecordSpawnSandbox(convID, args.Sandbox)
	s.w.RecordSpawnSandboxPolicy(convID, args.EffectiveSandbox)
	s.w.RecordSpawnAskTimeout(convID, args.AskUserQuestionTimeout)
	s.w.RecordSpawnApproval(convID, args.Approval)
	s.w.RecordSpawnAutoReview(convID, args.AutoReview)
	s.w.RecordSpawnRemoteControl(convID, args.RemoteControl)
	s.w.RecordSpawnAutoMemory(convID, args.AutoMemory)
	s.w.RecordSpawnPeerMessaging(convID, args.PeerMessaging)
	s.w.RecordSpawnContextFeatures(convID, args.ContextFeatures)
	s.w.RecordSpawnAutoCompactWindow(convID, args.AutoCompactWindow)
	s.w.RecordSpawnCopilotAPI(convID, args.CopilotAPI)
	s.w.RecordSpawnSandboxImplementation(convID, args.SandboxImplementation)
	s.w.RecordSpawnCwdWriteProof(convID, args.CwdWriteProof)
	s.w.RecordSpawnDirWriteProof(convID, args.DirWriteProof)
	s.w.RecordSpawnGitWorktreeWriteDirs(convID, args.GitWorktreeWriteDirs)
	s.w.RecordSpawnCodexGitCommonDir(convID, args.CodexGitCommonDir)
	s.w.RecordSpawnCodexGitCommonDirPinned(convID, args.CodexGitCommonDirPinned)
	s.w.RecordSpawnName(convID, args.Name)
	s.w.RecordSpawnInitialPrompt(convID, args.InitialPrompt)
	s.w.RecordSpawnRouteHelper(convID, RouteHelperLaunch{
		AgentID: args.RouteHelperAgentID, ConvID: args.RouteHelperConvID,
		LaunchGeneration: args.RouteHelperLaunchGeneration, Credential: args.RouteHelperCredential,
		GroupIDs: args.RouteHelperGroupIDs,
	})
	label := args.Label
	if label == "" {
		label = generateResumeLabel()
	}
	// Resume mints a fresh session row / TCLAUDE_SESSION_ID; track it.
	cc.SessionID = label
	harnessBuiltinMode := launchHarnessBuiltinMode(args.Harness, args.Sandbox, args.SandboxImplementation)
	launchOSSandbox := resolveLaunchOSSandbox(
		args.Harness, harnessBuiltinMode, args.SandboxChosenBy, cc.Cwd, args.SandboxImplementation)
	if err := saveSessionWithResumeProvenance(&db.SessionRow{
		ID:                       label,
		TmuxSession:              label,
		ConvID:                   convID,
		Cwd:                      cc.Cwd,
		Status:                   "running",
		Harness:                  args.Harness,
		HarnessBuiltinMode:       harnessBuiltinMode,
		SandboxImplementation:    args.SandboxImplementation,
		HarnessBuiltinModeSource: args.SandboxChosenBy,
		OSSandboxState:           launchOSSandbox.State,
		OSSandboxSource:          launchOSSandbox.Source,
		OSSandboxUnverified:      launchOSSandbox.Unverified,
		EffectiveSandbox:         args.EffectiveSandbox,
		ApprovalPolicy:           args.Approval,
		ApprovalAutoReview:       args.AutoReview,
		// The resume mints a fresh row; carry the preserved ask-timeout onto it so
		// a subsequent relaunch keeps it too (production session/new.go does this).
		AskUserQuestionTimeout: args.AskUserQuestionTimeout,
	}); err != nil {
		return err
	}
	if err := recordLaunchPosture(label, args); err != nil {
		return err
	}
	// Match SpawnNew's dead-at-launch model: the resume row and launch-arg
	// transcript landed, but the harness exited before a pane survived. This
	// catches callers that mistake durable metadata for liveness.
	if s.w.SpawnPaneDiesAtLaunch {
		cc.Shutdown()
		return nil
	}
	s.w.Tmux.Register(label, cc.Cwd, cc)
	s.w.CCs.Set(label, cc)
	return nil
}

// checkOpenCodeManagedLaunch refuses an OpenCode launch the way the real
// `tclaude session new` does: OpenCode attaches only to an agentd-managed
// server, and a preset conversation id must be the ses_ id that server
// minted. Without it a launch path that skips the managed-server start (the
// tcl-yt3lyh reincarnate bug) would pass every flow test.
func checkOpenCodeManagedLaunch(args clcommon.SpawnArgs) error {
	if args.Harness != harness.OpenCodeName {
		return nil
	}
	if args.OpenCodeServerURL == "" || args.OpenCodeServerPassword == "" {
		return fmt.Errorf("OpenCode requires an authenticated agentd-managed server; launch it through `tclaude agent spawn`")
	}
	if args.SessionID != "" && !strings.HasPrefix(args.SessionID, "ses_") {
		return fmt.Errorf("--session-id for OpenCode is an internal agentd-minted ses_ id")
	}
	return nil
}

func CheckSpawnDirProofMarker(args clcommon.SpawnArgs) error {
	proof := args.CwdWriteProof
	if proof == "" {
		proof = args.DirWriteProof
	}
	if proof == "" {
		// As session new does: Git grants of a daemon launch need the proof.
		if len(args.GitWorktreeWriteDirs) > 0 || args.CodexGitCommonDir != "" {
			return fmt.Errorf("internal Git write grants require a daemon write proof")
		}
		return nil
	}
	check := func(dir string) error {
		marker := filepath.Join(dir, clcommon.SpawnDirWriteProofPrefix+proof)
		info, err := os.Lstat(marker)
		if err != nil {
			return fmt.Errorf("spawn dir proof marker in %s: %w", dir, err)
		}
		if !info.Mode().IsRegular() || info.Size() != 0 {
			return fmt.Errorf("spawn dir proof marker in %s is not an empty regular file", dir)
		}
		return nil
	}
	if args.CwdWriteProof != "" {
		if err := check(args.Cwd); err != nil {
			return err
		}
	}
	for _, dir := range args.GitWorktreeWriteDirs {
		if err := check(dir); err != nil {
			return err
		}
	}
	return nil
}

// codexHarnessName is the harness tag the production spawn path threads
// through for a Codex agent (matches harness.CodexName). Kept as a local
// literal so testharness stays free of a harness-package import, the same
// decoupling the package keeps from agentd.
const codexHarnessName = "codex"

// spawnNewCodex is SpawnNew's `--harness codex` branch: it builds a
// CodexSim (owns a date-indexed rollout .jsonl, implements PaneSim), writes
// the harness="codex" SessionRow the production hook callback would have
// written, registers in TmuxSim, and stashes the sim in World.Codexes.
func (s *simSpawner) spawnNewCodex(args clcommon.SpawnArgs) error {
	label := args.Label
	cx := NewCodexSim(s.t, s.w.HomeDir, args.Cwd)
	if err := cx.Start(); err != nil {
		return err
	}
	// Model Codex's own session-start behaviour: a real `codex` process
	// creates this session's `threads` row at startup (cwd/model stamped,
	// no first message or rename yet). Seeding it here means the out-of-band
	// rename the lifecycle path performs — ConvStore.SetTitle UPDATEs
	// threads.title — has a row to land on, so a spawned/reincarnated Codex
	// pane's rename persists end-to-end instead of warning "no threads row".
	// Title/FirstUserMessage start empty so codexIsRename reads "not yet
	// renamed" until the lifecycle rename writes a real title.
	if err := cx.WriteThreadRow(CodexThreadSeed{
		Cwd:       cx.Cwd,
		Model:     args.Model,
		CreatedAt: cx.CreatedUnix(),
		UpdatedAt: cx.CreatedUnix(),
	}); err != nil {
		return err
	}
	// Mirror the CCSim path's observability: capture the effort/model/sandbox
	// the spawn threaded, keyed by the new conv-id.
	s.w.RecordSpawnEffort(cx.ConvID, args.Effort)
	s.w.RecordSpawnModel(cx.ConvID, args.Model)
	s.w.RecordSpawnSandbox(cx.ConvID, args.Sandbox)
	s.w.RecordSpawnSandboxPolicy(cx.ConvID, args.EffectiveSandbox)
	s.w.RecordSpawnAskTimeout(cx.ConvID, args.AskUserQuestionTimeout)
	s.w.RecordSpawnApproval(cx.ConvID, args.Approval)
	s.w.RecordSpawnAutoReview(cx.ConvID, args.AutoReview)
	s.w.RecordSpawnTrustDir(cx.ConvID, args.TrustDir)
	s.w.RecordSpawnRemoteControl(cx.ConvID, args.RemoteControl)
	s.w.RecordSpawnAutoMemory(cx.ConvID, args.AutoMemory)
	s.w.RecordSpawnPeerMessaging(cx.ConvID, args.PeerMessaging)
	s.w.RecordSpawnContextFeatures(cx.ConvID, args.ContextFeatures)
	s.w.RecordSpawnAutoCompactWindow(cx.ConvID, args.AutoCompactWindow)
	s.w.RecordSpawnCopilotAPI(cx.ConvID, args.CopilotAPI)
	s.w.RecordSpawnSandboxImplementation(cx.ConvID, args.SandboxImplementation)
	s.w.RecordSpawnCwdWriteProof(cx.ConvID, args.CwdWriteProof)
	s.w.RecordSpawnDirWriteProof(cx.ConvID, args.DirWriteProof)
	s.w.RecordSpawnGitWorktreeWriteDirs(cx.ConvID, args.GitWorktreeWriteDirs)
	s.w.RecordSpawnCodexGitCommonDir(cx.ConvID, args.CodexGitCommonDir)
	s.w.RecordSpawnCodexGitCommonDirPinned(cx.ConvID, args.CodexGitCommonDirPinned)
	s.w.RecordSpawnRouteHelper(cx.ConvID, RouteHelperLaunch{
		AgentID: args.RouteHelperAgentID, ConvID: args.RouteHelperConvID,
		LaunchGeneration: args.RouteHelperLaunchGeneration, Credential: args.RouteHelperCredential,
		GroupIDs: args.RouteHelperGroupIDs,
	})
	// A daemon-spawned Codex pane carries a positional first-turn seed (its
	// conv-id seed, which now also delivers the [system: ...] welcome). Capture
	// it keyed by conv-id so a flow test can assert what the launch prompt
	// delivered — the Codex analogue of the CCSim path's RecordSpawnInitialPrompt.
	s.w.RecordSpawnInitialPrompt(cx.ConvID, args.InitialPrompt)
	harnessBuiltinMode := launchHarnessBuiltinMode(codexHarnessName, args.Sandbox, args.SandboxImplementation)
	launchOSSandbox := resolveLaunchOSSandbox(
		codexHarnessName, harnessBuiltinMode, args.SandboxChosenBy, cx.Cwd, args.SandboxImplementation)
	if err := saveSessionWithResumeProvenance(&db.SessionRow{
		ID:                 label,
		TmuxSession:        label,
		ConvID:             cx.ConvID,
		Cwd:                cx.Cwd,
		Status:             "running",
		ApprovalPolicy:     args.Approval,
		ApprovalAutoReview: args.AutoReview,
		// "" for Codex (ask-timeout is Claude-only), but written uniformly to
		// mirror production's row-write across harnesses.
		AskUserQuestionTimeout: args.AskUserQuestionTimeout,
		// The tag the whole soft-stop / resume / identity path keys on:
		// harnessForConv resolves this to the Codex harness so a stop
		// injects `/quit`, and resume relaunches `--harness codex`.
		Harness: codexHarnessName,
		// Recorded for the same reason the Claude branch records it: production's
		// `session new` persists the mode the implementation launches under, and a
		// Codex row that carried no mode at all left the sandbox-lineage guard
		// reading "unknown" for a launch that always has one (TCL-989).
		HarnessBuiltinMode:    harnessBuiltinMode,
		SandboxImplementation: args.SandboxImplementation,
		OSSandboxState:        launchOSSandbox.State,
		OSSandboxSource:       launchOSSandbox.Source,
		OSSandboxUnverified:   launchOSSandbox.Unverified,
		EffectiveSandbox:      args.EffectiveSandbox,
	}); err != nil {
		return err
	}
	if err := recordLaunchPosture(label, args); err != nil {
		return err
	}
	s.w.Tmux.Register(label, cx.Cwd, cx)
	s.w.Codexes.Set(label, cx)
	return nil
}

// spawnResumeCodex is SpawnResume's `--harness codex` branch: it re-attaches
// the existing CodexSim (or hydrates one from the on-disk rollout) under a
// fresh resume label, mirroring `codex resume <id>` reopening the rollout.
func (s *simSpawner) spawnResumeCodex(args clcommon.SpawnArgs) error {
	convID := args.ConvID
	cx := s.w.Codexes.GetByConvID(convID)
	if cx == nil {
		cx = HydrateCodexSim(s.t, s.w.HomeDir, convID, args.Cwd)
		s.w.Codexes.SetByConvID(cx)
	}
	s.w.Tmux.endExitedPanes(cx)
	if err := cx.Start(); err != nil {
		return err
	}
	s.w.RecordSpawnEffort(convID, args.Effort)
	s.w.RecordSpawnModel(convID, args.Model)
	s.w.RecordSpawnSandbox(convID, args.Sandbox)
	s.w.RecordSpawnSandboxPolicy(convID, args.EffectiveSandbox)
	s.w.RecordSpawnAskTimeout(convID, args.AskUserQuestionTimeout)
	s.w.RecordSpawnApproval(convID, args.Approval)
	s.w.RecordSpawnAutoReview(convID, args.AutoReview)
	// Always false for Codex (no built-in Remote Access), but recorded so a
	// flow test can positively assert a Codex relaunch never carries it (JOH-261).
	s.w.RecordSpawnRemoteControl(convID, args.RemoteControl)
	s.w.RecordSpawnAutoMemory(convID, args.AutoMemory)
	s.w.RecordSpawnPeerMessaging(convID, args.PeerMessaging)
	s.w.RecordSpawnContextFeatures(convID, args.ContextFeatures)
	s.w.RecordSpawnAutoCompactWindow(convID, args.AutoCompactWindow)
	s.w.RecordSpawnCopilotAPI(convID, args.CopilotAPI)
	s.w.RecordSpawnSandboxImplementation(convID, args.SandboxImplementation)
	s.w.RecordSpawnCwdWriteProof(convID, args.CwdWriteProof)
	s.w.RecordSpawnDirWriteProof(convID, args.DirWriteProof)
	s.w.RecordSpawnGitWorktreeWriteDirs(convID, args.GitWorktreeWriteDirs)
	s.w.RecordSpawnCodexGitCommonDir(convID, args.CodexGitCommonDir)
	s.w.RecordSpawnCodexGitCommonDirPinned(convID, args.CodexGitCommonDirPinned)
	label := args.Label
	if label == "" {
		label = generateResumeLabel()
	}
	harnessBuiltinMode := launchHarnessBuiltinMode(codexHarnessName, args.Sandbox, args.SandboxImplementation)
	launchOSSandbox := resolveLaunchOSSandbox(
		codexHarnessName, harnessBuiltinMode, args.SandboxChosenBy, cx.Cwd, args.SandboxImplementation)
	if err := saveSessionWithResumeProvenance(&db.SessionRow{
		ID:                     label,
		TmuxSession:            label,
		ConvID:                 convID,
		Cwd:                    cx.Cwd,
		Status:                 "running",
		AskUserQuestionTimeout: args.AskUserQuestionTimeout,
		Harness:                codexHarnessName,
		HarnessBuiltinMode:     harnessBuiltinMode,
		SandboxImplementation:  args.SandboxImplementation,
		OSSandboxState:         launchOSSandbox.State,
		OSSandboxSource:        launchOSSandbox.Source,
		OSSandboxUnverified:    launchOSSandbox.Unverified,
		EffectiveSandbox:       args.EffectiveSandbox,
		ApprovalPolicy:         args.Approval,
		ApprovalAutoReview:     args.AutoReview,
	}); err != nil {
		return err
	}
	s.w.Tmux.Register(label, cx.Cwd, cx)
	s.w.Codexes.Set(label, cx)
	return nil
}

// AsHuman returns a Flow scoped to the human peer (no claude
// ancestor). All requirePermission gates pass.
func (f *Flow) AsHuman() *Flow {
	cp := *f
	cp.currPeer = f.humanWrap
	cp.currAgentConv = ""
	return &cp
}

// AsAgent returns a Flow scoped to a specific agent conv-id.
// requirePermission resolves through the agent's grants.
func (f *Flow) AsAgent(convID string) *Flow {
	cp := *f
	cp.currPeer = func(r *http.Request) *http.Request {
		return f.agentWrap(r, convID)
	}
	cp.currAgentConv = convID
	return &cp
}

// ensureAgentSpawnLaunchFixture gives generic AsAgent(...).Spawn* flow tests a
// known maximally-authorized launch row. Tests exercising lineage install a
// narrower row themselves; production never has this fixture shortcut.
func (f *Flow) ensureAgentSpawnLaunchFixture() {
	if f.currAgentConv == "" {
		return
	}
	row, err := db.FindSessionByConvID(f.currAgentConv)
	if err != nil {
		f.T.Fatalf("agent spawn launch fixture lookup: %v", err)
	}
	if row != nil {
		return
	}
	if err := saveSessionWithResumeProvenance(&db.SessionRow{
		ID: "spawn-fixture-" + f.currAgentConv, ConvID: f.currAgentConv,
		Cwd: f.World.HomeDir, Status: "running", Harness: harness.DefaultName,
		HarnessBuiltinMode: harness.ClaudeSandboxOff, ApprovalPolicy: "bypassPermissions",
	}); err != nil {
		f.T.Fatalf("agent spawn launch fixture: %v", err)
	}
}

// -- Given (state setup) --

// HaveGroup creates an active agent group and returns its row.
func (f *Flow) HaveGroup(name string) *db.AgentGroup {
	f.T.Helper()
	if _, err := db.CreateAgentGroup(name, ""); err != nil {
		f.T.Fatalf("HaveGroup(%q): %v", name, err)
	}
	g, err := db.GetAgentGroupByName(name)
	if err != nil || g == nil {
		f.T.Fatalf("HaveGroup(%q) re-fetch: %v row=%v", name, err, g)
	}
	return g
}

// HaveMember inserts a (group, conv) row. Group must exist first.
// A member has no per-group name — an agent's single name is its
// conversation title.
func (f *Flow) HaveMember(group, convID string) {
	f.T.Helper()
	f.HaveMemberWithRole(group, convID, "")
}

// HaveMemberWithRole inserts a (group, conv) row carrying a role —
// used by tests that exercise role-filtered multicast.
func (f *Flow) HaveMemberWithRole(group, convID, role string) {
	f.T.Helper()
	g, err := db.GetAgentGroupByName(group)
	if err != nil || g == nil {
		f.T.Fatalf("HaveMemberWithRole: group %q not found", group)
	}
	if err := db.AddAgentGroupMember(&db.AgentGroupMember{
		GroupID: g.ID, ConvID: convID, Role: role,
	}); err != nil {
		f.T.Fatalf("HaveMemberWithRole: %v", err)
	}
}

// HaveEnrolledAgent marks convID as an active agent — it mints the actor
// (agents + agent_conversations) the way the production catch-all does. Use
// it for an UNGROUPED agent in a test; a grouped conv auto-registers via
// HaveMember (AddAgentGroupMember calls EnsureAgentForConv).
func (f *Flow) HaveEnrolledAgent(convID string) {
	f.T.Helper()
	if _, _, err := db.EnsureAgentForConv(convID, "test"); err != nil {
		f.T.Fatalf("HaveEnrolledAgent(%q): %v", convID, err)
	}
}

// HaveRetiredAgent registers convID as an agent and then retires it the way
// production does — unjoining every group membership before flipping the
// actor's retire bit — leaving a retired actor with no group ties. Mirroring
// the real retire path (retireAgentConv unjoins all groups, then RetireAgent)
// matters: a retired ex-member must drop out of the live membership
// (ListAgentGroupMembers), so a test that retires a current member
// exercises the same "membership row is gone" state the dashboard's
// retired-aware nesting has to reconstruct from message history.
func (f *Flow) HaveRetiredAgent(convID string) {
	f.T.Helper()
	if _, _, err := db.EnsureAgentForConv(convID, "test"); err != nil {
		f.T.Fatalf("HaveRetiredAgent register(%q): %v", convID, err)
	}
	if _, err := db.RemoveAllAgentGroupMembershipsForConv(convID); err != nil {
		f.T.Fatalf("HaveRetiredAgent unjoin(%q): %v", convID, err)
	}
	if _, err := db.RetireAgent(convID, "test", "test retire"); err != nil {
		f.T.Fatalf("HaveRetiredAgent retire(%q): %v", convID, err)
	}
}

// HavePendingName records convID's actor's spawn-time display name — the
// agents.pending_name fallback agentwire.FreshTitle reads before a real custom
// title lands. The conv must already be an agent (HaveMember /
// HaveEnrolledAgent register the actor first).
func (f *Flow) HavePendingName(convID, name string) {
	f.T.Helper()
	agentID, err := db.AgentIDForConv(convID)
	if err != nil || agentID == "" {
		f.T.Fatalf("HavePendingName(%q): conv has no actor (register it first): %v", convID, err)
	}
	if err := db.SetAgentPendingName(agentID, name); err != nil {
		f.T.Fatalf("HavePendingName(%q): %v", convID, err)
	}
}

// HaveConvWithTitle drops a conv_index row carrying customTitle so
// downstream lookups (the archive-name scan, FreshConvRow) resolve.
func (f *Flow) HaveConvWithTitle(convID, customTitle string) {
	f.T.Helper()
	if err := db.UpsertConvIndex(&db.ConvIndexRow{
		ConvID:      convID,
		CustomTitle: customTitle,
		IndexedAt:   time.Now(),
	}); err != nil {
		f.T.Fatalf("HaveConvWithTitle: %v", err)
	}
}

// HaveConvWithPrompt drops a conv_index row carrying only a first
// prompt — a "plain conversation" that was never /rename'd and has no
// summary. The firstPrompt is stored verbatim, exactly as Claude Code's
// .jsonl scan records it (inline system tags, newlines and all), so a
// listing surface's title-cleaning path is genuinely exercised.
func (f *Flow) HaveConvWithPrompt(convID, firstPrompt string) {
	f.T.Helper()
	if err := db.UpsertConvIndex(&db.ConvIndexRow{
		ConvID:      convID,
		FirstPrompt: firstPrompt,
		IndexedAt:   time.Now(),
	}); err != nil {
		f.T.Fatalf("HaveConvWithPrompt: %v", err)
	}
}

// TestCwd returns the sandbox-portable stand-in for a literal "/tmp/<name>"
// working directory: an absolute path under the World's per-test HOME with the
// readable leaf preserved (".../cwd/clon"), so pane labels and dashboards stay
// legible while the path itself is creatable by a sandboxed test user whose
// /tmp is read-only. The same name always yields the same path within a World,
// so sessions meant to share a cwd keep sharing it. The directory is NOT
// created here — HaveAliveSession materializes it for live panes, and tests
// that model a missing directory can keep it absent.
func (f *Flow) TestCwd(name string) string {
	return filepath.Join(f.World.HomeDir, "cwd", name)
}

// HaveAliveSession sets up a live agent at convID: builds a real
// CCSim (so its .jsonl exists and accepts /exit / /rename), writes
// the SessionRow so isConvOnline / pickAliveSession find it, and
// registers in TmuxSim. Used to precede Reincarnate / Delete / Clone
// tests that require a live pane on the target.
func (f *Flow) HaveAliveSession(convID, label, tmuxSession, cwd string) {
	f.T.Helper()
	f.HaveAliveSessionOnBranch(convID, label, tmuxSession, cwd, "")
}

// HaveAliveSessionOnBranch is HaveAliveSession plus a git branch: the
// CCSim stamps `branch` into a user turn's gitBranch field (exactly as
// real Claude Code stamps every turn), so a conv_index scan resolves
// the agent's worktree/branch the way production does. An empty branch
// behaves identically to HaveAliveSession (no extra turn written).
// Used by surfaces that render an agent's branch — `agent ls`,
// `agent groups members`, and the dashboard.
func (f *Flow) HaveAliveSessionOnBranch(convID, label, tmuxSession, cwd, branch string) {
	f.T.Helper()
	// A live pane necessarily has an existing cwd. Most flow tests pass a
	// TestCwd path, so materialize it when the test user can; a deliberately
	// unwritable absolute path stays a best-effort simulation.
	f.materializeTestCwd(cwd)
	cc := NewCCSimWithID(f.T, f.World.HomeDir, convID, cwd)
	cc.GitBranch = branch
	// The session row's ID is the agent's TCLAUDE_SESSION_ID — the
	// stable key the hook callback tracks conv-id rotations against.
	cc.SessionID = label
	if err := cc.Start(); err != nil {
		f.T.Fatalf("HaveAliveSessionOnBranch: cc.Start: %v", err)
	}
	if branch != "" {
		// The initial summary turn carries no gitBranch; write one
		// branch-bearing user turn so a conv_index scan has something
		// to read the branch off of.
		if err := cc.WriteUserTurn("working on " + branch); err != nil {
			f.T.Fatalf("HaveAliveSessionOnBranch: WriteUserTurn: %v", err)
		}
	}
	if err := saveSessionWithResumeProvenance(&db.SessionRow{
		ID:             label,
		TmuxSession:    tmuxSession,
		ConvID:         convID,
		Cwd:            cwd,
		Status:         "running",
		ApprovalPolicy: "bypassPermissions",
	}); err != nil {
		f.T.Fatalf("HaveAliveSessionOnBranch: %v", err)
	}
	f.World.Tmux.Register(tmuxSession, cwd, cc)
	f.World.CCs.Set(label, cc)
}

// HaveAliveCodexSession is the Codex analog of HaveAliveSession: it stands
// up a live Codex-tagged session DETERMINISTICALLY — a CodexSim with a real
// rollout, an alive tmux registration, and a harness="codex" SessionRow —
// WITHOUT the async spawn post-init (no background /rename to race). Use it
// when a lifecycle test needs a Codex agent whose state is fully settled
// before the test acts (rename, reincarnate, compact). Returns the sim so
// the test can seed its threads state row (WriteThreadRow) or read back a
// rename (ThreadTitle).
func (f *Flow) HaveAliveCodexSession(convID, label, tmuxSession, cwd string) *CodexSim {
	f.T.Helper()
	f.materializeTestCwd(cwd)
	cx := NewCodexSimWithID(f.T, f.World.HomeDir, convID, cwd)
	if err := cx.Start(); err != nil {
		f.T.Fatalf("HaveAliveCodexSession: cx.Start: %v", err)
	}
	if err := saveSessionWithResumeProvenance(&db.SessionRow{
		ID:             label,
		TmuxSession:    tmuxSession,
		ConvID:         convID,
		Cwd:            cwd,
		Status:         "running",
		Harness:        codexHarnessName,
		ApprovalPolicy: harness.ApprovalNever,
	}); err != nil {
		f.T.Fatalf("HaveAliveCodexSession: %v", err)
	}
	f.World.Tmux.Register(tmuxSession, cwd, cx)
	f.World.Codexes.Set(label, cx)
	return cx
}

func (f *Flow) materializeTestCwd(cwd string) {
	f.T.Helper()
	if _, err := os.Stat(cwd); err == nil {
		return
	} else if !os.IsNotExist(err) {
		return
	}
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		return // some tests deliberately model an inaccessible absolute path
	}
	// Non-recursive on purpose: if another test/process placed anything in this
	// shared absolute path after we created it, leave the directory behind
	// rather than deleting data we do not own.
	f.T.Cleanup(func() { _ = os.Remove(cwd) })
}

// MarkOffline flips a tmux session off (handler side believes it's
// down). Useful between an action that left the conv online and an
// action that requires it offline (resume).
func (f *Flow) MarkOffline(tmuxSession string) {
	defer db.NotifyStatusChanged()
	f.World.Tmux.MarkOffline(tmuxSession)
}

// SetSessionStatus overwrites the live status column on convID's session
// row(s) — the field the hook callback normally owns. It puts an otherwise
// alive agent into a specific state (e.g. session.StatusAwaitingInput /
// StatusAwaitingPermission) that a status-gated path keys on, without
// standing up the hook pipeline. The tmux session stays registered and
// alive; only the persisted status changes. Fatals if no session row exists
// for convID (call after HaveAliveSession).
func (f *Flow) SetSessionStatus(convID, status string) {
	f.T.Helper()
	rows, err := db.FindSessionsByConvID(convID)
	if err != nil {
		f.T.Fatalf("SetSessionStatus: %v", err)
	}
	if len(rows) == 0 {
		f.T.Fatalf("SetSessionStatus: no session row for %s", convID)
	}
	for _, r := range rows {
		r.Status = status
		if err := db.SaveSession(r); err != nil {
			f.T.Fatalf("SetSessionStatus: save: %v", err)
		}
	}
}

// -- When (actions) --

// SpawnResp parses POST /v1/groups/{name}/spawn.
type SpawnResp struct {
	Group       string `json:"group"`
	AgentID     string `json:"agent_id"`
	ConvID      string `json:"conv_id"`
	Label       string `json:"label"`
	TmuxSession string `json:"tmux_session"`
	// FocusMode / FocusWS mirror spawnOutcome.FocusMode: "" when
	// auto-focus wasn't requested, "native" when a real terminal window
	// opened, "browser" (with FocusWS populated) when the daemon
	// couldn't pop one and the caller should fall back to the
	// in-browser terminal instead.
	FocusMode string `json:"focus_mode,omitempty"`
	FocusWS   string `json:"focus_ws,omitempty"`
	Code      int    `json:"-"`
	Raw       []byte `json:"-"`
}

// TmuxTarget is the pane address used by injectTextAndSubmit.
func (s SpawnResp) TmuxTarget() string { return s.TmuxSession + ":0.0" }

// Spawn drives POST /v1/groups/{group}/spawn with the agent name (the
// title injected via /rename on the new pane). Mocks must already be
// installed (DefaultMocks assigned to clcommon.Default and
// agentd.Spawn — see flowtest.NewFlow).
func (f *Flow) Spawn(group, name string) SpawnResp {
	f.T.Helper()
	f.ensureAgentSpawnLaunchFixture()
	rec := f.do(http.MethodPost,
		"/v1/groups/"+group+"/spawn",
		map[string]any{"name": name})
	var resp SpawnResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		f.T.Fatalf("Spawn(%q,%q): status=%d body=%s", group, name, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.T.Fatalf("Spawn decode: %v body=%s", err, rec.Body.String())
	}
	if resp.ConvID == "" || resp.TmuxSession == "" {
		f.T.Fatalf("Spawn missing conv_id/tmux_session: %s", rec.Body.String())
	}
	return resp
}

// SpawnHarness drives POST /v1/groups/{group}/spawn for a specific
// harness (e.g. "codex"). It is Spawn plus a `harness` field in the body,
// so the daemon resolves the spawn against that harness's registry and the
// simSpawner builds the matching pane sim. Like Spawn it fatals on a
// non-200 so a spawn-path regression surfaces at the call site.
func (f *Flow) SpawnHarness(group, name, harness string) SpawnResp {
	f.T.Helper()
	f.ensureAgentSpawnLaunchFixture()
	rec := f.do(http.MethodPost,
		"/v1/groups/"+group+"/spawn",
		map[string]any{"name": name, "harness": harness})
	var resp SpawnResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		f.T.Fatalf("SpawnHarness(%q,%q,%q): status=%d body=%s", group, name, harness, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.T.Fatalf("SpawnHarness decode: %v body=%s", err, rec.Body.String())
	}
	if resp.ConvID == "" || resp.TmuxSession == "" {
		f.T.Fatalf("SpawnHarness missing conv_id/tmux_session: %s", rec.Body.String())
	}
	return resp
}

// SpawnWith drives POST /v1/groups/{group}/spawn with an arbitrary
// JSON body and returns the parsed outcome WITHOUT fatal-on-error — so
// tests can exercise the failure paths (bad cwd, missing group, …).
// On 2xx the ConvID / TmuxSession fields are populated; on error the
// Code + Raw fields carry the daemon's response for assertion.
func (f *Flow) SpawnWith(group string, body map[string]any) SpawnResp {
	f.T.Helper()
	f.ensureAgentSpawnLaunchFixture()
	rec := f.do(http.MethodPost, "/v1/groups/"+group+"/spawn", body)
	var resp SpawnResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp
}

// ResumeResp parses POST /v1/agent/{conv}/resume.
type ResumeResp struct {
	ConvID   string   `json:"conv_id"`
	Action   string   `json:"action"`
	Detail   string   `json:"detail,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Changes  []string `json:"changes,omitempty"`
	Code     int      `json:"-"`
	Raw      []byte   `json:"-"`
}

// Resume drives POST /v1/agent/{conv}/resume.
func (f *Flow) Resume(convID string) ResumeResp {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+convID+"/resume", nil)
	var resp ResumeResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		f.T.Fatalf("Resume(%q): status=%d body=%s", convID, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.T.Fatalf("Resume decode: %v body=%s", err, rec.Body.String())
	}
	return resp
}

// ResumeTolerating drives POST /v1/agent/{conv}/resume and returns the outcome
// WITHOUT fatal-on-error, so tests can exercise the refusal paths — a launch
// posture that no longer verifies, an unavailable host capability — and inspect
// the daemon's typed failure. Mirrors CloneWith / ReincarnateWith. Resume above
// stays fatal-on-error, since most callers want a resume that worked.
func (f *Flow) ResumeTolerating(convID string) ResumeResp {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+convID+"/resume", nil)
	var resp ResumeResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp
}

// StopResp parses POST /v1/agent/{conv}/stop. Action distinguishes the
// graceful soft-stop ("soft_stopped") from the harness-has-no-soft-exit
// hard kill ("killed_no_soft_exit"), a force kill ("killed"), and the
// already-offline no-op ("skipped:already_offline").
type StopResp struct {
	ConvID  string `json:"conv_id"`
	Action  string `json:"action"`
	TmuxSes string `json:"tmux_session"`
	Detail  string `json:"detail,omitempty"`
	Code    int    `json:"-"`
	Raw     []byte `json:"-"`
}

// Stop drives POST /v1/agent/{conv}/stop. force=true passes ?force=1 for
// a hard kill-session; force=false is the soft stop (inject the harness's
// SoftExitCommand — CC's /exit, Codex's /quit). A truthful HTTP 500 with an
// action:error body is returned to error-path scenarios; other non-200
// responses remain fatal setup/authorization failures.
func (f *Flow) Stop(convID string, force bool) StopResp {
	f.T.Helper()
	path := "/v1/agent/" + convID + "/stop"
	if force {
		path += "?force=1"
	}
	rec := f.do(http.MethodPost, path, nil)
	var resp StopResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.T.Fatalf("Stop decode: %v body=%s", err, rec.Body.String())
	}
	if rec.Code != http.StatusOK && (rec.Code != http.StatusInternalServerError || resp.Action != "error") {
		f.T.Fatalf("Stop(%q,force=%v): status=%d body=%s", convID, force, rec.Code, rec.Body.String())
	}
	return resp
}

// AssertSoftStopped asserts a Stop took the graceful soft-exit path
// (action "soft_stopped"), NOT the harness-has-no-soft-exit hard-kill
// fallback ("killed_no_soft_exit") or a force kill. This is the
// acceptance bar for a Codex graceful stop: the daemon must have injected
// `/quit`, not fallen back to kill-session.
func (f *Flow) AssertSoftStopped(r StopResp) {
	f.T.Helper()
	if r.Action != "soft_stopped" {
		f.T.Errorf("Stop action = %q, want %q (raw=%s)", r.Action, "soft_stopped", r.Raw)
	}
}

// ClearResp carries the conv-ids either side of a simulated /clear.
type ClearResp struct {
	OldConv string
	NewConv string
}

// Clear simulates Claude Code's /clear on the agent running under the
// given session label. It drives `/clear` into the agent's pane; the
// CCSim turns that into a conv-id rotation plus the real
// SessionEnd(reason=clear) / SessionStart(source=clear) hook sequence
// (see CCSim.clear), so the production hook callback's identity
// migration runs exactly as it would in a live session. Returns the
// old and new conv-ids. The CCSim is re-registered under the new
// conv-id so a later Resume can still locate it.
func (f *Flow) Clear(label string) ClearResp {
	f.T.Helper()
	cc := f.World.CCs.GetByLabel(label)
	if cc == nil {
		f.T.Fatalf("Clear: no CCSim registered under label %q", label)
		return ClearResp{} // unreachable: Fatalf exits the goroutine
	}
	oldConv := cc.ConvID
	// Type /clear into the pane exactly as a user (or the agent) would;
	// the buffered Enter flushes it through the CCSim's /clear handler.
	cc.Receive("/clear")
	cc.Receive("Enter")
	newConv := cc.ConvID
	if newConv == oldConv {
		f.T.Fatalf("Clear(%q): conv-id did not rotate (still %s)", label, oldConv)
	}
	f.World.CCs.SetByConvID(cc)
	return ClearResp{OldConv: oldConv, NewConv: newConv}
}

// ReincarnateResp parses POST /v1/agent/{conv}/reincarnate.
type ReincarnateResp struct {
	OldConv     string   `json:"old_conv"`
	NewConv     string   `json:"new_conv"`
	NewTitle    string   `json:"new_title"`
	Label       string   `json:"label"`
	TmuxSession string   `json:"tmux_session"`
	Warnings    []string `json:"warnings,omitempty"`
	Changes     []string `json:"changes,omitempty"`
	Code        int      `json:"-"`
	Raw         []byte   `json:"-"`
}

// TmuxTarget mirrors SpawnResp.TmuxTarget.
func (r ReincarnateResp) TmuxTarget() string { return r.TmuxSession + ":0.0" }

// Reincarnate drives POST /v1/agent/{target}/reincarnate. followUp
// is required by the daemon; pass a non-empty string (e.g. "fresh
// start") even when the test doesn't care about the handoff content.
func (f *Flow) Reincarnate(target, followUp string) ReincarnateResp {
	f.T.Helper()
	body := map[string]any{"follow_up": followUp}
	rec := f.do(http.MethodPost, "/v1/agent/"+target+"/reincarnate", body)
	var resp ReincarnateResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		f.T.Fatalf("Reincarnate(%q): status=%d body=%s", target, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.T.Fatalf("Reincarnate decode: %v body=%s", err, rec.Body.String())
	}
	return resp
}

// Morph drives POST /v1/agent/{target}/morph, or /v1/whoami/morph when
// target is empty, and returns the raw outcome without failing on errors.
func (f *Flow) Morph(target string, body map[string]any) *httptest.ResponseRecorder {
	f.T.Helper()
	path := "/v1/whoami/morph"
	if target != "" {
		path = "/v1/agent/" + target + "/morph"
	}
	return f.do(http.MethodPost, path, body)
}

// MorphHandoff drives POST /v1/whoami/morph/handoff: the calling agent
// submits the handoff its pending cross-harness morph is waiting for.
func (f *Flow) MorphHandoff(body string) *httptest.ResponseRecorder {
	f.T.Helper()
	return f.do(http.MethodPost, "/v1/whoami/morph/handoff", map[string]any{"body": body})
}

// ReincarnateWith drives POST /v1/agent/{target}/reincarnate with an
// arbitrary JSON body and returns the outcome WITHOUT fatal-on-error,
// so tests can exercise rejection paths (oversized or solo-pane-invalid
// follow-up). Mirrors CloneWith. On a non-200 the Code + Raw fields
// carry the daemon's response.
func (f *Flow) ReincarnateWith(target string, body map[string]any) ReincarnateResp {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+target+"/reincarnate", body)
	var resp ReincarnateResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp
}

// RenameResp parses POST /v1/agent/{conv}/rename. Returns WITHOUT
// fatal-on-error so tests can assert both the success (200) and the
// no-store / rejected-title failure paths.
type RenameResp struct {
	ConvID string `json:"conv_id"`
	Title  string `json:"title"`
	Code   int    `json:"-"`
	Raw    []byte `json:"-"`
}

// Rename drives POST /v1/agent/{conv}/rename with an explicit title.
func (f *Flow) Rename(convID, title string) RenameResp {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+convID+"/rename", map[string]any{"title": title})
	var resp RenameResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp
}

// CompactResp parses POST /v1/agent/{conv}/compact. Code/Raw carry the
// daemon's response so a test can assert the harness-unsupported 400 (a
// harness with no CompactCommand) as readily as the CC success path.
type CompactResp struct {
	Code int    `json:"-"`
	Raw  []byte `json:"-"`
}

// Compact drives POST /v1/agent/{conv}/compact WITHOUT fatal-on-error.
func (f *Flow) Compact(convID string) CompactResp {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+convID+"/compact", nil)
	return CompactResp{Code: rec.Code, Raw: rec.Body.Bytes()}
}

// Interrupt drives POST /v1/agent/{conv}/interrupt, the agent CLI's route.
func (f *Flow) Interrupt(convID string) (int, string) {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+convID+"/interrupt", nil)
	return rec.Code, rec.Body.String()
}

// CompactWithFollowUp drives compact with its optional next-turn prompt.
func (f *Flow) CompactWithFollowUp(convID, followUp string) CompactResp {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+convID+"/compact", map[string]any{
		"follow_up": followUp,
	})
	return CompactResp{Code: rec.Code, Raw: rec.Body.Bytes()}
}

// RemoteControlResp parses POST /v1/agent/{conv}/remote-control. Code/Raw
// carry the daemon's response so a test can assert the harness-unsupported
// 409 (a harness with no RemoteControlCommand, e.g. Codex) as readily as the
// CC success path.
type RemoteControlResp struct {
	ConvID        string `json:"conv_id"`
	RemoteControl bool   `json:"remote_control"`
	Action        string `json:"action"`
	Note          string `json:"note"`
	Observed      string `json:"observed"`
	Source        string `json:"source"`
	SessionURL    string `json:"session_url"`
	Code          int    `json:"-"`
	Raw           []byte `json:"-"`
}

// RemoteControl drives POST /v1/agent/{conv}/remote-control with the given
// intent ("on" | "off" | "toggle" | "status") WITHOUT fatal-on-error.
func (f *Flow) RemoteControl(convID, intent string) RemoteControlResp {
	f.T.Helper()
	body := map[string]any{"intent": intent}
	rec := f.do(http.MethodPost, "/v1/agent/"+convID+"/remote-control", body)
	var resp RemoteControlResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp
}

// CloneResp parses POST /v1/agent/{target}/clone. Note: clone has no
// `new_title` field — the clone's title is computed (`<base>-c-<N>`)
// and injected via /rename asynchronously; tests assert it via
// AssertCloneTitle once the rename lands.
type CloneResp struct {
	OldConv     string   `json:"old_conv"`
	NewConv     string   `json:"new_conv"`
	Label       string   `json:"label"`
	TmuxSession string   `json:"tmux_session"`
	Copied      []string `json:"copied"`
	CopyConv    bool     `json:"copy_conv"`
	Code        int      `json:"-"`
	Raw         []byte   `json:"-"`
}

// TmuxTarget mirrors SpawnResp.TmuxTarget.
func (r CloneResp) TmuxTarget() string { return r.TmuxSession + ":0.0" }

// CloneFresh drives POST /v1/agent/{target}/clone with
// `no_copy_conv: true`, which skips the jsonl copy and spawns a
// brand-new CC instance. Identity migrates regardless. Used in
// tests to avoid wiring a fake convops.CopyConversationToPath.
//
// The clone's title (`<base>-c-<N>`) is derived from the original by
// the daemon — there is no name to pass in.
func (f *Flow) CloneFresh(target string) CloneResp {
	f.T.Helper()
	body := map[string]any{"no_copy_conv": true}
	rec := f.do(http.MethodPost, "/v1/agent/"+target+"/clone", body)
	var resp CloneResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		f.T.Fatalf("CloneFresh(%q): status=%d body=%s", target, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.T.Fatalf("CloneFresh decode: %v body=%s", err, rec.Body.String())
	}
	return resp
}

// CloneWith drives POST /v1/agent/{target}/clone with an arbitrary
// JSON body and returns the outcome WITHOUT fatal-on-error — so tests
// can exercise the failure paths (bad cwd override, …) and inspect a
// successful clone's fields. On error the Code + Raw fields carry the
// daemon's response.
func (f *Flow) CloneWith(target string, body map[string]any) CloneResp {
	f.T.Helper()
	rec := f.do(http.MethodPost, "/v1/agent/"+target+"/clone", body)
	var resp CloneResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp
}

// DeleteResp parses DELETE /v1/agent/{conv}.
type DeleteResp struct {
	ConvID    string         `json:"conv_id"`
	Action    string         `json:"action"`
	DBCounts  map[string]int `json:"db_counts"`
	JSONLGone bool           `json:"jsonl_removed"`
	Code      int            `json:"-"`
	Raw       []byte         `json:"-"`
}

// Delete drives DELETE /v1/agent/{conv}/delete. force=true passes
// ?force=1 so live tmux sessions get killed before the row purge
// (production refuses-by-default to avoid racing teardown with the
// live agent's writes).
func (f *Flow) Delete(convID string, force bool) DeleteResp {
	f.T.Helper()
	path := "/v1/agent/" + convID + "/delete"
	if force {
		path += "?force=1"
	}
	rec := f.do(http.MethodDelete, path, nil)
	var resp DeleteResp
	resp.Code = rec.Code
	resp.Raw = rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		f.T.Fatalf("Delete(%q,force=%v): status=%d body=%s", convID, force, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.T.Fatalf("Delete decode: %v body=%s", err, rec.Body.String())
	}
	return resp
}

// -- Then (assertions) --

// AssertSentContains waits up to timeout for a send-keys hit on
// `target` whose text contains `contains`. Fatals on miss with the
// captured log so root cause is visible at a glance.
func (f *Flow) AssertSentContains(target, contains string, timeout time.Duration) {
	f.T.Helper()
	if !f.World.Tmux.WaitForSendKeys(target, contains, timeout) {
		f.T.Fatalf("expected send-keys to %s containing %q within %s; got %+v",
			target, contains, timeout, f.World.Tmux.Sent())
	}
}

// AssertSpawnInitialPrompt asserts the launch-enrollment spawn path delivered
// the agent's welcome as a launch arg (`claude <prompt>`) whose text contains
// `contains` — the surface that replaces the legacy tmux welcome injection.
// Polls briefly because the spawn records it as the simSpawner runs.
func (f *Flow) AssertSpawnInitialPrompt(convID, contains string, timeout time.Duration) {
	f.T.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for {
		if p, ok := f.World.SpawnInitialPrompt(convID); ok {
			last = p
			if strings.Contains(p, contains) {
				return
			}
		}
		if time.Now().After(deadline) {
			f.T.Fatalf("expected launch prompt for %s containing %q within %s; got %q",
				convID, contains, timeout, last)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// AssertSpawnName asserts the launch-enrollment spawn path applied `want` as
// the agent's launch display name (`claude --name`) — the surface that
// replaces the legacy `/rename` injection.
func (f *Flow) AssertSpawnName(convID, want string, timeout time.Duration) {
	f.T.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for {
		if n, ok := f.World.SpawnName(convID); ok {
			last = n
			if n == want {
				return
			}
		}
		if time.Now().After(deadline) {
			f.T.Fatalf("expected launch --name for %s = %q within %s; got %q",
				convID, want, timeout, last)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// AssertResumeSpawned asserts the resume call exercised the
// `tclaude session new -r` path (not the already-online short-circuit).
func (f *Flow) AssertResumeSpawned(r ResumeResp) {
	f.T.Helper()
	if r.Action != "resumed" {
		f.T.Errorf("Resume action = %q, want %q (raw=%s)", r.Action, "resumed", r.Raw)
	}
}

// AssertReincarnateTitle pins the new instance's auto-titled name —
// the bug class this guards is `r-1`-on-`-r-N` ancestors.
func (f *Flow) AssertReincarnateTitle(r ReincarnateResp, wantTitle string) {
	f.T.Helper()
	if r.NewTitle != wantTitle {
		f.T.Errorf("NewTitle = %q, want %q (raw=%s)", r.NewTitle, wantTitle, r.Raw)
	}
}

// AssertCloneTitle asserts the clone surfaces the expected title on
// the `tclaude agent groups members <group>` surface. The clone's
// title is derived as `<base>-c-<N>` from the original's title and
// injected via /rename asynchronously, so this polls — each poll
// re-hits the members handler, which refreshes the title from the
// .jsonl (agentwire.FreshTitle). Clone-of-untitled-original is the
// canonical edge: it should yield a bare `c-<N>`.
func (f *Flow) AssertCloneTitle(c CloneResp, groupName, wantTitle string, timeout time.Duration) {
	f.T.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, m := range f.ListGroupMembers(groupName) {
			if m.ConvID == c.NewConv && m.Title == wantTitle {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	last := f.ListGroupMembers(groupName)
	f.T.Fatalf("AssertCloneTitle(%s, group=%q, title=%q): not found within %s; got %+v",
		c.NewConv, groupName, wantTitle, timeout, last)
}

// MemberView is the parsed shape of one row in
// GET /v1/groups/{name}/members — what `tclaude agent groups members`
// would render. The handler refreshes each member's Title from the
// underlying .jsonl (agentwire.FreshTitle) before responding, so a renamed
// or freshly-spawned member surfaces its real name here without a
// prior `conv ls` indexing pass.
type MemberView struct {
	ConvID string `json:"conv_id"`
	Title  string `json:"title"`
	// CreatedAt is the conversation's creation timestamp (RFC3339); the
	// listing defaults to newest-first on it (the dashboard's Age column).
	CreatedAt string `json:"created_at,omitempty"`
	Role      string `json:"role,omitempty"`
	Descr     string `json:"descr,omitempty"`
	// Branch is the agent's *current* git branch; StartupBranch is the
	// launch dir's branch and StartupDir / CurrentDir are the launch
	// vs. live-worktree directories — see agentd.agentLocationView.
	Branch        string `json:"branch,omitempty"`
	StartupDir    string `json:"startup_dir,omitempty"`
	StartupBranch string `json:"startup_branch,omitempty"`
	CurrentDir    string `json:"current_dir,omitempty"`
	Online        bool   `json:"online"`
	Owner         bool   `json:"owner,omitempty"`
}

// PeerView is the parsed shape of one row in GET /v1/peers — what
// `tclaude agent ls` renders. Like MemberView, Title is refreshed from
// the .jsonl by the handler (agentwire.FreshTitle).
type PeerView struct {
	PendingMorph *db.AgentPendingMorph `json:"pending_morph,omitempty"`
	ConvID       string                `json:"conv_id"`
	Title        string                `json:"title"`
	Role         string                `json:"role,omitempty"`
	Descr        string                `json:"descr,omitempty"`
	Online       bool                  `json:"online"`
	Groups       []string              `json:"groups"`
	State        struct {
		Harness       string `json:"harness,omitempty"`
		Model         string `json:"model,omitempty"`
		EffortLevel   string `json:"effort_level,omitempty"`
		Status        string `json:"status,omitempty"`
		SubagentCount int    `json:"subagent_count"`
		ExitReason    string `json:"exit_reason,omitempty"`
	} `json:"state"`
}

// ListGroupMembers calls GET /v1/groups/{name}/members and returns
// the parsed list — the same shape `tclaude agent groups members`
// renders. Use AsHuman/AsAgent to scope the caller. Fatals on
// non-200.
func (f *Flow) ListGroupMembers(group string) []MemberView {
	f.T.Helper()
	rec := f.do(http.MethodGet, "/v1/groups/"+group+"/members", nil)
	if rec.Code != http.StatusOK {
		f.T.Fatalf("ListGroupMembers(%q): status=%d body=%s", group, rec.Code, rec.Body.String())
	}
	var out []MemberView
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.T.Fatalf("ListGroupMembers decode: %v body=%s", err, rec.Body.String())
	}
	return out
}

// ListPeers calls GET /v1/peers and returns the parsed list — the same
// shape `tclaude agent ls` renders. Use AsHuman/AsAgent to scope the
// caller. Fatals on non-200.
func (f *Flow) ListPeers() []PeerView {
	f.T.Helper()
	rec := f.do(http.MethodGet, "/v1/peers", nil)
	if rec.Code != http.StatusOK {
		f.T.Fatalf("ListPeers: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out []PeerView
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		f.T.Fatalf("ListPeers decode: %v body=%s", err, rec.Body.String())
	}
	return out
}

// FindPeer returns the PeerView for convID from ListPeers, or nil if
// the caller can't see it. Convenience for `agent ls` assertions.
func (f *Flow) FindPeer(convID string) *PeerView {
	f.T.Helper()
	for _, p := range f.ListPeers() {
		if p.ConvID == convID {
			return &p
		}
	}
	return nil
}

// AssertGroupMember asserts that `tclaude agent groups members <group>`
// shows convID with the expected title. Polls because the .jsonl write
// that follows /rename is async; each poll re-hits the members handler,
// which refreshes the title from the .jsonl (agentwire.FreshTitle) before
// responding — so the loop converges on its own once the rename lands,
// with no test-side index priming.
func (f *Flow) AssertGroupMember(group, convID, wantTitle string, timeout time.Duration) {
	f.T.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		members := f.ListGroupMembers(group)
		for _, m := range members {
			if m.ConvID != convID {
				continue
			}
			if m.Title == wantTitle {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	last := f.ListGroupMembers(group)
	f.T.Fatalf("AssertGroupMember(%q, %s, title=%q): not found within %s; got %+v",
		group, convID, wantTitle, timeout, last)
}

// Lookup calls GET /v1/lookup?selector=<sel> — the surface
// `tclaude agent lookup` renders. Returns the resolved conv-id (empty
// on a miss) and the HTTP status code, so a test can assert both a
// hit and a miss.
func (f *Flow) Lookup(selector string) (convID string, code int) {
	f.T.Helper()
	rec := f.do(http.MethodGet, "/v1/lookup?selector="+url.QueryEscape(selector), nil)
	var resp struct {
		ConvID string `json:"conv_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp.ConvID, rec.Code
}

// AssertResolvesByTitle polls GET /v1/lookup until `title` resolves to
// wantConv. The /rename that sets a freshly-spawned agent's title is
// async and resolution-by-title needs the .jsonl scanned into
// conv_index — so this converges once the rename lands, no test-side
// index priming required.
func (f *Flow) AssertResolvesByTitle(title, wantConv string, timeout time.Duration) {
	f.T.Helper()
	deadline := time.Now().Add(timeout)
	var lastConv string
	var lastCode int
	for time.Now().Before(deadline) {
		lastConv, lastCode = f.Lookup(title)
		if lastCode == http.StatusOK && lastConv == wantConv {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	f.T.Fatalf("AssertResolvesByTitle(%q): want conv %s, got conv=%q code=%d after %s",
		title, wantConv, lastConv, lastCode, timeout)
}

// AssertNotGroupMember asserts that convID is NOT in
// `tclaude agent groups members <group>`. Used for reincarnate (old
// conv migrates off) and delete (target purged).
func (f *Flow) AssertNotGroupMember(group, convID string) {
	f.T.Helper()
	for _, m := range f.ListGroupMembers(group) {
		if m.ConvID == convID {
			f.T.Errorf("conv %s should not be in group %q; got member %+v",
				convID, group, m)
		}
	}
}

// AssertConvNotListed asserts that convID does not appear in the
// disk-scan output of `conv.ListSessions(projectDir)` — the same scan
// `tclaude conv ls` runs. Used post-delete to surface the orphan-
// .jsonl bug class: if removeJSONLBestEffort walks the wrong project
// dir and the .jsonl lingers, the next conv ls re-indexes the orphan
// and it shows up here.
//
// cwd is the cwd the conv was last running in (recorded on its
// SessionRow before delete; tests should capture it pre-delete).
func (f *Flow) AssertConvNotListed(convID, cwd string) {
	f.T.Helper()
	projectDir := convops.GetClaudeProjectPath(cwd)
	entries, err := conv.ListSessions(projectDir)
	if err != nil {
		// Project dir gone entirely is a stronger guarantee than no
		// matching entry; treat as success.
		return
	}
	for _, e := range entries {
		if e.SessionID == convID {
			f.T.Errorf("conv %s should not be listed by conv ls in %s after delete; got entry %+v",
				convID, projectDir, e)
		}
	}
}

// AssertDeleted does a post-delete sweep across the agent tables to
// confirm the row purge actually landed. Used after Flow.Delete.
func (f *Flow) AssertDeleted(convID string) {
	f.T.Helper()
	if perms, _ := db.ListAgentPermissionsForConv(convID); len(perms) != 0 {
		f.T.Errorf("agent_permissions still has rows for %s: %v", convID, perms)
	}
	if rows, _ := db.FindSessionsByConvID(convID); len(rows) != 0 {
		f.T.Errorf("sessions still has rows for %s: %d rows", convID, len(rows))
	}
	groups, _ := db.ListGroupsForConv(convID)
	if len(groups) != 0 {
		var names []string
		for _, g := range groups {
			names = append(names, g.Name)
		}
		f.T.Errorf("agent_group_members still has rows for %s in groups: %s",
			convID, strings.Join(names, ","))
	}
}

// -- Internals --

func (f *Flow) do(method, path string, body any) *httptest.ResponseRecorder {
	f.T.Helper()
	rec := f.doOnce(method, path, body)
	return f.answerWriteProofChallenge(rec, method, path, body)
}

func (f *Flow) doOnce(method, path string, body any) *httptest.ResponseRecorder {
	f.T.Helper()
	r := JSONRequest(f.T, method, path, body)
	if f.currPeer != nil {
		r = f.currPeer(r)
	}
	return Serve(f.Mux, r)
}

// answerWriteProofChallenge mirrors the production CLI's transparent dir
// write-proof handling (pkg/claude/agent/writeproof.go): when the daemon
// answers a spawn/clone with the 403 "write_proof_required" challenge, the
// harness creates the token-named proof file in each challenged directory
// and retries once with the token folded into the body — so agent-caller
// flow tests see the same end result the CLI user sees. A challenge whose
// proof file cannot be created (a deliberately unwritable dir) returns the
// original 403 for the test to assert on. Tests that want the raw challenge
// itself use agentReq / Serve directly, which bypass Flow.do.
func (f *Flow) answerWriteProofChallenge(rec *httptest.ResponseRecorder, method, path string, body any) *httptest.ResponseRecorder {
	f.T.Helper()
	if rec.Code != http.StatusForbidden {
		return rec
	}
	var challenge struct {
		Code       string `json:"code"`
		WriteProof struct {
			Token    string   `json:"token"`
			Filename string   `json:"filename"`
			Dirs     []string `json:"dirs"`
		} `json:"write_proof"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &challenge) != nil ||
		challenge.Code != "write_proof_required" || challenge.WriteProof.Token == "" {
		return rec
	}
	bodyMap, isMap := body.(map[string]any)
	if body != nil && !isMap {
		return rec
	}
	var created []string
	cleanup := func() {
		for _, p := range created {
			_ = os.Remove(p)
		}
	}
	for _, dir := range challenge.WriteProof.Dirs {
		p := filepath.Join(dir, challenge.WriteProof.Filename)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			cleanup()
			return rec // unwritable dir — the test asserts the refusal
		}
		created = append(created, p)
	}
	retry := make(map[string]any, len(bodyMap)+1)
	for k, v := range bodyMap {
		retry[k] = v
	}
	retry["write_proof_token"] = challenge.WriteProof.Token
	retryRec := f.doOnce(method, path, retry)
	if retryRec.Code >= 400 {
		cleanup()
	}
	return retryRec
}
