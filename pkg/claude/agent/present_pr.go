package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// presentPRCmd is `tclaude agent present-pr`: an intentional agent-authored PR
// signal for the operator dashboard, separate from best-effort statusline/gh
// discovery.
func presentPRCmd() *cobra.Command {
	return boa.CmdT[presentPRParams]{
		Use:         "present-pr",
		Short:       "Present a pull request in the operator dashboard",
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *presentPRParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.Target).SetAlternativesFunc(completeConvSelectors)
			boa.GetParamT(ctx, &p.AskHuman).SetAlternativesFunc(completeAskHumanDurations)
			return nil
		},
		RunFunc: func(p *presentPRParams, _ *cobra.Command, _ []string) {
			chatExit(runPresentPR(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type presentPRParams struct {
	URL      string `pos:"true" help:"Pull request URL to show in the dashboard: https://github.com/<owner>/<repo>/pull/<number> or https://<gitlab host>/<group>/<project>/-/merge_requests/<number> (canonical in Git proxy mode); another forge's PR needs --summary"`
	Summary  string `long:"summary" short:"s" optional:"true" help:"Short label/summary for the PR badge; required for a URL that is not a GitHub PR or GitLab merge request"`
	State    string `long:"state" optional:"true" help:"Optional PR state: open, draft, merged, or closed"`
	Handled  bool   `long:"handled" optional:"true" help:"Mark this presented PR handled so it no longer appears in the dashboard"`
	Target   string `long:"target" optional:"true" help:"Act on ANOTHER agent instead of self. Selector: title, full conv-id, or 8+-char prefix."`
	Thread   string `long:"thread" optional:"true" help:"Put it on this thread of the chat too (any post in it, po_…), which then shows its state, build and approval"`
	AskHuman string `long:"ask-human" optional:"true" help:"On permission denial, ask the human via popup with this timeout (e.g. '30s' or '60'). Capped at 300s. Timeout = deny. Self-target only."`
}

func runPresentPR(p *presentPRParams, stdout, stderr io.Writer) int {
	prURL := strings.TrimSpace(p.URL)
	if prURL == "" {
		fmt.Fprintln(stderr, "Error: a PR URL is required.")
		return rcInvalidArg
	}
	target := strings.TrimSpace(p.Target)
	if target != "" && p.AskHuman != "" {
		fmt.Fprintln(stderr, "Error: --ask-human is only supported when targeting self; cross-agent calls require an explicit slug grant or group ownership.")
		return rcInvalidArg
	}
	thread := strings.TrimSpace(p.Thread)
	if thread != "" && (p.Handled || strings.EqualFold(strings.TrimSpace(p.State), "handled")) {
		fmt.Fprintf(stderr, "Error: --handled takes it off the agent's row only; off a thread: tclaude agent chat pr rm %s <url>\n", agentwire.ChatLine(thread))
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	ask, rc := parseAskHumanFlag(p.AskHuman, stdout, stderr)
	if rc != rcOK {
		return rc
	}
	path := "/v1/whoami/prs"
	if target != "" {
		path = "/v1/agent/" + url.PathEscape(target) + "/prs"
	}
	body := map[string]any{
		"url":     prURL,
		"summary": strings.TrimSpace(p.Summary),
		"state":   strings.TrimSpace(p.State),
		"handled": p.Handled,
	}
	if cwd, err := os.Getwd(); err == nil {
		body["repo_dir"] = cwd
	}
	var resp presentPRResp
	if err := agentwire.DaemonRequest(http.MethodPost, path, body, &resp, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		rc = MapDaemonErrorToRC(err)
		if thread == "" {
			return rc
		}
	} else {
		printPresentPRResult(stdout, &resp)
		if thread == "" {
			printChatHint(stdout, resp.Hint)
			return rcOK
		}
	}
	// Two rights, each for its half: what one refuses, the other still does.
	presented := rc == rcOK
	body = map[string]any{"thread": thread, "link_pr": prURL, "pr_summary": strings.TrimSpace(p.Summary), "repo_dir": body["repo_dir"]}
	if target != "" {
		body["pr_of"] = resp.ConvID
	}
	var t chatThread
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/chat/threads", body, &t, agentwire.DaemonOpts{}); err != nil {
		if presented {
			fmt.Fprintln(stderr, "It is presented, but not on the thread:")
		}
		linked := chatFail(stderr, err)
		if presented {
			rc = linked
		}
		return rc
	}
	if presented {
		fmt.Fprintf(stdout, "It is on the thread %s.\n", t.Thread)
	} else {
		fmt.Fprintf(stdout, "It is on the thread %s all the same, only not on the agent's row in the dashboard.\n", t.Thread)
	}
	return rc
}

type presentPRResp struct {
	ConvID        string          `json:"conv_id"`
	PR            presentedPRWire `json:"pr"`
	Handled       bool            `json:"handled"`
	CallerConv    string          `json:"caller_conv,omitempty"`
	CallerAgentID string          `json:"caller_agent_id,omitempty"`
	// Hint names a thread that it may belong to.
	Hint string `json:"hint,omitempty"`
	remoteReply
}

type presentedPRWire struct {
	URL     string `json:"url"`
	Number  int    `json:"number,omitempty"`
	Summary string `json:"summary,omitempty"`
	State   string `json:"state,omitempty"`
}

func printPresentPRResult(stdout io.Writer, resp *presentPRResp) {
	resp.printRemoteBanner(stdout)
	defer resp.printRemoteNote(stdout)
	by := ""
	if resp.CallerConv != "" {
		by = " (by " + agentwire.ShortAgentID(resp.CallerAgentID, resp.CallerConv) + ")"
	}
	label := resp.PR.URL
	if resp.PR.Number > 0 {
		label = fmt.Sprintf("#%d %s", resp.PR.Number, resp.PR.URL)
	}
	if resp.Handled {
		fmt.Fprintf(stdout, "Marked PR handled for %s: %s%s\n", agentwire.ShortID(resp.ConvID), label, by)
		return
	}
	fmt.Fprintf(stdout, "Presented PR for %s: %s%s\n", agentwire.ShortID(resp.ConvID), label, by)
}
