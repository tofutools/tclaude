package agentd

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// durableRelaunchConfig is the validated composition of stable agent intent
// and conversation-owned resume facts. No field is sourced from a predecessor
// session row.
type durableRelaunchConfig struct {
	Harness          string
	Cwd              string
	ResumeProvenance string
	Sandbox          string
	// SandboxImplementation is independent of the per-harness Sandbox mode:
	// it decides whether the durable launch is harness-owned or wrapped by
	// tclaude's outer layer.
	SandboxImplementation string
	// HarnessBuiltinModeSource is the recorded attribution for Sandbox — which
	// resolution tier chose it at the ORIGINAL launch. Every relaunch replays it
	// alongside the mode; dropping it would let a crash recovery or a
	// reincarnation silently re-credit a group default's containment to "this
	// launch", and the durable projection would then assert that erasure.
	HarnessBuiltinModeSource    string
	TemporaryHarnessBuiltinMode bool
	NormalSandbox               string
	NormalSandboxSource         string
	NormalSSHWorkaround         bool
	Approval                    string
	ToolGovernance              string
	AutoReview                  bool
	Model                       string
	ModelProxy                  string
	Effort                      string
	AskUserQuestionTimeout      string
	RemoteControl               bool
	AutoMemory                  bool
	PeerMessaging               bool
	SSHWorkaround               bool
	ContextFeatures             map[string]string
	AutoCompactWindow           string
	ContextWindowMax            int64
	CopilotAPI                  bool
	CodexAppServer              bool
	CodexStateRoot              string
	CodexStateRootSource        string
	FastMode                    string
}

// activeSandboxImplementation returns the implementation for this process
// launch. A temporary sandbox-off override must disable both containment
// layers: replaying tclaude-layer here would turn the outer wall back on even
// though the harness-native mode is off. The durable implementation remains
// unchanged on the config so restore and clone continue to use the preserved
// normal posture.
func (c *durableRelaunchConfig) activeSandboxImplementation() string {
	if c != nil && c.TemporaryHarnessBuiltinMode {
		return string(sandboxpolicy.ImplementationHarnessBuiltin)
	}
	if c == nil {
		return ""
	}
	return c.SandboxImplementation
}

// temporarySandboxLaunchSnapshot derives the process-only policy paired with a
// temporary sandbox-off mode. Codex's raw full-access mode cannot accept any
// profile values, but still receives the launch environment, which is not
// sandbox policy; Claude Code and OpenCode can still receive plain environment
// entries, but no filesystem, network, break-glass, or agent-directory policy
// is represented as confinement while their sandbox is disabled.
func temporarySandboxLaunchSnapshot(harnessName string, stable *sandboxpolicy.Snapshot) *sandboxpolicy.Snapshot {
	if harnessName == harness.CodexName {
		omitted := sandboxpolicy.OmittedProfilesSnapshotKeepingLaunchEnvironment(stable)
		return &omitted
	}
	if stable == nil {
		return nil
	}
	unconfined := sandboxpolicy.UnconfinedLaunchSnapshot(*stable)
	return &unconfined
}

// relaunchProfileForSpawn freezes the already-resolved launch intent at an
// agent's birth. executeSpawn calls applyDefaultProfile before enrollment, so
// these values are the resolved launch choices rather than the raw request or
// a later process-row observation. SSHWorkaround is intent: each generation's
// effective network engine independently gates whether it becomes active.
func relaunchProfileForSpawn(p spawnParams) db.AgentRelaunchProfile {
	model := strings.TrimSpace(p.Model)
	contextWindowSize := int64(0)
	if harnessOrDefault(p.Harness) == harness.DefaultName {
		if strings.HasSuffix(model, "[1m]") {
			model = strings.TrimSuffix(model, "[1m]")
			contextWindowSize = oneMillionContextWindow
		}
	}
	harnessBuiltinMode := p.HarnessBuiltinMode
	sandboxImplementation := strings.TrimSpace(p.SandboxImplementation)
	if sandboxImplementation == "" {
		sandboxImplementation = string(sandboxpolicy.ImplementationHarnessBuiltin)
	}
	harnessBuiltinModeSource := p.HarnessBuiltinModeSource
	approvalPolicy := p.ApprovalPolicy
	toolGovernance := p.ToolGovernance
	autoReview := p.AutoReview
	effort := p.Effort
	askTimeout := p.AskUserQuestionTimeout
	remoteControl := p.RemoteControl
	autoMemory := p.AutoMemory
	peerMessaging := p.PeerMessaging
	sshWorkaround := p.SSHWorkaround
	// Frozen unconditionally like the value it explains — SSHWorkaround is not
	// even harness-gated here — so a snapshot can tell a curated opt-out from the
	// resolver's default instead of reading both off the same non-nil pointer.
	sshWorkaroundSource := p.SSHWorkaroundSource
	// Freeze the trim map as KNOWN intent even when it is empty: an agent
	// deliberately spawned untrimmed should stay untrimmed, and a nil here would
	// instead read as "unknown" and let a later profile edit change it.
	contextFeatures := map[string]string{}
	for slug, state := range p.ContextFeatures {
		contextFeatures[slug] = state
	}
	// Frozen as KNOWN intent for the same reason, including the empty string: an
	// agent deliberately spawned with no pinned window should keep the model's
	// own threshold across relaunches, not inherit one a later profile edit adds.
	autoCompactWindow := p.AutoCompactWindow
	configuredContextWindowMax := (*int64)(nil)
	copilotAPI := (*bool)(nil)
	copilotAPISource := (*string)(nil)
	codexAppServer := (*bool)(nil)
	codexAppServerSource := (*string)(nil)
	codexStateRoot := (*string)(nil)
	codexStateRootSource := (*string)(nil)
	fastMode := (*bool)(nil)
	fastModeAtLaunch := p.FastModeAtLaunch
	if harnessOrDefault(p.Harness) == harness.CopilotName {
		value := p.ContextWindowMax
		configuredContextWindowMax = &value
		// Frozen for a Copilot launch even when false, so a relaunch replays "this
		// agent is on send-keys" as a known posture rather than an unknown one a
		// later profile edit could fill in differently.
		api := p.CopilotAPI
		copilotAPI = &api
		// ...and the attribution beside it, because the freeze above is exactly
		// what makes the VALUE unable to say whether anyone chose it. Without this
		// the only reader that needs the difference — a from-group snapshot — has
		// to infer it from non-nil-ness, which is true for every Copilot launch
		// (TCL-1090). Recorded even when nothing spoke: "the harness default
		// decided this" is itself the fact worth keeping.
		source := p.CopilotAPISource
		copilotAPISource = &source
	}
	piDrive := (*bool)(nil)
	if harnessOrDefault(p.Harness) == harness.PiName {
		// Frozen even when false, like CopilotAPI: "this pi agent is on
		// send-keys" is a known posture a relaunch replays.
		value := p.PiDrive
		piDrive = &value
	}
	if harnessOrDefault(p.Harness) == harness.CodexName && p.FastModeSet {
		value := p.FastMode
		fastMode = &value
	}
	if harnessOrDefault(p.Harness) == harness.CodexName {
		value := p.CodexAppServer
		codexAppServer = &value
		source := p.CodexAppServerSource
		codexAppServerSource = &source
		root := p.CodexStateRoot
		codexStateRoot = &root
		rootSource := p.CodexStateRootSource
		codexStateRootSource = &rootSource
	}
	return db.AgentRelaunchProfile{
		Version:               db.RelaunchProfileVersion,
		HarnessBuiltinMode:    &harnessBuiltinMode,
		SandboxImplementation: &sandboxImplementation,
		// Frozen alongside the mode it explains: a relaunch replays both, so an
		// agent keeps naming the profile that chose its containment instead of
		// degrading to an anonymous "this launch" on its first restart.
		HarnessBuiltinModeSource:   &harnessBuiltinModeSource,
		ApprovalPolicy:             &approvalPolicy,
		ToolGovernance:             &toolGovernance,
		ApprovalAutoReview:         &autoReview,
		ModelID:                    &model,
		ModelProxy:                 &p.ModelProxy,
		Effort:                     &effort,
		ContextWindowSize:          &contextWindowSize,
		ConfiguredContextWindowMax: configuredContextWindowMax,
		CopilotAPI:                 copilotAPI,
		CopilotAPISource:           copilotAPISource,
		PiDrive:                    piDrive,
		CodexAppServer:             codexAppServer,
		CodexAppServerSource:       codexAppServerSource,
		CodexStateRoot:             codexStateRoot,
		CodexStateRootSource:       codexStateRootSource,
		FastMode:                   fastMode,
		FastModeAtLaunch:           fastModeAtLaunch,
		AskUserQuestionTimeout:     &askTimeout,
		RemoteControl:              &remoteControl,
		AutoMemory:                 &autoMemory,
		PeerMessaging:              &peerMessaging,
		SSHWorkaround:              &sshWorkaround,
		SSHWorkaroundSource:        &sshWorkaroundSource,
		ContextFeatures:            &contextFeatures,
		AutoCompactWindow:          &autoCompactWindow,
	}
}

// composeAgentRelaunchProfile overlays stable agent intent onto the
// conversation fallback one field at a time. This matters for migrated agents
// whose historical birth request captured only explicit overrides: nil means
// unknown, not an instruction to discard the last proven conversation value.
//
// The field-by-field overlay itself lives in db, because the same rule governs
// the recorded-posture read that non-daemon relaunch paths use (TCL-730); two
// copies of the list is how a field ends up carried on one path and dropped on
// the other.
func composeAgentRelaunchProfile(fallback, agent *db.AgentRelaunchProfile) *db.AgentRelaunchProfile {
	return db.ComposeAgentRelaunchProfile(fallback, agent)
}

func durableRelaunchConfigForConv(convID string) (*durableRelaunchConfig, error) {
	return durableRelaunchConfigForConvWith(convID, nil)
}

// durableRelaunchConfigForConvWith resolves the config with adjust applied to
// the agent's durable profile first, without writing it. Morph uses it to
// validate a new form before it stops the agent.
func durableRelaunchConfigForConvWith(convID string, adjust func(*db.AgentRelaunchProfile)) (*durableRelaunchConfig, error) {
	conversation, err := db.ConversationResumeProfileForConv(convID)
	if err != nil {
		return nil, fmt.Errorf("load durable conversation resume profile: %w", err)
	}
	if conversation == nil {
		if err := db.BackfillDurableRelaunchProfilesFromLatestSession(convID); err != nil {
			return nil, fmt.Errorf("backfill durable relaunch profiles: %w", err)
		}
		conversation, err = db.ConversationResumeProfileForConv(convID)
		if err != nil {
			return nil, fmt.Errorf("reload durable conversation resume profile: %w", err)
		}
		if conversation == nil {
			return nil, fmt.Errorf("durable conversation resume profile is missing")
		}
	}
	agentProfile, err := db.AgentRelaunchProfileForConv(convID)
	if err != nil {
		return nil, fmt.Errorf("load durable agent relaunch profile: %w", err)
	}
	if agentProfile == nil {
		if err := db.BackfillDurableRelaunchProfilesFromLatestSession(convID); err != nil {
			return nil, fmt.Errorf("backfill durable agent relaunch profile: %w", err)
		}
		agentProfile, err = db.AgentRelaunchProfileForConv(convID)
		if err != nil {
			return nil, fmt.Errorf("reload durable agent relaunch profile: %w", err)
		}
	}
	if agentProfile != nil && adjust != nil {
		adjust(agentProfile)
	}
	return durableRelaunchConfigFromProfiles(convID, conversation, agentProfile)
}

// durableRelaunchConfigFromProfiles validates and composes explicit profiles.
// convID only keys the historical sandbox-implementation repair; a
// cross-harness morph validates its successor's profiles here before they
// exist in the database.
func durableRelaunchConfigFromProfiles(
	convID string, conversation *db.ConversationResumeProfile, agentProfile *db.AgentRelaunchProfile,
) (*durableRelaunchConfig, error) {
	h, err := harness.Resolve(strings.TrimSpace(conversation.Harness))
	if err != nil {
		return nil, fmt.Errorf("resolve durable conversation harness %q: %w", conversation.Harness, err)
	}
	var temporaryHarnessBuiltinMode *string
	if agentProfile != nil {
		temporaryHarnessBuiltinMode = agentProfile.TemporaryHarnessBuiltinMode
	}
	// A plain tclaude conversation has no stable agent row by design. Its
	// conversation-owned fallback keeps ordinary conv/session resume working
	// after process history is pruned. Managed intent wins field-by-field; a nil
	// migrated field means unknown and retains the last proven conversation
	// value rather than replacing it with today's defaults.
	agentProfile = composeAgentRelaunchProfile(conversation.FallbackRelaunch, agentProfile)
	if agentProfile == nil {
		return nil, fmt.Errorf("durable relaunch fallback is missing")
	}

	harnessBuiltinMode, err := relaunchSandboxForProfile(agentProfile, h.Name)
	if err != nil {
		return nil, err
	}
	sandboxImplementation, err :=
		db.NormalSandboxImplementationForConv(convID, agentProfile)
	if err != nil {
		return nil, fmt.Errorf("resolve normal sandbox implementation: %w", err)
	}
	// Attribution follows the mode it explains, and only while that mode is the
	// one that was recorded: a profile whose HarnessBuiltinMode is blank falls through
	// to the harness default above, and crediting a tier with a mode it did not
	// supply is the same false attribution in the other direction.
	harnessBuiltinModeSource := ""
	if agentProfile.HarnessBuiltinModeSource != nil && strings.TrimSpace(*agentProfile.HarnessBuiltinMode) != "" {
		harnessBuiltinModeSource = harness.SanitizeSandboxChosenBy(*agentProfile.HarnessBuiltinModeSource)
	}
	normalHarnessBuiltinMode := harnessBuiltinMode
	normalHarnessBuiltinModeSource := harnessBuiltinModeSource
	if temporaryHarnessBuiltinMode != nil {
		if strings.TrimSpace(*temporaryHarnessBuiltinMode) == "" {
			return nil, fmt.Errorf("invalid temporary sandbox override: mode is empty")
		}
		harnessBuiltinMode, err = harness.ValidateHarnessBuiltinMode(h, *temporaryHarnessBuiltinMode)
		if err != nil {
			return nil, fmt.Errorf("invalid temporary sandbox override: %w", err)
		}
		harnessBuiltinModeSource = db.TemporaryHarnessBuiltinModeSource
	}

	if agentProfile.ApprovalPolicy == nil {
		return nil, fmt.Errorf("durable agent relaunch profile has unknown approval policy")
	}
	approval, err := reconstructApproval(h.Name, *agentProfile.ApprovalPolicy)
	if err != nil {
		return nil, fmt.Errorf("invalid durable approval policy: %w", err)
	}
	autoReview := false
	if agentProfile.ApprovalAutoReview != nil {
		autoReview, err = harness.ResolveAutoReview(h, *agentProfile.ApprovalAutoReview)
		if err != nil {
			return nil, fmt.Errorf("invalid durable auto-review posture: %w", err)
		}
	}
	toolGovernance := ""
	if agentProfile.ToolGovernance != nil {
		toolGovernance = strings.TrimSpace(*agentProfile.ToolGovernance)
	}
	toolGovernance, err = harness.ResolveToolGovernance(h, toolGovernance)
	if err != nil {
		return nil, fmt.Errorf("invalid durable tool-governance policy: %w", err)
	}

	modelProxy := ""
	if agentProfile.ModelProxy != nil {
		modelProxy = *agentProfile.ModelProxy
		if modelProxy == "" {
			modelProxy = "off"
		}
	}
	if modelProxy != "" && modelProxy != "off" && !h.SupportsModelProxy() {
		return nil, errors.New(h.ModelProxyRefusal())
	}
	model := ""
	if agentProfile.ModelID != nil {
		model = strings.TrimSpace(*agentProfile.ModelID)
		if h.Name == harness.DefaultName {
			model = strings.TrimSuffix(model, "[1m]")
			if model != "" && agentProfile.ContextWindowSize != nil && *agentProfile.ContextWindowSize == oneMillionContextWindow {
				model += "[1m]"
			}
		}
		if model != "" {
			model, err = h.Models.ValidateModel(model)
			if err != nil {
				// Model selection is not an authority boundary. A historical or
				// removed model must not permanently wedge the agent; omitting the
				// override delegates to the harness default without broadening
				// filesystem or approval privileges.
				model = ""
			}
		}
	}
	effort := ""
	if agentProfile.Effort != nil {
		effort = strings.TrimSpace(*agentProfile.Effort)
		if effort != "" {
			effort, err = h.Models.ValidateEffort(effort)
			if err != nil {
				effort = ""
			}
		}
	}

	if h.Name == harness.PiName && modelProxy != "" && modelProxy != "off" {
		if err := harness.ValidatePiGateway(model, strings.TrimSpace(derefString(agentProfile.Effort)), nil); err != nil {
			return nil, err
		}
	}
	if h.Name == harness.VibeName && modelProxy != "" && modelProxy != "off" {
		if _, err := harness.VibeGatewayModel(model, strings.TrimSpace(derefString(agentProfile.Effort)), convID, nil); err != nil {
			return nil, err
		}
	}
	askTimeout := ""
	if agentProfile.AskUserQuestionTimeout != nil {
		askTimeout, err = harness.ResolveAskTimeoutMode(h, *agentProfile.AskUserQuestionTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid durable AskUserQuestion timeout: %w", err)
		}
	}
	remoteControl := agentProfile.RemoteControl != nil && *agentProfile.RemoteControl
	if remoteControl && !h.CanRemoteControl() {
		remoteControl = false
	}
	autoMemory := agentProfile.AutoMemory != nil && *agentProfile.AutoMemory
	if autoMemory && !h.CanAutoMemory() {
		autoMemory = false
	}
	peerMessaging := agentProfile.PeerMessaging != nil && *agentProfile.PeerMessaging
	if peerMessaging && !h.CanPeerMessaging() {
		peerMessaging = false
	}
	// Re-resolve the recorded trims against the harness this relaunch will
	// actually use. A harness change (or a catalog entry retired since the agent
	// was born) drops the trims rather than wedging the relaunch: losing a trim
	// costs context, never correctness, so failing closed here would be the worse
	// trade.
	contextFeatures := map[string]string{}
	if agentProfile.ContextFeatures != nil && h.CanContextFeatures() {
		for slug, state := range *agentProfile.ContextFeatures {
			if _, ok := harness.LookupContextFeature(slug); !ok {
				continue
			}
			if normalized, stateErr := harness.ValidateContextFeatureState(state); stateErr == nil && normalized != "" {
				contextFeatures[slug] = normalized
			}
		}
	}

	// Re-resolve the recorded window against the harness this relaunch will
	// actually use, on the same fail-soft terms as the trims above: a harness
	// change (or a value that no longer parses) drops the pin rather than wedging
	// the relaunch. Losing the pin costs an earlier compaction, never correctness.
	autoCompactWindow := ""
	if agentProfile.AutoCompactWindow != nil {
		if resolved, acwErr := harness.ResolveAutoCompactWindow(h, *agentProfile.AutoCompactWindow); acwErr == nil {
			autoCompactWindow = resolved
		}
	}
	contextWindowMax := int64(0)
	if h.Name == harness.CopilotName && agentProfile.ConfiguredContextWindowMax != nil {
		if resolved, maxErr := harness.ResolveCopilotContextWindow(h, *agentProfile.ConfiguredContextWindowMax); maxErr == nil {
			contextWindowMax = resolved
		}
	}
	copilotAPI := false
	if agentProfile.CopilotAPI != nil {
		// Fails soft to the send-keys default: a recorded posture the resolved
		// harness cannot honour costs the relaunch its drive, never its launch.
		if resolved, apiErr := harness.ResolveCopilotAPI(h, agentProfile.CopilotAPI); apiErr == nil {
			copilotAPI = resolved
		}
	}
	codexAppServer := false
	if agentProfile.CodexAppServer != nil {
		resolved, appServerErr := harness.ResolveCodexAppServer(h, agentProfile.CodexAppServer)
		if appServerErr != nil {
			return nil, fmt.Errorf("recorded Codex app-server drive is incompatible: %w", appServerErr)
		}
		codexAppServer = resolved
	}
	codexStateRoot := ""
	codexStateRootSource := ""
	if h.Name == harness.CodexName {
		if agentProfile.CodexStateRoot == nil || strings.TrimSpace(*agentProfile.CodexStateRoot) == "" {
			// Legacy profiles predate root persistence. Preserve their historical
			// ambient behavior; every new managed launch freezes a non-empty root.
			codexStateRoot, err = harness.CodexConfigDir()
			if err != nil {
				return nil, fmt.Errorf("resolve legacy Codex state root: %w", err)
			}
			codexStateRootSource = "legacy ambient environment"
		} else {
			codexStateRoot = filepath.Clean(*agentProfile.CodexStateRoot)
			if agentProfile.CodexStateRootSource != nil {
				codexStateRootSource = strings.TrimSpace(*agentProfile.CodexStateRootSource)
			}
		}
		if !filepath.IsAbs(codexStateRoot) {
			return nil, fmt.Errorf("durable Codex state root is not absolute")
		}
	}
	fastMode := ""
	if agentProfile.FastMode != nil {
		if resolved, fastErr := harness.ResolveFastMode(h, agentProfile.FastMode); fastErr == nil {
			fastMode = resolved
		}
	}

	sshWorkaround, err := harness.ResolveSSHWorkaround(h, agentProfile.SSHWorkaround)
	if err != nil {
		return nil, fmt.Errorf("invalid durable SSH workaround posture: %w", err)
	}
	normalSSHWorkaround := sshWorkaround &&
		sshWorkaroundImplementationEligible(h.Name, normalHarnessBuiltinMode, string(sandboxImplementation))
	if !sshWorkaroundImplementationEligible(h.Name, harnessBuiltinMode, string(sandboxImplementation)) {
		sshWorkaround = false
	}

	return &durableRelaunchConfig{
		Harness:                     h.Name,
		Cwd:                         strings.TrimSpace(conversation.Cwd),
		ResumeProvenance:            conversation.ResumeProvenance,
		Sandbox:                     harnessBuiltinMode,
		SandboxImplementation:       string(sandboxImplementation),
		HarnessBuiltinModeSource:    harnessBuiltinModeSource,
		TemporaryHarnessBuiltinMode: temporaryHarnessBuiltinMode != nil,
		NormalSandbox:               normalHarnessBuiltinMode,
		NormalSandboxSource:         normalHarnessBuiltinModeSource,
		NormalSSHWorkaround:         normalSSHWorkaround,
		Approval:                    approval,
		ToolGovernance:              toolGovernance,
		AutoReview:                  autoReview,
		Model:                       model,
		ModelProxy:                  modelProxy,
		Effort:                      effort,
		AskUserQuestionTimeout:      askTimeout,
		RemoteControl:               remoteControl,
		AutoMemory:                  autoMemory,
		PeerMessaging:               peerMessaging,
		SSHWorkaround:               sshWorkaround,
		ContextFeatures:             contextFeatures,
		AutoCompactWindow:           autoCompactWindow,
		ContextWindowMax:            contextWindowMax,
		CopilotAPI:                  copilotAPI,
		CodexAppServer:              codexAppServer,
		CodexStateRoot:              codexStateRoot,
		CodexStateRootSource:        codexStateRootSource,
		FastMode:                    fastMode,
	}, nil
}
