package agent

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/common"
)

type inboxStatusParams struct {
	JSON   bool   `long:"json" help:"Print as JSON, with nothing cut"`
	Target string `long:"target" optional:"true" help:"Look at another agent's inbox (title / prefix / conv-id)."`
}

// inboxStatusCmd is `inbox status` and `chat status`, which are the same.
func inboxStatusCmd() *cobra.Command {
	return boa.CmdT[inboxStatusParams]{
		Use: "status", Short: "Show all that waits for you, oldest first, with the command that reads each",
		Long: "Lists every unread message, oldest first; the posts of one thread or direct message in the chat are one line. " +
			"Then the channels with something new that was not meant for you, with the threads that it is in, those that you wrote in or have a task of first, and once, who reacted to your posts. It marks nothing as read. " +
			"The notice that several messages wait shows the first of these lines.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *inboxStatusParams, _ *cobra.Command, _ []string) {
			chatExit(runInboxStatus(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runInboxStatus(p *inboxStatusParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var raw json.RawMessage
	if err := DaemonRequest("GET", "/v1/inbox/status", nil, &raw, DaemonOpts{TargetConv: p.Target}); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	if p.JSON {
		return printJSON(stdout, raw)
	}
	var out struct {
		Lines     []string             `json:"lines"`
		Channels  []inboxStatusChannel `json:"channels"`
		More      bool                 `json:"more"`
		Reactions string               `json:"reactions"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcIOFailure
	}
	if out.Reactions != "" {
		defer fmt.Fprintln(stdout, chatLine(out.Reactions))
	}
	if len(out.Lines)+len(out.Channels) == 0 {
		fmt.Fprintln(stdout, "Nothing waits for you.")
		return rcOK
	}
	if len(out.Lines) > 0 {
		fmt.Fprintln(stdout, "Waits for you, oldest first:")
	}
	for _, line := range out.Lines {
		fmt.Fprintln(stdout, "  "+line)
	}
	if out.More {
		fmt.Fprintln(stdout, "  … and older ones: tclaude agent inbox ls --unread -n 5000")
	}
	if len(out.Channels) > 0 {
		fmt.Fprintln(stdout, "New in your channels:")
	}
	for _, c := range out.Channels {
		c.print(stdout)
	}
	return rcOK
}

type inboxStatusChannel struct {
	Channel string `json:"channel"`
	Posts   int    `json:"posts"`
	Read    string `json:"read"`
	Threads []struct {
		Thread string `json:"thread"`
		Title  string `json:"title"`
		Posts  int    `json:"posts"`
		Wrote  bool   `json:"you_wrote"`
		Task   string `json:"your_task"`
	} `json:"threads"`
}

// inboxStatusThreads is how many of a channel's threads are shown.
const inboxStatusThreads = 3

func (c inboxStatusChannel) print(stdout io.Writer) {
	line := fmt.Sprintf("  %s  %s new", chatLine(c.Channel), chatNewCount(c.Posts))
	yours := 0
	for _, t := range c.Threads {
		if t.Wrote || t.Task != "" {
			yours++
		}
	}
	if len(c.Threads) > inboxStatusThreads {
		line += fmt.Sprintf(" in %d threads", len(c.Threads))
		if yours > 0 {
			line += fmt.Sprintf(", %d with you in it", yours)
		}
	}
	fmt.Fprintln(stdout, line+"  → "+c.Read)
	for i, t := range c.Threads {
		if i == inboxStatusThreads {
			fmt.Fprintf(stdout, "    … and %d more\n", len(c.Threads)-i)
			break
		}
		line := fmt.Sprintf("    %s  %s new", t.Thread, chatNewCount(t.Posts))
		if t.Wrote {
			line += "  you wrote there"
		}
		if t.Task != "" {
			line += "  your task " + chatLine(t.Task)
		}
		title := []rune(chatLine(t.Title))
		if len(title) > 80 {
			title = append(title[:79], '…')
		}
		if len(title) > 0 {
			line += "  “" + string(title) + "”"
		}
		fmt.Fprintln(stdout, line)
	}
}
