package agent

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// Pull requests of a thread.

type chatThreadPR struct {
	URL     string `json:"url"`
	Number  int    `json:"number,omitempty"`
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	State   string `json:"state,omitempty"`
	Checks  *struct {
		Total   int    `json:"total"`
		Passed  int    `json:"passed"`
		Failed  int    `json:"failed"`
		Pending int    `json:"pending"`
		State   string `json:"state"`
	} `json:"checks,omitempty"`
	Reviews *struct {
		Decision         string `json:"decision,omitempty"`
		Approved         int    `json:"approved"`
		ChangesRequested int    `json:"changes_requested"`
	} `json:"reviews,omitempty"`
	By   *chatNamed `json:"by,omitempty"`
	Task string     `json:"task,omitempty"`
}

func (pr chatThreadPR) over() bool { return pr.State == "merged" || pr.State == "closed" }

func (pr chatThreadPR) name() string {
	sign := "#"
	if strings.Contains(pr.URL, "/-/merge_requests/") {
		sign = "!"
	}
	if pr.Number > 0 {
		return fmt.Sprintf("%s%d", sign, pr.Number)
	}
	return cmp.Or(agentwire.ChatLine(pr.Summary), "PR")
}

func (pr chatThreadPR) String() string {
	out := pr.name()
	if pr.State != "" {
		out += "  " + agentwire.ChatLine(pr.State)
	}
	if c := pr.Checks; c != nil && !pr.over() {
		switch c.State {
		case "passing":
			out += fmt.Sprintf("  build passes (%d of %d)", c.Passed, c.Total)
		case "failing":
			out += fmt.Sprintf("  build fails (%d of %d)", c.Failed, c.Total)
		case "pending":
			out += fmt.Sprintf("  build runs (%d of %d to go)", c.Pending, c.Total)
		}
	}
	if r := pr.Reviews; r != nil && !pr.over() {
		switch {
		case r.Decision == "changes_requested" || r.ChangesRequested > 0:
			out += "  changes requested"
		case r.Decision == "approved" || r.Decision == "" && r.Approved > 0:
			out += "  approved"
		case r.Decision == "review_required":
			out += "  not approved yet"
		}
	}
	if text := cmp.Or(pr.Title, pr.Summary); text != "" && pr.Number > 0 {
		out += "  " + agentwire.ChatLine(text)
	}
	if pr.By != nil && pr.By.Name != "" {
		out += "  " + agentwire.ChatLine(pr.By.Name)
	} else if pr.Task != "" {
		out += "  by the task " + pr.Task
	}
	return out + "  " + agentwire.ChatLine(pr.URL)
}

// prWords is what the line of a thread says of its pull requests.
func (t chatThread) prWords() string {
	var out []string
	for _, pr := range t.PRs {
		out = append(out, strings.TrimSpace(pr.name()+" "+agentwire.ChatLine(pr.State)))
	}
	if t.MorePRs > 0 {
		out = append(out, fmt.Sprintf("+%d", t.MorePRs))
	}
	if len(out) == 0 {
		return ""
	}
	return "  PR " + strings.Join(out, ", ")
}

func printChatThreadPRs(stdout io.Writer, t chatThread) {
	if len(t.PRs) == 0 {
		return
	}
	fmt.Fprintln(stdout, "\nPull requests:")
	for _, pr := range t.PRs {
		fmt.Fprintln(stdout, "  "+pr.String())
	}
}

// printChatHint prints a line that the daemon has for the agent, nothing when it has none.
func printChatHint(stdout io.Writer, hint string) {
	if hint = agentwire.ChatLine(hint); hint != "" {
		fmt.Fprintln(stdout, hint)
	}
}

type chatPRParams struct {
	Thread  string `pos:"true" help:"Any post in the thread (po_…)"`
	URL     string `pos:"true" help:"The pull request's address"`
	Summary string `long:"summary" short:"s" optional:"true" help:"A few words on it, which all in the thread see; one that is not on GitHub or GitLab needs them"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

type chatPRRmParams struct {
	Thread string `pos:"true" help:"Any post in the thread (po_…)"`
	URL    string `pos:"true" help:"The pull request's address"`
	JSON   bool   `long:"json" help:"Print as JSON"`
}

func chatPRCmd() *cobra.Command {
	return boa.CmdT[boa.NoParams]{
		Use: "pr", Short: "Put pull requests on a thread, which then shows their state, build and approval",
		Long: "A thread can have several pull requests, and one can be on several threads. It stays there when it is merged. One that a " +
			"task of the thread names is there by itself. Whoever can post in the channel can put one on a thread and take it off, and it " +
			"wakes nobody. To show it on your row in the dashboard as well: tclaude agent present-pr <url> --thread <po_…>",
		SubCmds: []*cobra.Command{
			boa.CmdT[chatPRParams]{
				Use: "add", Short: "Put a pull request on a thread", ParamEnrich: common.DefaultParamEnricher(),
				RunFunc: func(p *chatPRParams, _ *cobra.Command, _ []string) {
					body := map[string]any{"thread": p.Thread, "link_pr": p.URL, "pr_summary": p.Summary}
					if cwd, err := os.Getwd(); err == nil {
						body["repo_dir"] = cwd
					}
					chatExit(runChatPR(body, p.JSON, cliStdout, cliStderr))
				},
			}.ToCobra(),
			boa.CmdT[chatPRRmParams]{
				Use: "rm", Short: "Take a pull request off a thread", ParamEnrich: common.DefaultParamEnricher(),
				RunFunc: func(p *chatPRRmParams, _ *cobra.Command, _ []string) {
					chatExit(runChatPR(map[string]any{"thread": p.Thread, "unlink_pr": p.URL}, p.JSON, cliStdout, cliStderr))
				},
			}.ToCobra(),
		},
		ParamEnrich: common.DefaultParamEnricher(),
	}.ToCobra()
}

func runChatPR(body map[string]any, asJSON bool, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var t chatThread
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/chat/threads", body, &t, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if asJSON {
		return printJSON(stdout, t)
	}
	if len(t.PRs) == 0 {
		fmt.Fprintf(stdout, "The thread %s has no pull requests.\n", t.Thread)
		return rcOK
	}
	fmt.Fprintf(stdout, "The thread %s has:\n", t.Thread)
	for _, pr := range t.PRs {
		fmt.Fprintln(stdout, "  "+pr.String())
	}
	return rcOK
}
