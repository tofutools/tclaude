package session

import (
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// typedResumeField is one launch flag whose value, typed at a resume, becomes
// the agent's explicit value: the launchspec field key and the spawn request
// field it is recorded under, as a spawn records the same choice.
type typedResumeField struct {
	flag, key, field string
	// value is what the launch resolved the flag to.
	value func(launchSettleInput) any
}

// typedResumeFields covers every flag a resume carries over
// (launchCarryoverFields) and the two the harness remembers itself, model and
// effort. --permission-profile is the sandbox choice in its other spelling.
var typedResumeFields = []typedResumeField{
	{"model", "model", "Model", func(in launchSettleInput) any { return in.model }},
	{"effort", "effort", "Effort", func(in launchSettleInput) any { return in.effort }},
	{"model-proxy", "model_proxy", "ModelProxy", func(in launchSettleInput) any { return in.params.ModelProxy }},
	{"sandbox", "sandbox_mode", "HarnessBuiltinMode", func(in launchSettleInput) any { return in.state.HarnessBuiltinMode }},
	{"permission-profile", "sandbox_mode", "HarnessBuiltinMode", func(in launchSettleInput) any { return in.state.HarnessBuiltinMode }},
	{"sandbox-impl", "sandbox_implementation", "SandboxImplementation", func(in launchSettleInput) any { return in.state.SandboxImplementation }},
	{"ask-for-approval", "approval", "ApprovalPolicy", func(in launchSettleInput) any { return in.state.ApprovalPolicy }},
	{"auto-review", "auto_review", "AutoReview", func(in launchSettleInput) any { return in.state.ApprovalAutoReview }},
	{"tools", "tools", "ToolGovernance", func(in launchSettleInput) any { return in.params.ToolGovernance }},
	{"ask-user-question-timeout", "ask_timeout", "AskUserQuestionTimeout", func(in launchSettleInput) any { return in.state.AskUserQuestionTimeout }},
	{"remote-control", "remote_control", "RemoteControl", func(in launchSettleInput) any { return in.remoteControl }},
	{"auto-memory", "auto_memory", "AutoMemory", func(in launchSettleInput) any { return in.autoMemory }},
	{"peer-messaging", "peer_messaging", "PeerMessaging", func(in launchSettleInput) any { return in.params.PeerMessaging }},
	{"context-features", "context_features", "ContextFeatures", func(in launchSettleInput) any {
		if in.contextFeatures == nil {
			return map[string]string{}
		}
		return in.contextFeatures
	}},
	{"auto-compact-window", "context_window", "AutoCompactWindow", func(in launchSettleInput) any { return in.autoCompactWindow }},
	{"context-window-max", "context_window", "ContextWindowMax", func(in launchSettleInput) any { return in.params.ContextWindowMax }},
	{"copilot-api", "harness_drives", "CopilotAPI", func(in launchSettleInput) any { return in.params.CopilotAPI }},
	{"codex-app-server", "harness_drives", "CodexAppServer", func(in launchSettleInput) any { return in.params.CodexAppServer }},
	{"fast-mode", "fast_mode", "FastMode", func(in launchSettleInput) any { return in.params.FastMode }},
}

// recordTypedResumeFlags makes the launch flags a person typed on a resume the
// agent's explicit values (docs/launch-resolution.md), so neither a group
// policy nor a re-applied spawn profile replaces them at a later relaunch. A
// value carried over from the record was not typed and is left as it was.
//
// Best-effort like RecordLaunchPosture: the pane already runs with the values.
func recordTypedResumeFlags(in launchSettleInput) {
	if strings.TrimSpace(in.params.Resume) == "" || in.params.ManagedLaunch {
		return
	}
	convID := in.state.ConvID
	values := map[string]db.ExplicitLaunchValue{}
	for _, f := range typedResumeFields {
		if !in.params.typedLaunchFlags.has(f.flag) {
			continue
		}
		raw, err := json.Marshal(f.value(in))
		if err != nil {
			slog.Warn("resume: failed to record a typed launch flag", "flag", f.flag, "error", err)
			continue
		}
		value, ok := values[f.key]
		if !ok {
			value.Fields = map[string]json.RawMessage{}
		}
		value.Fields[f.field] = raw
		values[f.key] = value
	}
	if len(values) == 0 {
		return
	}
	recorded, err := db.RecordAgentExplicitAtResume(convID, values, time.Now())
	if err != nil {
		slog.Warn("resume: failed to record the typed launch flags as explicit", "conv_id", convID, "error", err)
		return
	}
	// No session column holds the tools, so a typed value is stored here for
	// the next relaunch.
	if recorded && in.params.typedLaunchFlags.has("tools") {
		if err := db.SetAgentToolGovernanceForConv(convID, in.params.ToolGovernance); err != nil {
			slog.Warn("resume: failed to store the typed tools", "conv_id", convID, "error", err)
		}
	}
}
