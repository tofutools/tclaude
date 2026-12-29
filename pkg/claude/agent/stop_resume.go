package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent stop <selector>` and `tclaude agent resume <selector>`
// — single-conv variants of the bulk `groups stop` / `groups resume`.
// Useful when a manager agent (or human) wants to act on one
// subordinate without affecting the rest of a group.
//
// No self path: an agent can already stop itself by typing `/exit`
// directly in its own CC pane; the daemon-routed verb is only
// interesting when the target is a DIFFERENT conv. So both verbs
// require a positional selector.
//
// Auth: CrossAgentAuth("stop") / CrossAgentAuth("resume"); the agent.*
// slugs are not default-granted. Same shape as agent.compact /
// agent.rename / agent.reincarnate.

type stopParams struct {
	Selector string `pos:"true" help:"Target conv: title, full conv-id, or 8+-char prefix"`
	Force    bool   `long:"force" short:"f" help:"Skip the soft /exit and kill the pane at once (drops unsubmitted input)"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func stopCmd() *cobra.Command {
	return boa.CmdT[stopParams]{
		Use:   "stop",
		Short: "Stop another agent's tmux session",
		Long: "Soft-stops the target agent's tmux pane by injecting `/exit`. " +
			"A target that does not exit escalates through pane kill, SIGTERM and SIGKILL. " +
			"--force skips the soft exit and kills the pane at once, with SIGTERM and SIGKILL following " +
			"in the background if the pane does not go — last resort, " +
			"drops any unsubmitted input the agent hadn't sent yet. " +
			"\n\n" +
			"Idempotent: agents already offline come back as " +
			"`skipped:already_offline`. " +
			"\n\n" +
			"Auth: " + CrossAgentAuth("stop") + " The single-conv variant of " +
			"`tclaude agent groups stop`.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *stopParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Selector).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *stopParams, _ *cobra.Command, _ []string) {
			os.Exit(runStop(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runStop(p *stopParams, stdout, stderr io.Writer) int {
	selector := strings.TrimSpace(p.Selector)
	if selector == "" {
		fmt.Fprintln(stderr, "Error: a target selector is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	path := "/v1/agent/" + url.PathEscape(selector) + "/stop"
	if p.Force {
		path += "?force=1"
	}
	var resp struct {
		ConvID        string `json:"conv_id"`
		CallerConv    string `json:"caller_conv,omitempty"`
		CallerAgentID string `json:"caller_agent_id,omitempty"`
		Action        string `json:"action"`
		Detail        string `json:"detail,omitempty"`
		TmuxSession   string `json:"tmux_session,omitempty"`
		remoteReply
	}
	if err := agentwire.DaemonRequest(http.MethodPost, path, nil, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	resp.printRemoteBanner(stdout)
	fmt.Fprintf(stdout, "%s: %s\n", agentwire.ShortID(resp.ConvID), resp.Action)
	resp.printRemoteNote(stdout)
	if resp.TmuxSession != "" {
		fmt.Fprintf(stdout, "  tmux: %s\n", resp.TmuxSession)
	}
	if resp.Detail != "" {
		fmt.Fprintf(stdout, "  detail: %s\n", resp.Detail)
	}
	if resp.CallerConv != "" {
		fmt.Fprintf(stdout, "  called by: %s\n", agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv))
	}
	return rcOK
}

type resumeParams struct {
	Selector    string `pos:"true" help:"Target conv: title, full conv-id, or 8+-char prefix"`
	RecreateDir bool   `long:"recreate-dir" help:"If the agent's recorded launch directory was deleted, recreate it empty so the agent can start (otherwise resume reports missing_cwd and does nothing)"`
	StartFolder string `long:"start-folder" optional:"true" help:"Start the agent in this folder although its start folder leads elsewhere now. It has to be the very folder that the resume names. Only the operator's counts"`
	SendKeys    bool   `long:"send-keys" help:"Explicitly move a stopped Codex app-server agent back to the compatibility tmux send-keys drive before resuming. This durable rollback requires a direct human call or --ask-human approval."`
	AskHuman    string `long:"ask-human" optional:"true" help:"On permission denial or stopped-target provenance recovery, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny."`
}

func resumeCmd() *cobra.Command {
	return boa.CmdT[resumeParams]{
		Use:   "resume",
		Short: "Resume another agent into a fresh tmux session",
		Long: "Spawns `tclaude session new -r <conv> -d --global` for the target " +
			"conv if it isn't already online, attaching it to a fresh tmux " +
			"pane. Lands the agent in the physical cwd recorded in durable " +
			"resume provenance for its last session. " +
			"\n\n" +
			"Idempotent: agents already online come back as " +
			"`skipped:already_online`. " +
			"\n\n" +
			"If that recorded launch directory was deleted since the agent last " +
			"ran, resume reports `error:missing_cwd` and does nothing (spawning " +
			"into a vanished cwd would wedge the agent at startup). Re-run with " +
			"`--recreate-dir` to recreate the directory empty and start the agent. " +
			"If its start folder leads elsewhere now, through a link that wasn't there, " +
			"you're shown both folders and asked; `--start-folder` answers beforehand. " +
			"Malformed, missing, or changed provenance also fails closed; a direct " +
			"human resume or an approved `--ask-human` request may recapture it. " +
			"\n\n" +
			"Auth: " + CrossAgentAuth("resume") + " The single-conv variant of " +
			"`tclaude agent groups resume`.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *resumeParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Selector).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *resumeParams, _ *cobra.Command, _ []string) {
			os.Exit(runResume(p, newStartFolderPrompt(os.Stdin, cliStderr), cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runResume(p *resumeParams, prompt startFolderPrompt, stdout, stderr io.Writer) int {
	selector := strings.TrimSpace(p.Selector)
	if selector == "" {
		fmt.Fprintln(stderr, "Error: a target selector is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, err := ParseAskHuman(p.AskHuman)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	query := url.Values{}
	if p.RecreateDir {
		query.Set("recreate", "1")
	}
	if p.SendKeys {
		query.Set("send_keys", "1")
	}
	if p.StartFolder != "" {
		query.Set("start_folder", filepath.Clean(p.StartFolder))
	}
	path := "/v1/agent/" + url.PathEscape(selector) + "/resume"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var resp struct {
		ConvID        string             `json:"conv_id"`
		CallerConv    string             `json:"caller_conv,omitempty"`
		CallerAgentID string             `json:"caller_agent_id,omitempty"`
		Action        string             `json:"action"`
		Detail        string             `json:"detail,omitempty"`
		Warnings      []string           `json:"warnings,omitempty"`
		Changes       []string           `json:"changes,omitempty"`
		StartFolder   *startFolderChange `json:"start_folder,omitempty"`
		remoteReply
	}
	if err := agentwire.DaemonRequest(http.MethodPost, path, nil, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	resp.printRemoteBanner(stdout)
	if change := resp.StartFolder; change != nil && change.Decide {
		question := session.StartFolderQuestion{Who: selector, Was: change.Was, Now: change.Now,
			Again: "tclaude agent resume " + session.ShellPath(selector)}
		if !question.Ask(prompt.in, prompt.terminal, prompt.out) {
			return rcAuth
		}
		again := *p
		again.StartFolder = change.Now
		return runResume(&again, prompt, stdout, stderr)
	}
	fmt.Fprintf(stdout, "%s: %s\n", agentwire.ShortID(resp.ConvID), resp.Action)
	resp.printRemoteNote(stdout)
	if resp.Detail != "" {
		fmt.Fprintf(stdout, "  detail: %s\n", resp.Detail)
	}
	for _, warning := range resp.Warnings {
		fmt.Fprintf(stdout, "  Warning: %s\n", warning)
	}
	for _, change := range resp.Changes {
		fmt.Fprintf(stdout, "  Changed since last launch: %s\n", change)
	}
	// The recorded launch dir was deleted; the daemon did nothing rather than
	// wedge the agent at startup. Point the human at the recreate opt-in.
	if resp.Action == "error:missing_cwd" {
		fmt.Fprintf(stdout, "  launch directory no longer exists; re-run with --recreate-dir to recreate it empty and start the agent\n")
	}
	if resp.CallerConv != "" {
		fmt.Fprintf(stdout, "  called by: %s\n", agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv))
	}
	return rcOK
}

// `tclaude agent delete <selector>` — permanently remove an agent.
//
// Wipes every row that references the conv-id across the agent /
// conv / cron / succession / sessions tables, plus the .jsonl file
// and the ~/.claude/session-env/<conv-id> token. Useful for
// orphaned agents left over from spawn-without-startup-write
// (pre-bc7ec81 behaviour) or any agent the human just doesn't want
// around any more.
//
// Refuses when the target's tmux session is alive — the human must
// stop it first via `tclaude agent stop <selector>`. `--force`
// kills the tmux session inline before deleting (mirrors the stop
// endpoint's --force).
//
// Auth: CrossAgentAuth("delete"); agent.delete is NOT default-granted
// (destructive).
// Self-delete via this command is refused; humans should use
// `tclaude conv rm` instead.

type deleteParams struct {
	Selector string `pos:"true" help:"Target conv: title, full conv-id, or 8+-char prefix"`
	Force    bool   `long:"force" short:"f" help:"Kill the tmux session before deleting (otherwise refuses when target is alive)"`
	Yes      bool   `long:"yes" short:"y" help:"Skip the confirmation prompt"`
	// KeepDependents opts out of the delete's cascade.
	KeepDependents bool `long:"keep-dependents" help:"Keep what refers to the agent. By default delete also removes its own standing orders and automations and the standing orders addressed to it, cancels the process runs scoped to it, and clears template steps pinned to it (they go back to their role, or to nobody yet). Its cron jobs go with it either way."`
}

func deleteCmd() *cobra.Command {
	return boa.CmdT[deleteParams]{
		Use:   "delete",
		Short: "Permanently delete an agent (cleanup orphans / unwanted agents)",
		Long: "Wipes every row that references the conv-id across the agent / " +
			"conv / cron / succession / sessions tables, plus the .jsonl file " +
			"and the ~/.claude/session-env/<conv-id> token. " +
			"\n\n" +
			"By default delete also takes the agent's standing orders and " +
			"automations, cancels the process runs scoped to it and clears " +
			"template steps pinned to it; pass --keep-dependents to leave them. " +
			"\n\n" +
			"Refuses when the target's tmux session is alive — pass --force " +
			"to kill the session inline. " +
			"\n\n" +
			"Auth: " + CrossAgentAuth("delete") + " agent.delete is not default-granted. Self-delete " +
			"is refused via this command; use `tclaude conv rm` instead.",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *deleteParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Selector).SetAlternativesFunc(completeConvSelectors)
			return nil
		},
		RunFunc: func(p *deleteParams, _ *cobra.Command, _ []string) {
			os.Exit(runDelete(p, cliStdout, cliStderr, os.Stdin))
		},
	}.ToCobra()
}

func runDelete(p *deleteParams, stdout, stderr io.Writer, stdin io.Reader) int {
	selector := strings.TrimSpace(p.Selector)
	if selector == "" {
		fmt.Fprintln(stderr, "Error: a target selector is required")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}

	// 1. Resolve the selector up front so the prompt shows the actual
	//    conv(s) about to be deleted. Ambiguous selectors (e.g. a title
	//    shared by an orphan and a fresh clone) become a batch delete —
	//    we list every match before asking for confirmation.
	targets, err := resolveDeleteTargets(selector)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if len(targets) == 0 {
		fmt.Fprintf(stderr, "Error: no conversation matches %q\n", selector)
		return rcNotFound
	}

	if !p.Yes {
		if len(targets) == 1 {
			t := targets[0]
			fmt.Fprintf(stdout, "About to permanently delete agent %s (%s).\n",
				agentwire.ShortID(t.ConvID), describeTarget(t))
		} else {
			fmt.Fprintf(stdout, "Selector %q matches %d conversations — ALL will be deleted:\n",
				selector, len(targets))
			for _, t := range targets {
				fmt.Fprintf(stdout, "  • %s — %s\n", agentwire.ShortID(t.ConvID), describeTarget(t))
			}
		}
		if p.Force {
			fmt.Fprintln(stdout, "--force is set: any live tmux session will be killed.")
		}
		fmt.Fprint(stdout, "Continue? [y/N]: ")
		buf := make([]byte, 8)
		n, _ := stdin.Read(buf)
		ans := strings.ToLower(strings.TrimSpace(string(buf[:n])))
		if ans != "y" && ans != "yes" {
			fmt.Fprintln(stdout, "Aborted.")
			return rcOK
		}
	}

	// 2. Delete each target by its full conv-id so the daemon's resolver
	//    can't re-ambiguate.
	failed := 0
	for _, t := range targets {
		if rc := deleteOne(t.ConvID, p.Force, p.KeepDependents, stdout, stderr); rc != rcOK {
			failed++
		}
	}
	if failed > 0 {
		return rcIOFailure
	}
	return rcOK
}

// resolveDeleteTargets resolves a selector to one or more conv-ids via
// GET /v1/lookup. On a single match the daemon returns 200 + {conv_id};
// on ambiguity it returns 409 + {candidates: [...]}.
func resolveDeleteTargets(selector string) ([]*peerEntry, error) {
	var single struct {
		ConvID string `json:"conv_id"`
	}
	err := DaemonGet("/v1/lookup?selector="+url.QueryEscape(selector), &single)
	if err == nil {
		return []*peerEntry{{ConvID: single.ConvID}}, nil
	}
	if de, ok := err.(*agentwire.DaemonError); ok && de.Code == "ambiguous" {
		var body struct {
			Candidates []*peerEntry `json:"candidates"`
		}
		if jerr := json.Unmarshal(de.Raw, &body); jerr == nil && len(body.Candidates) > 0 {
			return body.Candidates, nil
		}
	}
	return nil, err
}

// describeTarget returns a short human-readable summary used in the
// confirmation prompt: "<title> in groups [a, b]" / "(unknown)".
func describeTarget(t *peerEntry) string {
	parts := []string{}
	if t.Title != "" {
		parts = append(parts, t.Title)
	} else {
		parts = append(parts, "(unknown)")
	}
	if len(t.Groups) > 0 {
		parts = append(parts, "in "+strings.Join(t.Groups, ","))
	}
	return strings.Join(parts, " ")
}

// deleteOne fires DELETE /v1/agent/{conv}/delete for a single conv-id
// and prints the per-conv outcome. Returns the CLI rc for that delete.
func deleteOne(convID string, force, keepDependents bool, stdout, stderr io.Writer) int {
	q := url.Values{}
	if force {
		q.Set("force", "1")
	}
	setKeepDependents(q, keepDependents)
	path := "/v1/agent/" + url.PathEscape(convID) + "/delete"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var resp struct {
		ConvID            string           `json:"conv_id"`
		CallerConv        string           `json:"caller_conv,omitempty"`
		CallerAgentID     string           `json:"caller_agent_id,omitempty"`
		Action            string           `json:"action"`
		PreStop           string           `json:"pre_stop,omitempty"`
		JsonlRemoved      bool             `json:"jsonl_removed"`
		SessionEnvRemoved bool             `json:"session_env_removed"`
		DBCounts          map[string]int   `json:"db_counts"`
		Dependents        *dependentsReply `json:"dependents"`
	}
	if err := agentwire.DaemonRequest(http.MethodDelete, path, nil, &resp, agentwire.DaemonOpts{}); err != nil {
		fmt.Fprintf(stderr, "Error deleting %s: %v\n", agentwire.ShortID(convID), err)
		return MapDaemonErrorToRC(err)
	}
	fmt.Fprintf(stdout, "%s: %s\n", agentwire.ShortID(resp.ConvID), resp.Action)
	if resp.PreStop != "" {
		fmt.Fprintf(stdout, "  pre-stop: %s\n", resp.PreStop)
	}
	if resp.JsonlRemoved {
		fmt.Fprintln(stdout, "  jsonl removed: true")
	}
	if resp.SessionEnvRemoved {
		fmt.Fprintln(stdout, "  session-env removed: true")
	}
	if len(resp.DBCounts) > 0 {
		var nonZero []string
		for k, v := range resp.DBCounts {
			if v > 0 {
				nonZero = append(nonZero, fmt.Sprintf("%s=%d", k, v))
			}
		}
		if len(nonZero) > 0 {
			fmt.Fprintf(stdout, "  db rows removed: %s\n", strings.Join(nonZero, ", "))
		}
	}
	resp.Dependents.print(stdout)
	if resp.CallerConv != "" {
		fmt.Fprintf(stdout, "  called by: %s\n", agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv))
	}
	return rcOK
}
