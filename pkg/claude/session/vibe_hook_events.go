package session

import (
	"encoding/json"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// vibeHookEventNames maps Mistral Vibe's hook event names, sent by tclaude's
// Vibe plugin (harness/vibeplugin), onto the Claude Code vocabulary the rest
// of the callback speaks. Vibe's payload is otherwise close to the same
// snake_case shape (session_id, transcript_path, cwd, hook_event_name,
// prompt, tool_name, tool_input, notification_type, message, source, reason,
// model).
//
// Vibe's names are lowercase snake_case, which no other harness emits, so the
// mapping is decided from the payload alone, as Gemini's is. post_llm has no
// Claude Code counterpart and keeps its name: it carries the context use, and
// ends an approval or question wait (applyHookEvent).
var vibeHookEventNames = map[string]string{
	"session_start": "SessionStart",
	"pre_agent":     "UserPromptSubmit",
	"pre_tool":      "PreToolUse",
	"post_tool":     "PostToolUse",
	"post_agent":    "Stop",
	"notification":  "Notification",
	"session_end":   "SessionEnd",
}

const vibePostLLMEvent = "post_llm"

// vibeNativeHookEvent is the way back from a translated event name.
func vibeNativeHookEvent(name string) string {
	if name == "PostToolUseFailure" {
		return "post_tool"
	}
	for native, translated := range vibeHookEventNames {
		if name == translated {
			return native
		}
	}
	return name
}

// vibeNotificationTypes maps the notifications the plugin forwards. An
// approval is Claude Code's permission prompt and a question its elicitation
// dialog. A failed turn ends no post_agent, so it settles idle rather than
// leaving the turn working. Vibe reports nothing for an interrupted turn: it
// stays as it was until the next prompt.
//
// Vibe runs pre_tool before it asks for approval and reports nothing when
// the human grants it, so an approved tool shows the approval wait until the
// tool finishes (post_tool). Notification hooks run in the background and
// may land after a later event; the next event settles that.
var vibeNotificationTypes = map[string]string{
	"approval_requested": "permission_prompt",
	"question_asked":     "elicitation_dialog",
	"turn_failed":        "idle_prompt",
}

// vibeSessionStartSources maps session_start's source. A fork continues in
// the same pane under a new session id, which is what a resume to another
// conversation is.
var vibeSessionStartSources = map[string]string{
	"startup": "startup",
	"resume":  "resume",
	"clear":   "clear",
	"fork":    "resume",
}

// vibeSessionEndReasons maps session_end's reason. Only exit is the process
// going away; clear and other close a session the same process replaces.
var vibeSessionEndReasons = map[string]string{
	"exit":  "prompt_input_exit",
	"clear": "clear",
	"other": "resume",
}

// isVibeHookEvent reports whether name is one of Vibe's own event names.
func isVibeHookEvent(name string) bool {
	_, ok := vibeHookEventNames[name]
	return ok || name == vibePostLLMEvent
}

// normalizeVibeHookEvent rewrites a Vibe hook payload into tclaude's
// vocabulary in place. raw is the undecoded payload, for the fields whose
// names differ. Payloads from every other harness pass through untouched,
// and so does one already translated, as a brokered payload is when agentd
// decodes it again.
func normalizeVibeHookEvent(input *HookCallbackInput, raw []byte) {
	if input == nil || !isVibeHookEvent(input.HookEventName) {
		return
	}
	var extra struct {
		ToolStatus   string `json:"tool_status"`
		ResponseText string `json:"response_text"`
		Usage        *struct {
			TotalTokens int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(raw, &extra)

	// Vibe's transcript_path names the session's store directory, which
	// does not exist until the first message is saved. tclaude reads that
	// field as a conversation file, so Vibe sends none.
	input.TranscriptPath = ""

	// Vibe qualifies a tool with its provider (file_system.bash); the
	// status shows the tool.
	if i := strings.LastIndexByte(input.ToolName, '.'); i >= 0 {
		input.ToolName = input.ToolName[i+1:]
	}
	native := input.HookEventName
	input.NativeHookEvent = native
	switch native {
	case vibePostLLMEvent:
		// The call's total is what the context holds once it returns.
		if extra.Usage != nil && extra.Usage.TotalTokens > 0 {
			tokens := extra.Usage.TotalTokens
			input.PiContext = &PiContext{Tokens: &tokens}
		}
		return
	case "post_tool":
		if extra.ToolStatus == "failure" {
			input.HookEventName = "PostToolUseFailure"
			return
		}
	case "post_agent":
		if input.LastAssistantMessage == "" {
			input.LastAssistantMessage = extra.ResponseText
		}
	case "notification":
		input.NotificationType = vibeNotificationTypes[input.NotificationType]
		if input.NotificationType == "permission_prompt" && input.Message == "" && input.ToolName != "" {
			input.Message = "approval: " + input.ToolName
		}
	case "session_start":
		input.Source = vibeSessionStartSources[input.Source]
	case "session_end":
		reason, ok := vibeSessionEndReasons[input.Reason]
		if !ok {
			reason = "resume"
		}
		input.Reason = reason
	}
	input.HookEventName = vibeHookEventNames[native]
}

// VibeSpend is a Vibe session's total as tclaude stores it. Vibe doesn't say
// whether a plan or the API pays, so the cost is always what it would have
// cost, never money spent.
func VibeSpend(u harness.VibeUsage) db.SessionSpend {
	return db.SessionSpend{
		CostUSD: u.CostUSD, Virtual: true, InputTokens: u.InputTokens,
		OutputTokens: u.OutputTokens, CacheReadTokens: u.CachedTokens,
	}
}

// enrichVibeHookContext completes a Vibe post_llm with what Vibe keeps in its
// session store and hooks do not carry: the context limits and the active
// model, which can change mid-session. It runs in the pane's own callback,
// before any brokering, so it reads the store the pane's Vibe writes. The
// percentage is of the point where Vibe compacts, as the meter is for Claude
// Code under a pinned window; the stored window stays the model's own.
// Without a snapshot yet (a session's first call) the context use is
// dropped, and the next call reports it.
func enrichVibeHookContext(input *HookCallbackInput) {
	if input != nil && (input.NativeHookEvent == "pre_agent" || input.NativeHookEvent == "session_end") {
		// Saved by now: the turns before this prompt, or the whole session.
		if usage, err := harness.ReadVibeUsage(input.ConvID); err == nil {
			spend := VibeSpend(usage)
			input.PiUsage = &PiUsage{
				CostUSD: spend.CostUSD, Subscription: spend.Virtual, InputTokens: spend.InputTokens,
				OutputTokens: spend.OutputTokens, CacheReadTokens: spend.CacheReadTokens,
			}
		}
		if input.NativeHookEvent == "pre_agent" {
			if count, err := harness.ReadVibeCompactions(input.ConvID); err == nil {
				input.VibeCompactions = &count
			}
		}
		return
	}
	if input == nil || input.HookEventName != vibePostLLMEvent || input.PiContext == nil {
		return
	}
	c := input.PiContext
	if c.ContextWindow != nil || c.Tokens == nil || *c.Tokens <= 0 {
		return
	}
	snap, err := harness.ReadVibeSnapshot(input.ConvID)
	if err != nil || snap.ContextWindow <= 0 {
		input.PiContext = nil
		return
	}
	if input.Model == "" {
		input.Model = snap.Model
	}
	window := snap.ContextWindow
	effective := harness.EffectiveContextWindow(window, snap.CompactAt)
	pct := min(float64(*c.Tokens)/float64(effective)*100, 100)
	c.ContextWindow = &window
	c.Percent = &pct
}
