package agent

import (
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type chatSearchParams struct {
	Text     string `pos:"true" optional:"true" help:"A part of a name (agent, channel, group, role), or the id of an agent, a channel or a post"`
	Messages bool   `long:"messages" short:"m" help:"Search the text of the messages too: all words must be in one, \"a phrase\" in quotes. The beginning is enough for the last word from 4 letters on; shorter ones are searched whole"`
	From     string `long:"from" optional:"true" help:"Only messages by this agent (name or id), 'operator' or 'me'"`
	In       string `long:"in" optional:"true" help:"Only messages in this channel (ch:name) or direct message (dm:name)"`
	Since    string `long:"since" optional:"true" help:"Only messages from this time on: 2026-12-26, 2026-12-26T09:00, 09:00 (today), or 2h or 3d ago"`
	Until    string `long:"until" optional:"true" help:"Only messages before this time, written as for --since"`
	Before   string `long:"before" optional:"true" help:"The next page: only messages older than this one (po_...)"`
	Limit    int    `long:"limit" short:"n" optional:"true" default:"20" help:"Messages per page, 100 at most"`
	JSON     bool   `long:"json" help:"Print as JSON"`
}

func chatSearchCmd() *cobra.Command {
	return boa.CmdT[chatSearchParams]{
		Use: "search", Short: "Find agents and channels by name, and with --messages what was written",
		Long: "Finds agents, channels and direct messages by name or id. With --messages it also searches the text of every " +
			"message that you can read, the newest first, archived channels and your direct messages included. " +
			"--from, --in, --since and --until are for messages and search them alone. It marks nothing as read. " +
			"What is on linked machines is only searched in one channel at a time, with --in.\n\n" +
			"  tclaude agent chat search review\n" +
			"  tclaude agent chat search --messages \"release plan\"\n" +
			"  tclaude agent chat search '\"blue or green\"' --from ann --in ch:web/main\n" +
			"  tclaude agent chat search \"release plan\" --in ch:web/plans@laptop\n" +
			"  tclaude agent chat search --from operator --since 2026-12-24",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatSearchParams, _ *cobra.Command, _ []string) {
			chatExit(runChatSearch(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatHit struct {
	Post    chatPost    `json:"post"`
	Channel chatChannel `json:"channel"`
	Piece   []chatPiece `json:"piece"`
}

// chatPiece is a stretch of the text around what was found. Match: it is what was looked for.
type chatPiece struct {
	Text  string `json:"text"`
	Match bool   `json:"match,omitempty"`
}

func runChatSearch(p *chatSearchParams, stdout, stderr io.Writer) int {
	q := url.Values{"limit": {strconv.Itoa(p.Limit)}}
	for name, value := range map[string]string{"q": p.Text, "from": p.From, "in": p.In, "before": p.Before} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if p.Messages {
		q.Set("messages", "1")
	}
	if err := setWhen(q, p.Since, p.Until); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Agents []struct {
			AgentID string   `json:"agent_id"`
			Name    string   `json:"name"`
			Roles   []string `json:"roles,omitempty"`
			Groups  []string `json:"groups,omitempty"`
			Retired bool     `json:"retired,omitempty"`
		} `json:"agents"`
		Channels  []chatChannel `json:"channels"`
		Direct    []chatChannel `json:"direct"`
		MoreNames bool          `json:"more_names"`
		Messages  bool          `json:"messages"`
		Hits      []chatHit     `json:"hits"`
		More      bool          `json:"more"`
		Whole     bool          `json:"whole,omitempty"`
		chatOutside
	}
	if err := DaemonGet("/v1/chat/search?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	out.print(stdout)
	if len(out.Agents) > 0 {
		fmt.Fprintln(stdout, "Agents:")
	}
	for _, a := range out.Agents {
		line := fmt.Sprintf("  %s  %s", agentwire.ChatLine(a.Name), a.AgentID)
		if len(a.Roles) > 0 {
			line += "  " + agentwire.ChatLine(strings.Join(a.Roles, ", "))
		}
		if len(a.Groups) > 0 {
			line += "  in " + agentwire.ChatLine(strings.Join(a.Groups, ", "))
		}
		if a.Retired {
			line += "  (retired)"
		}
		fmt.Fprintln(stdout, line)
	}
	for _, list := range []struct {
		title    string
		channels []chatChannel
	}{{"Channels:", out.Channels}, {"Direct messages:", out.Direct}} {
		if len(list.channels) > 0 {
			fmt.Fprintln(stdout, list.title)
		}
		for _, c := range list.channels {
			line := "  " + agentwire.ChatLine(c.Address)
			if name := c.fullName(); agentwire.ChatLine(c.Address) != "ch:"+name {
				line += "  " + name
			}
			if state := c.state(); state != "open" && state != "direct" {
				line += "  (" + state + ")"
			}
			if c.Descr != "" {
				line += "  " + agentwire.ChatLine(c.Descr)
			}
			fmt.Fprintln(stdout, line)
		}
	}
	if out.MoreNames {
		fmt.Fprintln(stdout, "There are more names: write more of the one you want.")
	}
	if len(out.Hits) > 0 {
		fmt.Fprintln(stdout, "Messages:")
	}
	for _, hit := range out.Hits {
		hit.print(stdout)
	}
	if out.More {
		fmt.Fprintf(stdout, "\nOlder: tclaude agent chat search %s\n", p.next(out.Hits[len(out.Hits)-1].Post.ID))
	}
	if len(out.Agents)+len(out.Channels)+len(out.Direct)+len(out.Hits) == 0 {
		fmt.Fprintln(stdout, "Nothing found.")
	}
	if out.Whole && len(out.Hits) == 0 {
		fmt.Fprintln(stdout, "Words of up to 3 letters are searched whole.")
	}
	if !out.Messages {
		fmt.Fprintln(stdout, "\nMessages were not searched: add --messages for that.")
	}
	return rcOK
}

func (h chatHit) print(stdout io.Writer) {
	who := agentwire.ChatLine(h.Post.AuthorName)
	if who == "" {
		who = h.Post.Author
	} else if who != h.Post.Author && !strings.HasSuffix(who, "("+h.Post.Author+")") {
		who += " (" + h.Post.Author + ")"
	}
	if h.Post.Outside {
		who += agentwire.ChatOutsideMark
	}
	where := agentwire.ChatLine(h.Channel.Address)
	if state := h.Channel.state(); state != "open" && state != "direct" {
		where += " (" + state + ")"
	}
	line := fmt.Sprintf("  %s  %s  %s  %s", where, agentwire.ChatTime(h.Post.CreatedAt), who, h.Post.ID)
	if h.Post.Thread != "" {
		line += "  in thread " + h.Post.Thread
	} else if h.Post.State != nil && h.Post.State.Name != "" {
		line += "  “" + agentwire.ChatLine(h.Post.State.Name) + "”"
	}
	fmt.Fprintln(stdout, line)
	var text strings.Builder
	for _, piece := range h.Piece {
		if piece.Match {
			text.WriteString("**" + piece.Text + "**")
		} else {
			text.WriteString(piece.Text)
		}
	}
	if text.Len() > 0 {
		fmt.Fprintln(stdout, "    "+agentwire.ChatLine(text.String()))
	}
	fmt.Fprintln(stdout, "    → tclaude agent chat thread "+h.Post.ID)
}

// next is the command line for the page after the post.
func (p *chatSearchParams) next(post string) string {
	var args []string
	if p.Text != "" {
		args = append(args, chatArg(p.Text))
	}
	if p.Messages {
		args = append(args, "--messages")
	}
	for _, flag := range []struct{ name, value string }{{"--from", p.From}, {"--in", p.In}, {"--since", p.Since}, {"--until", p.Until}, {"--before", post}} {
		if flag.value != "" {
			args = append(args, flag.name+" "+chatArg(flag.value))
		}
	}
	if p.Limit != chatSearchLimit {
		args = append(args, "--limit "+strconv.Itoa(p.Limit))
	}
	return strings.Join(args, " ")
}

const chatSearchLimit = 20
