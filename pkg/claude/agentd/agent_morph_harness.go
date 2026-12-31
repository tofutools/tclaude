package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/harness/transcript"
	"github.com/tofutools/tclaude/pkg/claude/session"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
)

// Cross-harness morph. The agent keeps its identity, inbox, groups and
// permissions, but its conversation is translated into a new native
// conversation of the destination harness (harness.TranslateHistory), the
// agent is rebound onto that conversation as its next generation, and the
// ordinary resume path launches it there. Launch posture does not map across
// harnesses, so the destination form is explicit: approval, model and effort
// come from a destination spawn profile or explicit fields, the drive starts
// at the destination's defaults, and only tclaude's own sandbox layer is
// carried as-is.

// crossMorph is a validated cross-harness morph of one agent generation.
type crossMorph struct {
	src, dst *harness.Harness
	cwd      string
	// target is the complete destination form, as recorded for a pending
	// morph and shown as "after".
	target db.AgentMorphForm
	// previous is the current form, recorded for `morph --back`.
	previous     db.AgentMorphForm
	conversation db.ConversationResumeProfile
	profile      db.AgentRelaunchProfile
	opts         harness.TranslateOptions
	// sandboxBefore and sandboxAfter are the harness-native modes, for display.
	sandboxBefore, sandboxAfter string
	// sandbox is the whole posture after the morph, both layers, for display.
	sandbox morphSandboxView
}

// morphSandboxView says how the agent is confined after a cross-harness
// morph. It is derived from the implementation and destination mode the morph
// applies, so a preview cannot claim another posture than the one launched.
// The harness's own mode alone reads as "sandbox off" for an agent that
// tclaude's outer sandbox still wraps, so both layers are named.
type morphSandboxView struct {
	Implementation string `json:"implementation"`
	// Tclaude is tclaude's own OS sandbox, which a morph never changes.
	Tclaude string `json:"tclaude"`
	// Harness is the destination harness's built-in sandbox.
	Harness string `json:"harness"`
	// Unsandboxed is set only when no access boundary confines the agent.
	Unsandboxed bool   `json:"unsandboxed,omitempty"`
	Warning     string `json:"warning,omitempty"`
}

func viewMorphSandbox(convID string, implementation sandboxpolicy.Implementation, dst *harness.Harness, dstMode string) morphSandboxView {
	v := morphSandboxView{Implementation: string(implementation)}
	mode := dstMode
	if mode == "" {
		mode = "its configured default"
	}
	switch {
	case implementation.UsesTclaudeLayer():
		v.Tclaude = "on, unchanged"
		if names := morphSandboxProfiles(convID); names != "" {
			v.Tclaude = "on (profile " + names + "), unchanged"
		}
		v.Harness = dst.Name + " " + mode + ", stood down inside the tclaude sandbox"
	case implementation.OmitsOSConfinement():
		v.Tclaude = "off"
		if implementation == sandboxpolicy.ImplementationResourceOnly {
			v.Tclaude = "resource limits only, no access boundary"
		}
		v.Harness = dst.Name + " " + mode + " (no sandbox)"
		v.Unsandboxed = true
	default:
		// The harness's own sandbox is the only wall: claim it only when the
		// validated mode is one that confines (the builtin verdict).
		v.Tclaude = "not used"
		v.Harness = dst.Name + " " + mode
		verdict, err := harness.BuiltinLaunchOSSandboxForValidatedMode(dst, dstMode)
		switch {
		case err != nil || verdict.State == "off":
			v.Unsandboxed = true
		case verdict.State == "on":
			v.Tclaude = "not used: the harness's own sandbox confines it"
		default:
			v.Harness += ": depends on " + dst.Name + "'s own settings; tclaude cannot confirm a sandbox"
		}
	}
	if v.Unsandboxed {
		v.Warning = "no sandbox confines the agent after this morph"
	}
	return v
}

// morphSandboxProfiles names the tclaude sandbox profiles the agent's launch
// applies, or "" when none is recorded.
func morphSandboxProfiles(convID string) string {
	snapshot, err := db.AgentEffectiveSandboxConfigForConv(convID)
	if err != nil || snapshot == nil || snapshot.ProfilesOmitted {
		return ""
	}
	names := make([]string, 0, len(snapshot.Applied))
	for _, p := range snapshot.Applied {
		if n := strings.TrimSpace(p.Name); n != "" {
			names = append(names, n)
		}
	}
	return strings.Join(names, " + ")
}

func cloneRelaunchProfile(p *db.AgentRelaunchProfile) (db.AgentRelaunchProfile, error) {
	var out db.AgentRelaunchProfile
	raw, err := json.Marshal(p)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

// morphApprovalConfinementFailure applies spawn's rule that a confined-only
// approval posture (Vibe auto-approve, pi auto) needs tclaude's sandbox. A
// morph relaunches as a continuation, which session new does not re-check, so
// the morph is where a newly chosen posture meets the rule. A morph carries no
// "Allow launch with unenforced rules": an unconfined agent gets such a
// posture only from a fresh spawn where the human ticks it.
func morphApprovalConfinementFailure(convID string, h *harness.Harness, approval string) *spawnFailure {
	if err := session.RequireConfinementForApproval(h, approval, morphRelaunchConfined(convID), false, false); err != nil {
		return &spawnFailure{Status: http.StatusForbidden, Kind: "unconfined_approval", Msg: err.Error()}
	}
	return nil
}

// morphRelaunchConfined reports whether the agent's next relaunch runs inside
// tclaude's sandbox: the implementation its relaunch resolves to, with the
// conversation fallback composed in and a temporary sandbox unlock applied,
// which stands the outer wall down for the launch. A profile that cannot be
// read counts as unconfined.
func morphRelaunchConfined(convID string) bool {
	cfg, err := durableRelaunchConfigForConv(convID)
	if err != nil || cfg == nil {
		return false
	}
	return sandboxpolicy.Implementation(cfg.activeSandboxImplementation()).UsesTclaudeLayer()
}

// morphApprovalRecheck repeats, under the launch lock, the admission check
// that a newly chosen confined-only approval runs inside tclaude's sandbox.
func morphApprovalRecheck(convID string, target db.AgentMorphForm) *spawnFailure {
	if target.Approval == nil {
		return nil
	}
	cfg, err := durableRelaunchConfigForConv(convID)
	if err != nil || cfg == nil {
		return &spawnFailure{Status: http.StatusConflict, Kind: "relaunch_profile",
			Msg: "the agent's relaunch profile could not be read to re-check its sandbox"}
	}
	if !isCrossHarnessTarget(convID, target) && strings.TrimSpace(cfg.Approval) == strings.TrimSpace(*target.Approval) {
		return nil
	}
	name := cfg.Harness
	if isCrossHarnessTarget(convID, target) {
		name = target.Harness
	}
	h, err := harness.Resolve(harnessOrDefault(name))
	if err != nil {
		return &spawnFailure{Status: http.StatusConflict, Kind: "relaunch_profile", Msg: err.Error()}
	}
	return morphApprovalConfinementFailure(convID, h, *target.Approval)
}

// morphSandboxLineageFailure applies spawn's sandbox lineage to an agent
// caller changing another agent's approval: the target's relaunch sandbox
// must be one the caller could have spawned.
func morphSandboxLineageFailure(caller, convID, harnessName string) *spawnFailure {
	cfg, err := durableRelaunchConfigForConv(convID)
	if err != nil || cfg == nil {
		return &spawnFailure{Status: http.StatusConflict, Kind: "relaunch_profile",
			Msg: "the agent's relaunch profile could not be read to check its sandbox"}
	}
	fail := spawnSandboxLineageFailure(caller, harnessName, cfg.Sandbox, cfg.activeSandboxImplementation())
	if fail != nil {
		fail.Msg = strings.Replace(fail.Msg, "may not spawn a", "may not change the approval of a", 1)
	}
	return fail
}

func crossMorphFailure(status int, kind, msg string) *spawnFailure {
	return &spawnFailure{Status: status, Kind: kind, Msg: msg}
}

// planCrossHarnessMorph validates target for convID's agent and builds the
// successor's profiles in memory. caller is the requesting agent ("" for the
// operator); an agent caller gets the sandbox and approval lineage checks.
// It writes nothing, so it runs for a dry run and again under the launch lock
// before an apply.
func planCrossHarnessMorph(convID string, dst *harness.Harness, target db.AgentMorphForm, caller string) (*crossMorph, *spawnFailure) {
	src := harnessForConv(convID)
	if src == nil {
		return nil, crossMorphFailure(http.StatusConflict, "relaunch_profile", "the agent's harness cannot be resolved")
	}
	switch {
	case !src.SupportsTranscript():
		return nil, crossMorphFailure(http.StatusConflict, "cross_harness",
			"harness "+src.Name+" cannot export a translatable history")
	case !dst.SupportsTranscript():
		return nil, crossMorphFailure(http.StatusConflict, "cross_harness",
			"harness "+dst.Name+" cannot install a translated history")
	}
	current, err := durableRelaunchConfigForConv(convID)
	if err != nil {
		return nil, crossMorphFailure(http.StatusConflict, "relaunch_profile", err.Error())
	}
	if current.TemporaryHarnessBuiltinMode {
		return nil, crossMorphFailure(http.StatusConflict, "sandbox_override_active",
			"the agent runs under a temporary sandbox unlock; restore its sandbox before a cross-harness morph")
	}
	if change := startFolderChanged(current, recordedStartFolder(current)); change != nil {
		return nil, crossMorphFailure(http.StatusConflict, startFolderChangedCode, change.String()+"; stop the agent and wake it to decide")
	}
	if missing, err := launchDirMissing(current.Cwd); err != nil || missing {
		return nil, crossMorphFailure(http.StatusConflict, "missing_cwd",
			"the agent's working directory "+current.Cwd+" is missing; wake it with the directory recreated first")
	}
	if current.ModelProxy != "" && current.ModelProxy != "off" {
		return nil, crossMorphFailure(http.StatusConflict, "model_proxy",
			"the agent's model proxy route is harness-specific and cannot be carried across harnesses")
	}
	conversation, err := db.ConversationResumeProfileForConv(convID)
	if err != nil || conversation == nil {
		return nil, crossMorphFailure(http.StatusConflict, "relaunch_profile", "the agent has no durable conversation profile")
	}
	agentProfile, err := db.AgentRelaunchProfileForConv(convID)
	if err != nil || agentProfile == nil {
		return nil, crossMorphFailure(http.StatusConflict, "relaunch_profile", "the agent has no durable launch profile")
	}
	base, err := cloneRelaunchProfile(db.ComposeAgentRelaunchProfile(conversation.FallbackRelaunch, agentProfile))
	if err != nil {
		return nil, crossMorphFailure(http.StatusInternalServerError, "io", err.Error())
	}

	if target.Approval == nil || strings.TrimSpace(*target.Approval) == "" {
		return nil, crossMorphFailure(http.StatusBadRequest, "invalid_form",
			"approval: a cross-harness morph needs an approval posture for "+dst.Name+
				" (from the spawn profile or --ask-for-approval); approval values do not map across harnesses")
	}
	model := ""
	if target.Model != nil {
		model = *target.Model
	}
	if (dst.Name == harness.OpenCodeName || dst.Name == harness.PiName) && !strings.Contains(model, "/") {
		return nil, crossMorphFailure(http.StatusBadRequest, "invalid_form",
			"model: a morph to "+dst.DisplayName+" needs a provider/model, because "+dst.DisplayName+" resumes with the model its history names")
	}

	// Sandbox. The implementation never changes. Under tclaude's own layer
	// the harness's inner sandbox is stood down and the outer wall carries
	// over unchanged; a harness-native posture has no counterpart in another
	// harness, so only the operator may pick one, from the destination form.
	implementation, err := sandboxpolicy.NormalizeImplementation(current.SandboxImplementation)
	if err != nil {
		return nil, crossMorphFailure(http.StatusConflict, "relaunch_profile", err.Error())
	}
	if caller != "" && !implementation.UsesTclaudeLayer() {
		return nil, crossMorphFailure(http.StatusForbidden, "sandbox_restricted",
			"the agent's sandbox is "+src.Name+"'s own ("+string(implementation)+
				"), which has no counterpart in another harness; only the operator can morph it across harnesses")
	}
	requestedMode := ""
	if !implementation.UsesTclaudeLayer() && target.HarnessBuiltinMode != nil {
		requestedMode = *target.HarnessBuiltinMode
	}
	if !implementation.OmitsOSConfinement() && !implementation.UsesTclaudeLayer() {
		if requestedMode, err = harness.ResolveHarnessBuiltinMode(dst, requestedMode); err != nil {
			return nil, crossMorphFailure(http.StatusBadRequest, "invalid_sandbox", err.Error())
		}
	}
	dstMode, fail := resolveLaunchHarnessBuiltinMode(dst, requestedMode, string(implementation))
	if fail != nil {
		return nil, fail
	}
	if fail := morphApprovalConfinementFailure(convID, dst, *target.Approval); fail != nil {
		return nil, fail
	}
	if fail := sandboxImplementationPostureFailure(dst.Name, string(implementation)); fail != nil {
		return nil, fail
	}
	if caller != "" {
		from := spawnLineageSandbox{Harness: src.Name, HarnessBuiltinMode: current.Sandbox, Implementation: implementation}
		to := spawnLineageSandbox{Harness: dst.Name, HarnessBuiltinMode: dstMode, Implementation: implementation}
		if !spawnSandboxLineageAllowed(from, to) {
			return nil, crossMorphFailure(http.StatusForbidden, "sandbox_restricted", fmt.Sprintf(
				"a morph from %s sandbox %q to %s sandbox %q (%s) would widen the agent's sandbox",
				src.Name, current.Sandbox, dst.Name, dstMode, implementation))
		}
		if fail := spawnSandboxLineageFailure(caller, dst.Name, dstMode, string(implementation)); fail != nil {
			fail.Msg = strings.Replace(fail.Msg, "may not spawn a", "may not morph an agent into a", 1)
			return nil, fail
		}
		if fail := spawnApprovalLineageFailure(caller, dst.Name, *target.Approval, false); fail != nil {
			fail.Msg = strings.Replace(fail.Msg, "may not spawn a", "may not morph an agent into a", 1)
			return nil, fail
		}
	}

	// Seeding a harness trust store makes that harness load the directory's
	// own project config, so an agent caller gets it under spawn's rule: only
	// for a directory it owns and has proven it can write. Morph carries no
	// write proof, so only a proof-exempt owner qualifies.
	if caller != "" && target.TrustDir {
		owned, err := callerOwnedDirTrustProved(caller, current.Cwd, "", nil)
		if err != nil {
			return nil, crossMorphFailure(http.StatusInternalServerError, "io", err.Error())
		}
		if !owned {
			return nil, crossMorphFailure(http.StatusForbidden, "trust_dir_restricted", trustDirRestrictedMessage)
		}
	}

	previous := db.MorphFormOf(&base, agentProfile.MorphProfile)
	previous.Harness = src.Name
	previous.HarnessBuiltinMode = &current.NormalSandbox

	p := base
	p.Version = db.RelaunchProfileVersion
	implementationValue := string(implementation)
	p.SandboxImplementation = &implementationValue
	p.HarnessBuiltinMode = &dstMode
	if !implementation.UsesTclaudeLayer() {
		source := "morph"
		if target.Profile != "" {
			source = "morph profile " + target.Profile
		}
		source = harness.SanitizeSandboxChosenBy(source)
		p.HarnessBuiltinModeSource = &source
	}
	p.TemporaryHarnessBuiltinMode = nil
	p.ApprovalPolicy = stringPtrValue(*target.Approval)
	autoReview := false
	p.ApprovalAutoReview = &autoReview
	p.ModelProxy = stringPtrValue("")
	p.ModelID = stringPtrValue(model)
	window := int64(0)
	if target.ContextWindowSize != nil {
		window = *target.ContextWindowSize
	}
	p.ContextWindowSize = &window
	p.Effort = stringPtrValue(derefString(target.Effort))
	p.ToolGovernance = stringPtrValue(derefString(target.Tools))
	// Launch fields that mean the same thing everywhere carry over; ones the
	// destination cannot honour fall back to its default, never to an error.
	p.AskUserQuestionTimeout = stringPtrValue(carryLaunchField(target.AskTimeout, base.AskUserQuestionTimeout,
		func(v string) (string, error) { return harness.ResolveAskTimeoutMode(dst, v) }))
	p.AutoCompactWindow = stringPtrValue(carryLaunchField(target.AutoCompactWindow, base.AutoCompactWindow,
		func(v string) (string, error) { return harness.ResolveAutoCompactWindow(dst, v) }))
	if ssh, err := harness.ResolveSSHWorkaround(dst, base.SSHWorkaround); err == nil {
		p.SSHWorkaround = &ssh
	} else {
		off := false
		p.SSHWorkaround = &off
	}
	// The drive starts at the destination's defaults: send-keys, and for
	// Codex the state root its launch environment selects.
	p.ConfiguredContextWindowMax, p.CopilotAPI, p.CopilotAPISource = nil, nil, nil
	p.CodexAppServer, p.CodexAppServerSource, p.CodexStateRoot, p.CodexStateRootSource = nil, nil, nil, nil
	p.FastMode, p.FastModeAtLaunch = nil, nil
	switch dst.Name {
	case harness.CopilotName:
		var zero int64
		api, source := false, ""
		p.ConfiguredContextWindowMax, p.CopilotAPI, p.CopilotAPISource = &zero, &api, &source
	case harness.CodexName:
		snapshot, err := db.AgentEffectiveSandboxConfigForConv(convID)
		if err != nil {
			return nil, crossMorphFailure(http.StatusInternalServerError, "io", err.Error())
		}
		root, rootSource, err := codexStateRootForLaunch(dst.Name, snapshot)
		if err != nil {
			return nil, crossMorphFailure(http.StatusUnprocessableEntity, "codex_state_root", err.Error())
		}
		// The translated rollout is installed under the daemon's Codex
		// home; an agent whose launch selects another one would not find it.
		if ambient, err := harness.CodexConfigDir(); err != nil || filepath.Clean(ambient) != filepath.Clean(root) {
			return nil, crossMorphFailure(http.StatusConflict, "codex_state_root",
				"the agent's Codex state root "+root+" is not the daemon's own, so a translated history cannot be installed for it")
		}
		appServer, appServerSource := false, ""
		p.CodexAppServer, p.CodexAppServerSource = &appServer, &appServerSource
		p.CodexStateRoot, p.CodexStateRootSource = &root, &rootSource
	}
	p.MorphProfile = target.Profile
	p.PreviousMorphForm = nil
	p.PendingMorph = nil

	fallback, err := cloneRelaunchProfile(&p)
	if err != nil {
		return nil, crossMorphFailure(http.StatusInternalServerError, "io", err.Error())
	}
	fallback.MorphProfile = ""
	successor := db.ConversationResumeProfile{
		Version: db.RelaunchProfileVersion, Harness: dst.Name, Cwd: current.Cwd,
		ResumeProvenance: conversation.ResumeProvenance, FallbackRelaunch: &fallback,
	}
	check, err := cloneRelaunchProfile(&p)
	if err != nil {
		return nil, crossMorphFailure(http.StatusInternalServerError, "io", err.Error())
	}
	if _, err := durableRelaunchConfigFromProfiles(convID, &successor, &check); err != nil {
		return nil, crossMorphFailure(http.StatusConflict, "relaunch_profile", "the new form cannot be launched: "+err.Error())
	}
	p.PreviousMorphForm = &previous

	complete := db.MorphFormOf(&p, target.Profile)
	complete.Harness = dst.Name
	complete.HarnessBuiltinMode = &dstMode
	complete.TrustDir = target.TrustDir
	complete.HistoryWindowTokens = target.HistoryWindowTokens

	opts := harness.MorphTranslateOptions()
	opts.Policy.TargetModel = model
	if window > 0 {
		opts.Policy.ContextWindowTokens = window
		opts.Policy.NativeContextWindowTokens = window
		opts.Policy.ContextWindowSource = "Claude extended-context selection"
	}
	if target.HistoryWindowTokens != nil {
		opts.Policy.ContextWindowTokens = *target.HistoryWindowTokens
		opts.Policy.ContextWindowSource = "explicit history window"
	}
	if dst.Name == harness.DefaultName && p.AutoCompactWindow != nil && *p.AutoCompactWindow != "" {
		if compact, err := harness.ParseAutoCompactWindow(*p.AutoCompactWindow); err == nil {
			if cap, err := strconv.ParseInt(compact, 10, 64); err == nil {
				if opts.Policy.ContextWindowTokens <= 0 {
					opts.Policy.ContextWindowTokens, opts.Policy.ContextWindowSource = harness.MorphContextWindow(dst, model)
				}
				if cap < opts.Policy.ContextWindowTokens {
					opts.Policy.ContextWindowTokens = cap
					opts.Policy.ContextWindowSource = "Claude auto-compact ceiling"
				} else if window == 0 && cap > opts.Policy.ContextWindowTokens && model != "" {
					// A profile named for a large window whose model lacks
					// [1m] runs at the standard window: Claude Code caps
					// the auto-compact window there, so say why.
					opts.Policy.ContextWindowSource += fmt.Sprintf("; %s without [1m], so auto-compact %s has no effect",
						model, harness.FormatAutoCompactWindow(compact))
				}
			}
		}
	}
	return &crossMorph{
		src: src, dst: dst, cwd: current.Cwd, target: complete, previous: previous,
		conversation: successor, profile: p, opts: opts,
		sandboxBefore: current.Sandbox, sandboxAfter: dstMode,
		sandbox: viewMorphSandbox(convID, implementation, dst, dstMode),
	}, nil
}

// applyCarry folds the operator's carry-over policy into the translation,
// so the preview and the applied morph plan the history the same way.
func (cm *crossMorph) applyCarry(c *db.AgentMorphCarry) {
	if c == nil {
		return
	}
	p := &cm.opts.Policy
	p.StatedWindowTokens, p.BudgetTokens, p.CarryAll = c.WindowTokens, c.BudgetTokens, c.All
	p.CutFirst = transcript.Category(c.CutFirst)
	p.Keep = nil
	for k, v := range c.Keep {
		if p.Keep == nil {
			p.Keep = map[transcript.Category]int{}
		}
		p.Keep[transcript.Category(k)] = v
	}
}

func stringPtrValue(v string) *string { return &v }

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

// carryLaunchField returns the explicit value, else the current one when the
// destination accepts it, else "" (the destination's default).
func carryLaunchField(explicit, current *string, resolve func(string) (string, error)) string {
	if explicit != nil {
		return *explicit
	}
	if current == nil {
		return ""
	}
	if v, err := resolve(*current); err == nil {
		return v
	}
	return ""
}

// preview is the dry run of the history leg: what would be carried, what is
// lost, and which rung delivers it. Nothing is written.
func (cm *crossMorph) preview(convID string) (*transcript.LossReport, error) {
	// Preview the installed policy without creating its eventual artifact directory.
	opts := cm.opts
	opts.Policy.TranscriptPath = "<morph-artifacts>/transcript.md"
	report, err := harness.PreviewTranslation(cm.src, cm.dst, convID, cm.cwd, opts)
	if report != nil {
		// The actual path is allocated only on apply; never advertise a nonexistent file.
		report.TranscriptPath = ""
	}
	return report, err
}

// morphArtifactDir is where a cross-harness morph keeps the full neutral
// transcript, briefing, loss report and any externalized media. The agent is
// pointed at these files, so they live in its own agent-readable directory
// under ~/.tclaude/api/morph: every later tclaude-layer launch of the agent
// reopens that directory (and only it) the way spawn attachments are, and
// tclaude's private data directory is walled off from a sandboxed agent.
func morphArtifactDir(agentID string) (string, error) {
	root, err := tclcommon.PrepareMorphArtifactsDir(agentID)
	if err != nil {
		return "", err
	}
	// The agent can write its own directory, so the per-morph directory is
	// created fresh (Mkdir, not MkdirAll): nothing it planted is reused.
	dir := filepath.Join(root, time.Now().UTC().Format("20060102T150405.000Z"))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// installCrossHarnessHistory runs the fallback ladder: the translated native
// history, else a native conversation that points at the history saved as
// files. The source conversation is only read.
func (cm *crossMorph) installHistory(agentID, convID string, pending db.AgentPendingMorph) (*harness.TranslateResult, error) {
	opts := cm.opts
	opts.Policy.SummaryUnavailable = pending.ProceedWithoutSummary
	dir, err := morphArtifactDir(agentID)
	if err != nil {
		return nil, fmt.Errorf("prepare the morph artifact directory: %w", err)
	}
	opts.ArtifactDir = dir
	switch pending.History {
	case "summary":
		if pending.Handoff == nil || strings.TrimSpace(pending.Handoff.Body) == "" {
			return nil, errors.New("required history summary has not arrived; source remains unchanged")
		}
		opts.Policy.Summary = pending.Handoff.Body
		if err := transcript.WriteFileExclusive(filepath.Join(dir, "summary.md"), []byte(pending.Handoff.Body)); err != nil {
			return nil, err
		}
	case "handoff":
		if pending.Handoff != nil && strings.TrimSpace(pending.Handoff.Body) != "" {
			return harness.InstallHandoff(cm.src, cm.dst, convID, cm.cwd, pending.Handoff.Body, opts)
		}
		opts.ContextFile = true
	case "context_file":
		opts.ContextFile = true
	}
	res, err := harness.TranslateHistory(cm.src, cm.dst, convID, cm.cwd, opts)
	if res != nil && pending.ProceedWithoutSummary && res.Report.Fallback == "native" {
		res.Report.Fallback = "native_without_summary"
	}
	if res != nil && pending.History == "summary" && res.Report.Fallback == "native" {
		res.Report.Fallback = "native_summary"
		if res.Report.Count(transcript.LossEncryptedSummary) > 0 {
			res.Report.Fallback = "native_handoff"
		}
	}
	if err == nil {
		return res, nil
	}
	if res == nil || res.Plan == nil || opts.ContextFile {
		return nil, err
	}
	slog.Warn("morph: native history install failed; using the context-file fallback",
		"conv", short8(convID), "harness", cm.dst.Name, "error", err)
	fallback, fallbackErr := harness.InstallContextFile(cm.dst, res.Plan, cm.cwd, opts.ArtifactDir)
	if fallbackErr != nil {
		return nil, fmt.Errorf("%v; the context-file fallback also failed: %w", err, fallbackErr)
	}
	return fallback, nil
}

// applyCrossHarnessMorphUnderLaunchLock is the cross-harness counterpart of
// applyMorphUnderLaunchLock: stop, translate into a new conversation, rebind
// the agent onto it with the destination profiles in one transaction, then
// resume it. Until the rebind commits, a failure resumes the source
// conversation unchanged.
func applyCrossHarnessMorphUnderLaunchLock(agentID, convID string, pending db.AgentPendingMorph, live *db.SessionRow, takeBackup func() *morphOutcome) morphOutcome {
	dst, err := harness.Resolve(pending.Target.Harness)
	if err != nil {
		return morphOutcome{status: http.StatusBadRequest, code: "invalid_form", detail: err.Error()}
	}
	cm, fail := planCrossHarnessMorph(convID, dst, pending.Target, pending.ActorConv)
	if fail != nil {
		return morphOutcome{status: fail.Status, code: fail.Kind, detail: fail.Msg}
	}
	cm.applyCarry(pending.Carry)
	if pending.History != "handoff" {
		preflight, err := cm.preview(convID)
		if err != nil {
			return morphOutcome{status: http.StatusConflict, code: "history_unreadable", detail: err.Error()}
		}
		// A truncate morph was chosen to cut without a summary.
		needsSummary := preflight.NeedsSummary && pending.History != "truncate"
		if !pending.ProceedWithoutSummary && ((needsSummary && !pending.ConfirmHistoryLoss) || ((needsSummary || preflight.Count(transcript.LossEncryptedSummary) > 0) && (pending.Handoff == nil || strings.TrimSpace(pending.Handoff.Body) == ""))) {
			return morphOutcome{status: http.StatusConflict, code: "history_confirmation_required", detail: "history grew beyond the confirmed budget or its required summary is missing; source remains unchanged"}
		}
	}
	if out := takeBackup(); out != nil {
		return *out
	}
	var clientHandoff *agentRestartTmuxHandoff
	restoreSource := func() string { return "" }
	if live != nil {
		clientHandoff = beginAgentRestartTmuxHandoff(live.TmuxSession)
		defer clientHandoff.finishForConv(convID)
		stopped := escalateShutdownUnderLaunchLock(convID, shutdownGrace)
		if stopped.Outcome == shutdownFailed {
			return morphOutcome{status: http.StatusInternalServerError, code: "shutdown_failed",
				detail: "could not stop the agent to morph it: " + stopped.Detail}
		}
		restoreSource = func() string {
			resume := resumeOneConvUnderLaunchLock(convID, resumeOptions{}, nil)
			clientHandoff.finishForConv(convID)
			if resume.Action != "resumed" {
				return "; the agent could not be resumed in its old form either (" + resume.Detail + "); use the normal wake action"
			}
			if warning := relaunchFallback(resume.Warnings); warning != "" {
				return "; the agent was resumed in its old form, but: " + warning
			}
			return "; the agent was resumed in its old form"
		}
		if err := requireCurrentAgentGeneration(agentID, convID); err != nil {
			return morphOutcome{status: http.StatusConflict, code: "stale_generation",
				detail: "agent generation changed while stopping; it was not morphed: " + err.Error()}
		}
	}
	res, err := cm.installHistory(agentID, convID, pending)
	if err != nil {
		return morphOutcome{status: http.StatusInternalServerError, code: "history_install",
			detail: "the history could not be installed for " + dst.Name + ": " + err.Error() + restoreSource()}
	}
	newConv := res.ConvID
	if err := db.ApplyCrossHarnessMorph(convID, newConv, cm.conversation, cm.profile, cm.target, cm.previous, pending.Back); err != nil {
		res.Cleanup()
		return morphOutcome{status: http.StatusInternalServerError, code: "io",
			detail: "the agent could not be rebound to its translated conversation: " + err.Error() + restoreSource()}
	}
	if pending.Target.TrustDir {
		cm.trustDirectory(convID)
	}
	// The source is now a past generation of the agent, like a reincarnated
	// predecessor: hidden from the default conversation listing.
	if err := db.SetConvIndexArchived(convID, true); err != nil {
		slog.Debug("morph: archive source conversation", "conv", short8(convID), "error", err)
	}
	recordConvLosses(newConv, core.StoredConvLosses(convID), res.Report)
	out := morphOutcome{result: "morphed", status: http.StatusOK, convID: newConv, history: res.Report}
	if live == nil {
		out.detail = "the agent is offline; it resumes as " + dst.Name + " when it is next woken"
	} else {
		resume := resumeOneConvUnderLaunchLock(newConv, resumeOptions{}, nil)
		clientHandoff.finishForConv(newConv)
		if resume.Action != "resumed" {
			// The rebind is committed: the note must be waiting whenever the
			// translated conversation is next woken.
			deliverMorphNote(newConv, pending, cm.previous, res.Report, memberOpResult{})
			return morphOutcome{status: http.StatusInternalServerError, code: "restart_failed", convID: newConv, history: res.Report,
				detail: "the agent was morphed to " + dst.Name + " but could not be resumed: " + resume.Detail +
					"; use the normal wake action to retry"}
		}
		out.resume = resume
	}
	deliverMorphNote(newConv, pending, cm.previous, res.Report, out.resume)
	return out
}

// isCrossHarnessTarget reports whether a recorded form is for another harness
// than convID's.
func isCrossHarnessTarget(convID string, f db.AgentMorphForm) bool {
	if f.Harness == "" {
		return false
	}
	h := harnessForConv(convID)
	return h == nil || h.Name != harnessOrDefault(f.Harness)
}

// trustDirectory pre-trusts the working directory in the destination
// harness's own trust store. Like spawn's trust_dir it is best effort: a
// failure leaves the pane on the trust dialog for a human to clear, never a
// failed morph.
func (cm *crossMorph) trustDirectory(convID string) {
	if err := trustAgentDirectory(cm.dst, convID, cm.cwd); err != nil {
		slog.Warn("morph: could not pre-trust the working directory", "harness", cm.dst.Name, "cwd", cm.cwd, "error", err)
	}
}

// trustAgentDirectory pre-trusts cwd in h's own trust store through the
// agent's launch environment, so a relocated store (COPILOT_HOME,
// CLAUDE_CONFIG_DIR) is the one written.
//
// CLAUDE_CONFIG_DIR is launch-owned (a profile cannot author it), so it is
// never in the sandbox snapshot, and the daemon's own environment does not
// carry it either. It is applied here exactly as the resumed pane's launch
// applies it (session.ApplyClaudeConfigDirEnv); without it the trust entry
// would miss the <state root>/.claude.json the morphed pane reads.
func trustAgentDirectory(h *harness.Harness, convID, cwd string) error {
	env := map[string]string{}
	if snapshot, err := db.AgentEffectiveSandboxConfigForConv(convID); err == nil && snapshot != nil {
		for _, entry := range sandboxpolicy.EnvironmentForLaunch(snapshot) {
			env[entry.Name] = entry.Value
		}
	}
	if err := session.ApplyClaudeConfigDirEnv(h.Name, env); err != nil {
		return err
	}
	getenv := func(name string) string {
		if v, ok := env[name]; ok {
			return v
		}
		return os.Getenv(name)
	}
	return harness.EnsureDirTrustedForLaunch(h, cwd, getenv, "")
}

// morphHandoffMaxBytes bounds a submitted handoff.
const morphHandoffMaxBytes = 64 << 10

// requestMorphHandoff asks the agent, through its inbox, to write a handoff
// for the agent that continues its work. Nothing is typed into the pane
// beyond the ordinary inbox nudge.
func requestMorphHandoff(convID string, pending db.AgentPendingMorph) {
	by := pending.Actor
	if pending.ActorConv != "" && sameActor(pending.ActorConv, convID) {
		by = "yourself"
	}
	src := harnessForConv(convID)
	srcName := harnessOrDefault("")
	if src != nil {
		srcName = src.Name
	}
	body := fmt.Sprintf("You are about to be morphed from %s into %s, requested by %s. You will continue in a new "+
		"%s conversation, so write a handoff for yourself there: the goal, what is done, what is in progress, "+
		"the decisions made and why, open questions, and the next concrete steps, with the file paths involved.\n\n"+
		"Submit it with `tclaude agent morph-handoff -f <file>` (or pass the text as the argument), then end your "+
		"turn. The morph applies once you are idle. If no handoff arrives by %s, the morph goes ahead without one.",
		srcName, pending.Target.Harness, by, pending.Target.Harness, pending.ExpiresAt.Format(time.RFC3339))
	if pending.History == "summary" {
		body = fmt.Sprintf("You will continue as %s after a large history cut. Write a concise summary of the earlier work: decisions, completed work, open issues, and next steps. The original task and latest user instructions remain pinned. Submit it with `tclaude agent morph-handoff -f <file>`, then end your turn. Deadline: %s. If no summary arrives, the morph is cancelled and you remain here.", pending.Target.Harness, pending.ExpiresAt.Format(time.RFC3339))
	}
	if pending.HandoffReason == "encrypted_compaction_summary" {
		body = "Your native compaction summary is encrypted and cannot be read by the destination harness. Write a handoff of the context you remember: original task, important decisions, completed work, open issues and next steps. Submit with `tclaude agent morph-handoff -f <file>`, then end your turn. It travels alongside the readable history tail. Deadline: " + pending.ExpiresAt.Format(time.RFC3339) + ". Without a handoff, the source remains unchanged unless the operator explicitly confirms the loss fallback."
	}
	var groupID int64
	if groups, err := db.ListGroupsForConv(convID); err == nil && len(groups) > 0 {
		groupID = groups[0].ID
	}
	if _, err := queueAgentMessage(&db.AgentMessage{
		GroupID: groupID, ToConv: convID, Subject: "Morph handoff requested", Body: body,
	}); err != nil {
		slog.Warn("morph: request handoff failed", "conv", short8(convID), "error", err)
	}
}

// handleWhoamiMorphHandoff handles POST /v1/whoami/morph/handoff: the calling
// agent submits the handoff its pending cross-harness morph is waiting for.
// It needs no permission slug: it only answers a morph someone with the
// authority to request it already requested, and only for the caller itself.
func handleWhoamiMorphHandoff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	caller, isHuman, ok := authedCaller(w, r)
	if !ok {
		return
	}
	if isHuman || caller == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "only the agent being morphed can submit its handoff")
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	// JSON escaping can grow text up to sixfold (\u003c for <), so the
	// request bound leaves room for it; the handoff itself is bounded below.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 6*morphHandoffMaxBytes+4096))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "decode handoff: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Body) == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "the handoff is empty")
		return
	}
	if len(req.Body) > morphHandoffMaxBytes {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			fmt.Sprintf("the handoff is %d bytes; keep it under %d and point at files for detail", len(req.Body), morphHandoffMaxBytes))
		return
	}
	agentID, err := db.AgentIDForConv(caller)
	if err != nil || agentID == "" {
		writeError(w, http.StatusConflict, "not_agent", "a handoff needs a stable agent identity")
		return
	}
	current, err := db.GetAgent(agentID)
	if err != nil || current == nil {
		writeError(w, http.StatusConflict, "not_agent", "a handoff needs an active agent")
		return
	}
	setAuditTargetConv(r, current.CurrentConvID)
	lock := resumeLaunchLock(current.CurrentConvID)
	lock.Lock()
	err = db.SubmitAgentMorphHandoff(current.CurrentConvID, req.Body)
	lock.Unlock()
	if errors.Is(err, db.ErrNoHandoffRequested) {
		// The same command answers an export's request for a summary.
		if submitExportSummary(agentID, req.Body) {
			setAuditDetail(r, fmt.Sprintf("submitted a %d-byte summary for an export", len(req.Body)))
			writeJSON(w, http.StatusOK, map[string]any{"result": "submitted", "detail": "summary recorded for the export; end your turn"})
			return
		}
		writeError(w, http.StatusConflict, "no_handoff_requested", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	setAuditDetail(r, fmt.Sprintf("submitted a %d-byte morph handoff", len(req.Body)))
	writeJSON(w, http.StatusOK, map[string]any{
		"result": "submitted",
		"detail": "handoff recorded; end your turn and the morph applies once you are idle",
	})
}
