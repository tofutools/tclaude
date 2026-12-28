package agent

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type inboxStatusParams struct {
	JSON   bool   `long:"json" help:"Print the daemon's answer as JSON: all messages and channels, and of each channel the first 3 threads and how many there are"`
	Target string `long:"target" optional:"true" help:"Look at another agent's inbox (title / prefix / conv-id)."`
	All    bool   `long:"all" help:"Print all of it, not only the first 50"`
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
	if err := agentwire.DaemonRequest("GET", "/v1/inbox/status", nil, &raw, agentwire.DaemonOpts{TargetConv: p.Target}); err != nil {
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
		// PRsOver are lines on threads whose pull requests are all merged or closed.
		PRsOver  []string     `json:"prs_over"`
		Operator *operatorNow `json:"operator"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcIOFailure
	}
	defer out.Operator.print(stdout)
	if out.Reactions != "" {
		defer fmt.Fprintln(stdout, agentwire.ChatLine(out.Reactions))
	}
	for _, line := range out.PRsOver {
		defer fmt.Fprintln(stdout, agentwire.ChatLine(line))
	}
	if len(out.Lines)+len(out.Channels) == 0 {
		fmt.Fprintln(stdout, "Nothing waits for you.")
		return rcOK
	}
	if len(out.Lines) > 0 {
		fmt.Fprintln(stdout, "Waits for you, oldest first:")
	}
	lines, moreLines := chatFirst(out.Lines, p.All)
	for _, line := range lines {
		fmt.Fprintln(stdout, "  "+line)
	}
	if moreLines > 0 {
		fmt.Fprintf(stdout, "  … and %d more: tclaude agent chat status --all\n", moreLines)
	} else if out.More {
		fmt.Fprintln(stdout, "  … and older ones: tclaude agent inbox ls --unread -n 5000")
	}
	if len(out.Channels) > 0 {
		fmt.Fprintln(stdout, "New in your channels:")
	}
	channels, moreChannels := chatFirst(out.Channels, p.All)
	for i, c := range channels {
		c.print(stdout, p.All || i < inboxStatusWithThreads)
	}
	if moreChannels > 0 {
		fmt.Fprintf(stdout, "  … and %d more channels: tclaude agent chat status --all\n", moreChannels)
	}
	return rcOK
}

// chatListMax is how much of a list a command prints unless it is asked for all: an agent
// pays for each line that it reads.
const chatListMax = 50

// chatFirst is what is printed of a list, and how many are left out.
func chatFirst[T any](list []T, all bool) ([]T, int) {
	if all || len(list) <= chatListMax {
		return list, 0
	}
	return list[:chatListMax], len(list) - chatListMax
}

type inboxStatusChannel struct {
	Channel string `json:"channel"`
	Posts   int    `json:"posts"`
	Read    string `json:"read"`
	Threads []struct {
		Thread  string `json:"thread"`
		Title   string `json:"title"`
		Outside bool   `json:"outside"`
		Posts   int    `json:"posts"`
		Wrote   bool   `json:"you_wrote"`
		Task    string `json:"your_task"`
	} `json:"threads"`
	ThreadCount    int `json:"thread_count"`
	ThreadsWithYou int `json:"threads_with_you"`
}

// inboxStatusWithThreads is how many channels are shown with their threads. The others are a
// line each.
const inboxStatusWithThreads = 10

// inboxStatusThreads is how many threads the daemon sends of a channel.
const inboxStatusThreads = 3

func (c inboxStatusChannel) print(stdout io.Writer, withThreads bool) {
	if c.ThreadCount < len(c.Threads) {
		// A daemon from before it counted them, still running after an update, sends them all.
		c.ThreadCount = len(c.Threads)
		for _, t := range c.Threads {
			if t.Wrote || t.Task != "" {
				c.ThreadsWithYou++
			}
		}
		c.Threads = c.Threads[:min(len(c.Threads), inboxStatusThreads)]
	}
	line := fmt.Sprintf("  %s  %s new", agentwire.ChatLine(c.Channel), chatNewCount(c.Posts))
	more := c.ThreadCount - len(c.Threads)
	switch {
	case !withThreads && c.ThreadCount == 1 && c.ThreadsWithYou == 1:
		line += " in a thread with you in it"
	case more > 0 || !withThreads && c.ThreadsWithYou > 0:
		line += fmt.Sprintf(" in %d threads", c.ThreadCount)
		if c.ThreadsWithYou > 0 {
			line += fmt.Sprintf(", %d with you in it", c.ThreadsWithYou)
		}
	}
	fmt.Fprintln(stdout, line+"  → "+c.Read)
	if !withThreads {
		return
	}
	for _, t := range c.Threads {
		line := fmt.Sprintf("    %s  %s new", t.Thread, chatNewCount(t.Posts))
		if t.Wrote {
			line += "  you wrote there"
		}
		if t.Task != "" {
			line += "  your task " + agentwire.ChatLine(t.Task)
		}
		if title := []rune(agentwire.ChatLine(t.Title)); len(title) > 0 {
			if len(title) > 80 {
				title = append(title[:79], '…')
			}
			line += "  “" + string(title) + "”"
			if t.Outside {
				line += agentwire.ChatOutsideMark
			}
		}
		fmt.Fprintln(stdout, line)
	}
	if more > 0 {
		fmt.Fprintf(stdout, "    … and %d more\n", more)
	}
}
