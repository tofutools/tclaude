package agent

import (
	"cmp"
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
	"github.com/tofutools/tclaude/pkg/common"
)

// `tclaude agent clone [follow-up] [--no-copy-conv] [--target <peer>]`
// — fork an agent into a sibling that inherits its identity. The
// original keeps running; the clone spawns alongside it.
//
// By default the original's conversation is copied so the clone starts
// with the same context. `--no-copy-conv` skips the copy and gives
// the clone a fresh context window with identity only.
//
// Like the other lifecycle verbs, `--target <selector>` swaps the
// action onto a peer (manager pattern).

type cloneParams struct {
	FollowUp      string `pos:"true" optional:"true" help:"Optional first-turn prompt for the clone (quote multi-word strings)."`
	File          string `long:"file" short:"f" optional:"true" help:"Read the follow-up from this file instead of the positional argument ('-' reads stdin). Sidesteps shell quoting — best for long, multi-line, or backtick-containing follow-ups. Mutually exclusive with the positional argument."`
	Target        string `long:"target" optional:"true" help:"Clone ANOTHER agent instead of self. Selector: title, full conv-id, or 8+-char prefix."`
	NoCopyConv    bool   `long:"no-copy-conv" help:"Spawn the clone with a fresh context (default: copy the original's jsonl so the clone starts with the same conversation history)."`
	AskHuman      string `long:"ask-human" optional:"true" help:"When the clone gets more than you may give yourself, or on permission denial, ask the human via popup with this timeout (e.g. '30s'). Capped at 300s. Timeout = deny."`
	Cwd           string `long:"cwd" short:"C" optional:"true" help:"Spawn the clone in this directory (e.g. a git worktree) instead of the original's cwd. An agent caller must be able to write there."`
	StartFolder   string `long:"start-folder" optional:"true" help:"Start the clone in this folder although the agent's start folder leads elsewhere now. It has to be the very folder that the refusal names. Only the operator's counts"`
	Group         string `long:"group" optional:"true" help:"Also add the clone to this group, on top of the groups it inherits. Requires the groups.members.add permission for that group."`
	CopyOwnership bool   `long:"copy-ownership" help:"Also make the clone an owner of every group the original owns (default: off — the clone gets the original's memberships, roles and permissions, but no group ownership)."`
	KeepSandbox   bool   `long:"keep-sandbox" help:"With --group: keep the original's sandbox profile source group instead of launching under that group's profile."`
	KeepEnv       bool   `long:"keep-environment" help:"With --group: keep the original's group environment source instead of applying that group's environment variables."`
}

func cloneCmd() *cobra.Command {
	return boa.CmdT[cloneParams]{
		Use:   "clone",
		Short: "Fork this agent (or another, with --target) into a sibling that inherits its identity",
		Long: "Spawns a fresh agent session that inherits the target agent's identity " +
			"(group memberships and roles, per-conv permission grants). The " +
			"clone is renamed to `<original-title>-c-<N>`. The ORIGINAL keeps running " +
			"— that's the difference vs reincarnate. " +
			"\n\n" +
			"By default the original's conversation is copied onto the clone's fresh " +
			"conv-id, so the clone starts with the same conversation history. Use " +
			"--no-copy-conv to skip the copy and give the clone a blank context. " +
			"\n\n" +
			"For a long or multi-line follow-up, prefer --file <path> (or --file - " +
			"to read stdin) — it reads the follow-up from a file and so sidesteps " +
			"shell quoting, including backticks the shell would otherwise eat from " +
			"an inline string. " +
			"\n\n" +
			"--cwd <dir> spawns the clone in another directory (typically a git " +
			"worktree). --group <name> also adds the clone to that group in the same " +
			"request. --copy-ownership also copies the original's group ownerships " +
			"(off by default). " +
			"\n\n" +
			"Cross-agent: --target <selector> clones ANOTHER agent. " + CrossAgentAuth("clone") + " " +
			"Otherwise self-targeted, requires the self.clone permission " +
			"(default-granted alongside self.compact; self-reincarnation needs no slug).",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *cloneParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			boa.GetParamT(ctx, &p.Group).SetAlternativesFunc(completeGroupNames)
			return nil
		},
		RunFunc: func(p *cloneParams, _ *cobra.Command, _ []string) {
			os.Exit(runClone(p, os.Stdin, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runClone(p *cloneParams, stdin io.Reader, stdout, stderr io.Writer) int {
	rawFollowUp, rc := resolveBodyInput(p.FollowUp, p.File, "the follow-up argument", stdin, stderr)
	if rc != rcOK {
		return rc
	}
	followUp := strings.TrimSpace(rawFollowUp)
	target := strings.TrimSpace(p.Target)
	// Validate against the lenient inbox rule — a grouped clone receives
	// the handoff in its inbox, like a spawn brief. The client can't
	// know group membership, so the strict solo-pane limit is the
	// daemon's call; this is just a fast local error for the always-bad
	// cases (oversize / NUL / escape).
	if followUp != "" && !isValidInitialMessage(followUp) {
		fmt.Fprintf(stderr, "Error: REJECTED. Follow-up must be at most %d characters; newlines and\n", agentwire.MaxInitialMessageBytes)
		fmt.Fprintln(stderr, "tabs are allowed (a grouped agent's handoff rides its inbox, like a spawn")
		fmt.Fprintln(stderr, "brief), but NUL / escape / other control characters are not. A solo agent")
		fmt.Fprintln(stderr, "(in no group) keeps a stricter 4096-char, single-line limit — the daemon")
		fmt.Fprintln(stderr, "enforces that once it knows the agent's group membership.")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	body := map[string]any{}
	if followUp != "" {
		body["follow_up"] = followUp
	}
	if p.NoCopyConv {
		body["no_copy_conv"] = true
	}
	if cwd := strings.TrimSpace(p.Cwd); cwd != "" {
		// The daemon runs elsewhere: send an absolute path.
		if abs, err := filepath.Abs(cwd); err == nil {
			cwd = abs
		}
		body["cwd"] = cwd
	}
	if group := strings.TrimSpace(p.Group); group != "" {
		body["group"] = group
		body["keep_sandbox"] = p.KeepSandbox
		body["keep_environment"] = p.KeepEnv
	} else if p.KeepSandbox || p.KeepEnv {
		fmt.Fprintln(stderr, "Error: --keep-sandbox and --keep-environment only apply with --group.")
		return rcInvalidArg
	}
	if p.CopyOwnership {
		body["copy_ownership"] = true
	}
	path := "/v1/whoami/clone"
	if target != "" {
		path = "/v1/agent/" + url.PathEscape(target) + "/clone"
	}
	var resp struct {
		OldConv       string   `json:"old_conv"`
		NewConv       string   `json:"new_conv"`
		CallerConv    string   `json:"caller_conv,omitempty"`
		CallerAgentID string   `json:"caller_agent_id,omitempty"`
		Label         string   `json:"label"`
		TmuxSession   string   `json:"tmux_session"`
		AttachCmd     string   `json:"attach_cmd"`
		Copied        []string `json:"copied"`
		CopyConv      bool     `json:"copy_conv"`
		FollowUp      string   `json:"follow_up,omitempty"`
		MessageID     int64    `json:"message_id,omitempty"`
		Note          string   `json:"note,omitempty"`
	}
	started, err := newStartFolderPrompt(stdin, stderr).startInFolder(cmp.Or(target, "The agent"), p.StartFolder, func(folder string) error {
		if folder != "" {
			body["start_folder"] = folder
		}
		return DaemonRequestWithWriteProof(http.MethodPost, path,
			func(token string) any { return withWriteProofToken(body, token) },
			&resp, agentwire.DaemonOpts{AskHuman: ask})
	})
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if !started {
		return rcAuth
	}
	if resp.CallerConv != "" {
		fmt.Fprintf(stdout, "Cloned %s -> %s (called by %s)\n",
			agentwire.ShortID(resp.OldConv), agentwire.ShortID(resp.NewConv), agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv))
	} else {
		fmt.Fprintf(stdout, "Cloned %s -> %s\n", agentwire.ShortID(resp.OldConv), agentwire.ShortID(resp.NewConv))
	}
	if !resp.CopyConv {
		fmt.Fprintln(stdout, "  (clone has fresh context — --no-copy-conv was set)")
	}
	if resp.AttachCmd != "" {
		fmt.Fprintf(stdout, "  attach: %s\n", resp.AttachCmd)
	}
	if len(resp.Copied) > 0 {
		fmt.Fprintf(stdout, "  copied identity: %s\n", strings.Join(resp.Copied, ", "))
	}
	if resp.FollowUp != "" {
		if resp.MessageID > 0 {
			fmt.Fprintf(stdout, "  follow-up queued as message #%d\n", resp.MessageID)
		} else {
			fmt.Fprintln(stdout, "  follow-up injected into new pane")
		}
	}
	if resp.Note != "" {
		fmt.Fprintf(stdout, "Note: %s\n", resp.Note)
	}
	return rcOK
}
