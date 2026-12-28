package agent

import (
	"cmp"
	"fmt"
	"io"
	"net/url"
	"strconv"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type chatThreadsParams struct {
	Done    bool   `long:"done" help:"The threads that were marked done, the last one first. Without it: the open ones, the newest answer first"`
	Confirm bool   `long:"proposed" help:"Only the open ones that somebody proposes as done"`
	Channel string `long:"in" optional:"true" help:"Only threads in this channel, or in dm:<agent>"`
	Limit   int    `long:"limit" short:"n" optional:"true" default:"20" help:"Threads per page, 100 at most"`
	Before  string `long:"before" optional:"true" help:"The page after another one: that one says with what"`
	Along   bool   `long:"along" help:"For the operator: also in what you are not in: direct messages between agents, private channels, channels you left"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func chatThreadsCmd() *cobra.Command {
	return boa.CmdT[chatThreadsParams]{
		Use: "threads", Short: "List the open threads, or with --done the done ones",
		Long: "Lists threads in all channels and direct messages that you can read, or in one: how each began, its last answer and whom " +
			"it waits for. A thread is open until somebody marks it done (chat done), so an old one here need not be waiting for " +
			"anything; chat waiting lists those that do. This marks nothing as read.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatThreadsParams, _ *cobra.Command, _ []string) {
			chatExit(runChatThreads(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatThreads(p *chatThreadsParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	q := url.Values{"state": {"open"}, "limit": {strconv.Itoa(p.Limit)}}
	again := "tclaude agent chat threads"
	if p.Done && p.Confirm {
		fmt.Fprintln(stderr, "Error: --done or --proposed, not both")
		return rcInvalidArg
	}
	if p.Confirm {
		q.Set("state", "proposed")
		again += " --proposed"
	}
	if p.Done {
		q.Set("state", "done")
		again += " --done"
	}
	if p.Channel != "" {
		q.Set("channel", p.Channel)
		again += " --in " + chatArg(p.Channel)
	}
	if p.Along {
		q.Set("along", "1")
		again += " --along"
	}
	if p.Before != "" {
		q.Set("before", p.Before)
	}
	var out struct {
		Threads []struct {
			chatThread
			UpdatedByName string      `json:"updated_by_name,omitempty"`
			At            string      `json:"at"`
			Channel       chatChannel `json:"channel"`
			First         chatPost    `json:"first"`
			Last          *struct {
				ID         string   `json:"id"`
				Author     string   `json:"author"`
				AuthorName string   `json:"author_name,omitempty"`
				Outside    bool     `json:"outside,omitempty"`
				Body       string   `json:"body"`
				CreatedAt  string   `json:"created_at"`
				DeletedAt  string   `json:"deleted_at,omitempty"`
				Files      []string `json:"files,omitempty"`
			} `json:"last,omitempty"`
		} `json:"threads"`
		More bool   `json:"more"`
		Next string `json:"next,omitempty"`
	}
	if err := DaemonGet("/v1/chat/threads?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	if len(out.Threads) == 0 {
		fmt.Fprintln(stdout, "No threads.")
		return rcOK
	}
	for _, t := range out.Threads {
		line := fmt.Sprintf("%s  %s  %s%s", t.Thread, agentwire.ChatTime(t.At), chatArg(t.Channel.Address), t.String())
		if t.UpdatedByName != "" {
			line += ", marked by " + agentwire.ChatLine(t.UpdatedByName)
		}
		fmt.Fprintln(stdout, line)
		if t.First.TaskFor != nil && t.First.DeletedAt == "" {
			fmt.Fprintln(stdout, "  "+cmp.Or(t.Start, t.First.TaskFor).String())
		}
		fmt.Fprintln(stdout, "  "+chatOnePost(chatAuthorMarked(t.First.AuthorName, t.First.Author, t.First.Outside), t.First.Body, t.First.DeletedAt != "", len(t.First.Files)))
		if l := t.Last; l != nil {
			fmt.Fprintln(stdout, "  last: "+chatOnePost(chatAuthorMarked(l.AuthorName, l.Author, l.Outside), l.Body, l.DeletedAt != "", len(l.Files)))
		}
	}
	fmt.Fprintln(stdout, "\nRead one: tclaude agent chat thread <po_…>")
	if out.More {
		fmt.Fprintf(stdout, "More: %s -n %d --before %s\n", again, p.Limit, out.Next)
	}
	return rcOK
}

// chatOnePost is a post in one line.
func chatOnePost(author, body string, deleted bool, files int) string {
	text := []rune(agentwire.ChatLine(body))
	switch {
	case deleted:
		text = []rune("(deleted)")
	case len(text) > 100:
		text = append(text[:99], '…')
	case len(text) == 0 && files > 0:
		text = []rune(fmt.Sprintf("(files: %d)", files))
	}
	return author + ": " + string(text)
}
