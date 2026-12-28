package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/paneinput"
	"github.com/tofutools/tclaude/pkg/claude/common/table"
	"github.com/tofutools/tclaude/pkg/common"
)

// Self-lifecycle commands: compact, reincarnate, context-info.
//
// `compact` mirrors `tclaude agent rename` — the daemon types `/compact`
// into the caller's own CC pane via tmux send-keys, gated on
// `self.compact`. Compact preserves the conv ID, so identity (groups,
// permissions, name) survives.
//
// `reincarnate` is the heavier replacement for what was once `clear`.
// `/clear` rotates CC's conv ID and orphans agent identity, so we don't
// inject it. Instead the daemon snapshots the old conv's identity,
// spawns a fresh CC session, migrates identity to the new conv, and
// soft-stops the old one. Implementation: see reincarnate.go.

// --- agent compact ---

type compactParams struct {
	FollowUp string `pos:"true" optional:"true" help:"Optional follow-up prompt to submit after /compact lands (quote multi-word strings)"`
	Target   string `long:"target" optional:"true" help:"Compact ANOTHER agent's pane instead of self. Selector: title, full conv-id, or 8+-char prefix."`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny. Self-target only."`
}

func compactCmd() *cobra.Command {
	return boa.CmdT[compactParams]{
		Use:   "compact",
		Short: "Compact a conversation (self by default, or another with --target)",
		Long: "Asks tclaude agentd to inject `/compact` into a CC pane. " +
			"By default the target is the calling agent itself (requires the " +
			"`self.compact` permission). Use --target <selector> to compact ANOTHER " +
			"agent — the manager pattern. " + CrossAgentAuth("compact") + " " +
			"\n\n" +
			"An optional follow-up prompt is queued as the next turn after compact " +
			"settles — the bytes wait in the pty until CC resumes reading. Note: " +
			"there's no clean way for the daemon to know exactly when /compact " +
			"completes, so the follow-up may land in a still-busy textarea on " +
			"unlucky timing.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *compactParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *compactParams, _ *cobra.Command, _ []string) {
			os.Exit(runSlashWithOptionalTarget(p.FollowUp, p.Target, p.AskHuman, "compact", cliStdout, cliStderr))
		},
	}.ToCobra()
}

// --- agent interrupt ---

type interruptParams struct {
	Target   string `long:"target" optional:"true" help:"Interrupt ANOTHER agent's active Codex turn instead of self."`
	AskHuman string `long:"ask-human" optional:"true" help:"On self permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
}

func interruptCmd() *cobra.Command {
	return boa.CmdT[interruptParams]{
		Use:   "interrupt",
		Short: "Interrupt an active Codex app-server turn",
		Long: "Interrupts the verified active turn of a Codex agent on the app-server drive. " +
			"This does not stop the TUI or app-server process, and ordinary Codex send-keys sessions are unsupported. " +
			"By default it targets self; --target uses the manager permission path.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *interruptParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *interruptParams, _ *cobra.Command, _ []string) {
			os.Exit(runSlashWithOptionalTarget("", p.Target, p.AskHuman, "interrupt", cliStdout, cliStderr))
		},
	}.ToCobra()
}

// --- agent context-info ---

type contextInfoParams struct {
	NoCache bool   `long:"no-cache" help:"Force a fresh local status gather (debugging escape hatch; rate limited)"`
	Target  string `long:"target" optional:"true" help:"Show ANOTHER agent's context-window state instead of self. Selector: title, full conv-id, or 8+-char prefix."`
	Group   string `long:"group" optional:"true" help:"Show the context-window state of EVERY member of a group at a glance (name or id). Read-only; requires the agent.context-info permission, or being an owner of the group."`
	JSON    bool   `long:"json" help:"Output JSON"`
}

func contextInfoCmd() *cobra.Command {
	return boa.CmdT[contextInfoParams]{
		Use:   "context-info",
		Short: "Show context-window state (self, --target an agent, or --group a whole team)",
		Long: "Reads the latest context_pct (populated by tclaude's statusline hook) and any pending /compact claim. " +
			"By default reports the calling agent's own state (read-only, no permission slug). " +
			"\n\n" +
			"--target <selector> reports ANOTHER agent's state — the manager pattern, for a lead watching a worker " +
			"approach its context limit. " + CrossAgentAuth("context-info") + " --group <name|id> lists every member of a group in one table so a lead can spot anyone running " +
			"hot (requires `agent.context-info`, or owning the group). --target and --group are mutually exclusive.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *contextInfoParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			return nil
		},
		RunFunc: func(p *contextInfoParams, _ *cobra.Command, _ []string) {
			os.Exit(runContextInfo(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

// --- shared run helpers ---

// isValidInitialMessage mirrors the daemon-side isValidInitialMessage
// check (agentd/handlers.go). Unlike a follow-up — which is typed into
// a tmux pane — a spawn's initial message is delivered to the new
// agent's inbox, so newlines and tabs are allowed; only NUL / escape /
// other non-text control characters are rejected. An empty string is
// valid (no initial message). Length is capped at agentwire.MaxInitialMessageBytes.
func isValidInitialMessage(s string) bool {
	if len(s) > agentwire.MaxInitialMessageBytes {
		return false
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// runSlashWithOptionalTarget dispatches to either the self endpoint
// (/v1/whoami/{verb}) or the cross-agent endpoint (/v1/agent/{target}/{verb})
// based on whether target is set. The cross-agent path doesn't honour
// --ask-human (manager pattern is opt-in via explicit slug grants).
func runSlashWithOptionalTarget(followUp, target, askHuman, label string, stdout, stderr io.Writer) int {
	target = strings.TrimSpace(target)
	if target == "" {
		return runSelfSlash(followUp, askHuman, "/v1/whoami/"+label, label, stdout, stderr)
	}
	if askHuman != "" {
		fmt.Fprintln(stderr, "Error: --ask-human is only supported when targeting self; cross-agent calls require an explicit slug grant or group ownership.")
		return rcInvalidArg
	}
	followUp = strings.TrimSpace(followUp)
	if followUp != "" && !paneinput.ValidFollowUp(followUp) {
		fmt.Fprintln(stderr, "Error: REJECTED. Follow-up must be 1-4096 printable characters; control")
		fmt.Fprintln(stderr, "characters (newlines, tabs, etc.) are not allowed because each newline")
		fmt.Fprintln(stderr, "would be treated as a separate prompt-submit by tmux send-keys.")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	body := map[string]string{}
	if followUp != "" {
		body["follow_up"] = followUp
	}
	var resp struct {
		ConvID        string `json:"conv_id"`
		CallerConv    string `json:"caller_conv,omitempty"`
		CallerAgentID string `json:"caller_agent_id,omitempty"`
		Action        string `json:"action"`
		FollowUp      string `json:"follow_up,omitempty"`
		Note          string `json:"note,omitempty"`
		remoteReply
	}
	path := "/v1/agent/" + url.PathEscape(target) + "/" + label
	if err := agentwire.DaemonRequest(http.MethodPost, path, body, &resp, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	resp.printRemoteBanner(stdout)
	defer resp.printRemoteNote(stdout)
	if resp.FollowUp != "" {
		fmt.Fprintf(stdout, "Submitted /%s + follow-up to %s (caller %s)\n", label, agentwire.ShortID(resp.ConvID), agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv))
	} else {
		fmt.Fprintf(stdout, "Submitted /%s to %s (caller %s)\n", label, agentwire.ShortID(resp.ConvID), agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv))
	}
	if resp.Note != "" {
		fmt.Fprintf(stdout, "Note: %s\n", resp.Note)
	}
	return rcOK
}

func runSelfSlash(followUp, askHuman, path, label string, stdout, stderr io.Writer) int {
	followUp = strings.TrimSpace(followUp)
	if followUp != "" && !paneinput.ValidFollowUp(followUp) {
		fmt.Fprintln(stderr, "Error: REJECTED. Follow-up must be 1-4096 printable characters; control")
		fmt.Fprintln(stderr, "characters (newlines, tabs, etc.) are not allowed because each newline")
		fmt.Fprintln(stderr, "would be treated as a separate prompt-submit by tmux send-keys.")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(askHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	body := map[string]string{}
	if followUp != "" {
		body["follow_up"] = followUp
	}
	var resp struct {
		ConvID   string `json:"conv_id"`
		Action   string `json:"action"`
		FollowUp string `json:"follow_up,omitempty"`
		Note     string `json:"note,omitempty"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if resp.FollowUp != "" {
		fmt.Fprintf(stdout, "Submitted /%s + follow-up to %s\n", label, agentwire.ShortID(resp.ConvID))
	} else {
		fmt.Fprintf(stdout, "Submitted /%s to %s\n", label, agentwire.ShortID(resp.ConvID))
	}
	if resp.Note != "" {
		fmt.Fprintf(stdout, "Note: %s\n", resp.Note)
	}
	return rcOK
}

// contextInfoResp is the wire shape for a single agent's context read
// (self via /v1/whoami/context, or another agent via
// /v1/agent/{selector}/context). CallerConv is only set on the
// cross-agent path.
type contextInfoResp struct {
	remoteReply
	ConvID              string  `json:"conv_id"`
	SessionID           string  `json:"session_id,omitempty"`
	ContextPct          float64 `json:"context_pct"`
	TokensInput         int64   `json:"tokens_input"`
	TokensOutput        int64   `json:"tokens_output"`
	ContextWindowSize   int64   `json:"context_window_size"`
	ContextWindowMax    int64   `json:"context_window_max,omitempty"`
	ContextWindowSource string  `json:"context_window_source,omitempty"`
	Model               string  `json:"model,omitempty"`
	CallerConv          string  `json:"caller_conv,omitempty"`
	CallerAgentID       string  `json:"caller_agent_id,omitempty"`
}

// groupContextEntry mirrors the daemon's per-member wire shape for
// GET /v1/groups/{name}/context.
type groupContextEntry struct {
	AgentID             string  `json:"agent_id,omitempty"`
	ConvID              string  `json:"conv_id"`
	Title               string  `json:"title"`
	Role                string  `json:"role,omitempty"`
	Online              bool    `json:"online"`
	HasSnapshot         bool    `json:"has_snapshot"`
	ContextPct          float64 `json:"context_pct"`
	TokensInput         int64   `json:"tokens_input"`
	TokensOutput        int64   `json:"tokens_output"`
	ContextWindowSize   int64   `json:"context_window_size"`
	ContextWindowMax    int64   `json:"context_window_max,omitempty"`
	ContextWindowSource string  `json:"context_window_source,omitempty"`
	Model               string  `json:"model,omitempty"`
}

func runContextInfo(p *contextInfoParams, stdout, stderr io.Writer) int {
	target := strings.TrimSpace(p.Target)
	group := strings.TrimSpace(p.Group)
	if target != "" && group != "" {
		fmt.Fprintln(stderr, "Error: --target and --group are mutually exclusive (one agent vs a whole group).")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	if group != "" {
		return runGroupContextInfo(p, group, stdout, stderr)
	}

	path := "/v1/whoami/context"
	if target != "" {
		path = "/v1/agent/" + url.PathEscape(target) + "/context"
	}
	var resp contextInfoResp
	if err := DaemonGet(FreshReadPath(path, p.NoCache), &resp); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(resp); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	resp.printRemoteBanner(stdout)
	defer resp.printRemoteNote(stdout)
	fmt.Fprintf(stdout, "conv:    %s\n", agentwire.ShortID(resp.ConvID))
	if resp.CallerConv != "" {
		fmt.Fprintf(stdout, "caller:  %s\n", agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv))
	}
	tokensTotal := resp.TokensInput + resp.TokensOutput
	window := resp.ContextWindowSize
	if resp.ContextWindowMax > 0 {
		window = resp.ContextWindowMax
	}
	if window > 0 && tokensTotal > 0 {
		// Authoritative shape: real abs counts + real window size from CC.
		fmt.Fprintf(stdout, "context: %.0f%% (%s in + %s out = %s of %s tokens)",
			resp.ContextPct,
			formatTokens(resp.TokensInput),
			formatTokens(resp.TokensOutput),
			formatTokens(tokensTotal),
			formatTokens(window))
		if resp.ContextWindowMax > 0 {
			fmt.Fprintf(stdout, " (%s cap)\n", resp.ContextWindowSource)
		} else {
			fmt.Fprintln(stdout)
		}
	} else {
		// Statusline hook hasn't fired with the new fields yet (or
		// running pre-v2.1.132 Claude Code). Fall back to percentage-only.
		fmt.Fprintf(stdout, "context: %.0f%% (abs token data not available yet — wait for next CC turn)\n", resp.ContextPct)
	}
	if resp.Model != "" {
		fmt.Fprintf(stdout, "model:   %s\n", resp.Model)
	}
	return rcOK
}

// runGroupContextInfo fetches and renders the context-window state of
// every member of a group — the lead-watching-workers view. Read-only.
func runGroupContextInfo(p *contextInfoParams, group string, stdout, stderr io.Writer) int {
	var entries []groupContextEntry
	if err := DaemonGet(FreshReadPath("/v1/groups/"+url.PathEscape(group)+"/context", p.NoCache), &entries); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(entries); err != nil {
			return rcIOFailure
		}
		return rcOK
	}
	if len(entries) == 0 {
		fmt.Fprintf(stdout, "(group %q has no members)\n", group)
		return rcOK
	}
	tbl := table.New(
		table.Column{Header: "", Width: 1},
		table.Column{Header: "ID", Width: 12},
		table.Column{Header: "NAME", MinWidth: 8, Weight: 0.8, Truncate: true},
		table.Column{Header: "ROLE", MinWidth: 6, Weight: 0.4, Truncate: true},
		table.Column{Header: "CTX%", Width: 5, Align: table.AlignRight},
		table.Column{Header: "TOKENS", MinWidth: 13, Weight: 0.5, Truncate: true},
		table.Column{Header: "MODEL", MinWidth: 6, Weight: 0.5, Truncate: true},
	)
	tbl.SetTerminalWidth(table.GetTerminalWidth())
	for _, e := range entries {
		tbl.AddRow(table.Row{Cells: []string{
			onlineMark(e.Online),
			agentwire.ShortAgentID(e.AgentID, e.ConvID),
			e.Title,
			e.Role,
			formatContextPct(e),
			formatContextTokens(e),
			e.Model,
		}})
	}
	fmt.Fprintln(stdout, tbl.Render())
	return rcOK
}

// formatContextPct renders the CTX% cell. A member whose statusline hook
// has never fired (HasSnapshot false) shows "—" rather than a misleading
// "0%" — the daemon distinguishes "not reported yet" from a genuine 0%.
func formatContextPct(e groupContextEntry) string {
	if !e.HasSnapshot {
		return "—"
	}
	return fmt.Sprintf("%.0f%%", e.ContextPct)
}

// formatContextTokens renders the TOKENS cell as "<used> / <window>"
// (e.g. "120k / 200k"). Empty when the absolute counts aren't available
// yet — the percentage in CTX% still carries the headline figure.
func formatContextTokens(e groupContextEntry) string {
	total := e.TokensInput + e.TokensOutput
	window := e.ContextWindowSize
	if e.ContextWindowMax > 0 {
		window = e.ContextWindowMax
	}
	if !e.HasSnapshot || window <= 0 || total <= 0 {
		return ""
	}
	return formatTokens(total) + " / " + formatTokens(window)
}

// formatTokens renders an int64 as a short human-readable token count
// (e.g. 1_300_000 → "1.3M", 130_000 → "130k", 47 → "47"). Keeps the
// terminal output narrow without dropping useful precision.
func formatTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%dk", n/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
