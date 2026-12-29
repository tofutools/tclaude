package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// chatPostCmd is `agent message` for the chat alone, so that a mistyped channel is refused
// and does not go to an agent of that name.
func chatPostCmd() *cobra.Command {
	return messageLikeCmd(boa.CmdT[messageParams]{
		Use:   "post",
		Short: "Post in a channel (ch:…) or write a direct message (dm:…)",
		Long: "Does what `tclaude agent message` does with a channel, a direct message (dm:ann, dm:operator) or, with --thread, an answer " +
			"in a post's thread. --dry-run posts nothing and says whom it would tell. An agent that the post names and that is not in the " +
			"channel is not told: the command says so, and --absent add, invite or dm does something about it at once.",
	}, func(p *messageParams, stdout, stderr io.Writer, stdin io.Reader) int {
		if err := normalizeMessageTarget(p); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return rcInvalidArg
		}
		p.toSet, p.recipientSet, p.To, p.Recipient = false, false, "", ""
		if !isChatTarget(p.Target) {
			fmt.Fprintf(stderr, "Error: %s is no place in the chat: write ch:<channel>, or dm:<agent> for one agent\n", agentwire.ChatLine(p.Target))
			return rcInvalidArg
		}
		p.chatOnly = true
		return runMessage(p, stdout, stderr, stdin)
	})
}

func chatReplyCmd() *cobra.Command {
	return replyLikeCmd("Answer a post that reached you, by its number, or any post by its id (po_…)",
		"The same as `tclaude agent reply`. The answer goes in the post's thread.")
}

// runReplyToPost answers in the thread of a post.
func runReplyToPost(p *replyParams, stdout, stderr io.Writer, stdin io.Reader) int {
	// A channel need not be named with a thread.
	in := &messageParams{Thread: p.ID, ReplyTo: p.ID, only: !p.All, all: p.All, Text: p.Text, Body: p.Body, Stdin: p.Stdin, File: p.File, Attach: p.Attach, Subject: p.Subject, Force: p.Force, Seen: p.Seen}
	body := ""
	if p.Text != "" || p.Body != "" || p.Stdin || p.File != "" || len(p.Attach) == 0 {
		var rc int
		if body, rc = readBody(in, stdin, stderr); rc != rcOK {
			return rc
		}
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	rc, handled := runMessageChat(in, body, stdout, stderr)
	if !handled {
		return chatOffError(stderr)
	}
	return rc
}

// chatDryRun says whom the post would tell.
func chatDryRun(p *messageParams, payload map[string]any, stdout, stderr io.Writer) (rc int, handled bool) {
	var raw json.RawMessage
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/chat/wakes", payload, &raw, agentwire.DaemonOpts{}); chatIsOff(err) {
		return rcOK, false
	} else if err != nil {
		return chatFail(stderr, err), true
	}
	if p.JSON {
		return printKnowledgeJSON(stdout, raw), true
	}
	var out chatPosted
	if err := json.Unmarshal(raw, &out); err != nil {
		return chatFail(stderr, err), true
	}
	if out.Refused != "" {
		fmt.Fprintf(stderr, "Error: %s\n", agentwire.ChatLine(out.Refused))
		return rcInvalidArg, true
	}
	where := out.where()
	if p.Target != "" {
		where = agentwire.ChatLine(p.Target)
	}
	fmt.Fprintf(stdout, "Nothing is posted. In %s this would tell:\n", where)
	why := map[string]string{"asked": "it is asked", "named": "it is named", "thread": "it is in the thread", "everyone": "@channel is in it", "admin": "it is an admin of the channel", "steward": "it is in the channel as the Steward", "owner": "it owns the group", "direct": "it is written to"}
	for _, w := range out.Wakes {
		reason := why[w.Why]
		if reason == "" {
			reason = w.Why
		}
		line := "  " + agentwire.ChatLine(w.Name) + "  " + reason
		if !w.Online {
			line += ", offline"
		}
		fmt.Fprintln(stdout, line)
	}
	for _, t := range out.ToldThere {
		if t.Untold == "" {
			fmt.Fprintln(stdout, "  "+agentwire.ChatLine(t.Name)+"  "+why[t.Why]+", on another machine")
		}
	}
	if len(out.Wakes)+len(out.ToldThere) == 0 {
		fmt.Fprintln(stdout, "  no agent; whoever reads the channel finds it there")
	}
	out.printToldThere(stdout)
	out.printNames(stdout)
	out.printAbsent(stdout, p.Absent)
	return rcOK, true
}

type chatReadParams struct {
	What string `pos:"true" optional:"true" help:"A channel (ch:…, dm:…), or any post of a thread (po_…)"`
	All  bool   `long:"all" help:"Everything, but for posts that name you and that you have not seen"`
}

func chatReadCmd() *cobra.Command {
	return boa.CmdT[chatReadParams]{
		Use: "read", Short: "Mark a channel or a thread as read without printing it, or --all",
		Long: "Marks a channel with the threads in it that you are in, one thread, or with --all everything. --all leaves out posts that " +
			"name you and that you have not seen, with what follows them in the same place, and says how to read them. Messages in " +
			"your mailbox stay as they are, and a thread that waits for you goes on waiting.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatReadParams, _ *cobra.Command, _ []string) {
			chatExit(runChatRead(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatRead(p *chatReadParams, stdout, stderr io.Writer) int {
	if (p.What == "") == !p.All {
		fmt.Fprintln(stderr, "Error: give a channel or a thread, or --all")
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	body, done := map[string]any{"channel": p.What, "all": true}, agentwire.ChatLine(p.What)+" is read."
	if p.All {
		body, done = map[string]any{"everything": true}, "Everything is read."
	} else if len(p.What) > 3 && p.What[:3] == "po_" {
		body, done = map[string]any{"thread": p.What}, "The thread is read."
	}
	var out struct {
		Left []struct {
			Channel string `json:"channel"`
			Thread  string `json:"thread,omitempty"`
			Posts   int    `json:"posts"`
			Read    string `json:"read"`
		} `json:"left"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/chat/read", body, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	posts := 0
	for _, l := range out.Left {
		posts += l.Posts
	}
	if posts == 0 {
		fmt.Fprintln(stdout, done)
		return rcOK
	}
	if !p.All {
		fmt.Fprintf(stdout, "The thread's answers are read. The post it starts at is one of the channel's, and still new:\n  %s\n", out.Left[0].Read)
		return rcOK
	}
	noun := "posts that are for you, and what follows them there"
	if posts == 1 {
		noun = "post that is for you, and what follows it there"
	}
	fmt.Fprintf(stdout, "Everything is read but %d %s:\n", posts, noun)
	for _, l := range out.Left {
		fmt.Fprintf(stdout, "  %d in %s  → %s\n", l.Posts, agentwire.ChatLine(l.Channel), l.Read)
	}
	return rcOK
}

type chatFollowParams struct {
	Thread string `pos:"true" help:"Any post in the thread (po_…)"`
}

func chatFollowCmd(use, short string, follow bool) *cobra.Command {
	return boa.CmdT[chatFollowParams]{
		Use: use, Short: short,
		Long: "You are told of each answer in a thread that you wrote in or were named in. After unfollow you are not, and its answers are " +
			"not new for you, until a post there names or asks you, or you write in it again. What the operator writes there " +
			"reaches you all the same.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatFollowParams, _ *cobra.Command, _ []string) {
			chatExit(runChatFollow(p.Thread, follow, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatFollow(thread string, follow bool, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Thread string `json:"thread"`
	}
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": thread, "follow": follow}, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if follow {
		fmt.Fprintf(stdout, "You follow %s.\n", out.Thread)
		return rcOK
	}
	fmt.Fprintf(stdout, "You do not follow %s any more, unless somebody names or asks you there.\n", out.Thread)
	return rcOK
}
