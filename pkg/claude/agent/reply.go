package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/common"
)

type replyParams struct {
	ID      string   `pos:"true" help:"Message ID to reply to (from inbox ls)"`
	Text    string   `pos:"true" optional:"true" help:"Reply body (or use --body / --stdin / --file)"`
	Body    string   `long:"body" optional:"true" help:"Reply body as a flag instead of positional text"`
	Subject string   `long:"subject" short:"s" optional:"true" help:"Override the auto-generated 'Re: …' subject"`
	Stdin   bool     `long:"stdin" help:"Read body from stdin"`
	File    string   `long:"file" short:"f" optional:"true" help:"Read body from a file ('-' reads stdin). Sidesteps shell quoting — best for long, multi-line, or backtick-containing bodies (the shell eats backticks from an inline body)."`
	Attach  []string `long:"attach" collection:"array" short:"a" optional:"true" help:"Attach a file you can read (repeatable, 20 files of any type and 256 MiB at most together). Not on a reply to a remote message."`
	Seen    int64    `long:"seen" optional:"true" help:"In the chat: the number of the newest post in the thread that you have read. The answer is held if others have written after it. The printed commands have it filled in"`
	All     bool     `long:"all" help:"In the chat: tell everybody in the thread. Without it only the author of the post that you answer, those whom you name, and whoever waits for this answer are told; @silent, @only or @channel in the text goes first"`
	Force   bool     `long:"force" help:"In the chat: send at once, also when others have written in the thread since you last read it. Without it the answer is held once and you see theirs"`
}

func replyCmd() *cobra.Command {
	return replyLikeCmd("Reply to a message in your inbox by ID",
		"Looks up the message, sends the body to its sender (Reply-To), and inherits a 'Re: <subject>' unless --subject is given. "+
			"With the id of a post in the chat (po_…) it answers in that post's thread. An answer in the chat keeps which post it is for, and tells its author and those whom it names; --all tells everybody in the thread.")
}

// replyLikeCmd is `agent reply`, or its other name `agent chat reply`.
func replyLikeCmd(short, long string) *cobra.Command {
	return boa.CmdT[replyParams]{
		Use:         "reply",
		Short:       short,
		Long:        long,
		ParamEnrich: common.DefaultParamEnricher(),
		InitFuncCtx: func(ctx *boa.HookContext, p *replyParams, _ *cobra.Command) error {
			boa.GetParamT(ctx, &p.ID).SetAlternativesFunc(completeInboxMessageIDs)
			return nil
		},
		RunFunc: func(p *replyParams, _ *cobra.Command, _ []string) {
			chatExit(runReply(p, cliStdout, cliStderr, os.Stdin))
		},
	}.ToCobra()
}

func runReply(p *replyParams, stdout, stderr io.Writer, stdin io.Reader) int {
	if strings.HasPrefix(p.ID, "po_") {
		return runReplyToPost(p, stdout, stderr, stdin)
	}
	id, err := strconv.ParseInt(p.ID, 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "Error: invalid message ID %q\n", p.ID)
		return rcInvalidArg
	}

	// Reuse readBody by adapting params (it is shared with `message`).
	body, status := readBody(&messageParams{
		Text:  p.Text,
		Body:  p.Body,
		Stdin: p.Stdin,
		File:  p.File,
	}, stdin, stderr)
	if status != rcOK {
		return status
	}
	if strings.TrimSpace(body) == "" {
		fmt.Fprintf(stderr, "Error: reply body is empty\n")
		return rcInvalidArg
	}

	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	return runReplyDaemon(id, p.Subject, body, p.Attach, p.Seen, p.All, p.Force, stdout, stderr)
}

func runReplyDaemon(id int64, subject, body string, attach []string, seen int64, all, force bool, stdout, stderr io.Writer) int {
	var raw json.RawMessage
	var resp struct {
		ID       int64  `json:"id"`
		Queued   bool   `json:"queued"`
		Pending  int    `json:"pending"`
		Waking   string `json:"waking"`
		ViaGroup string `json:"via_group"`

		FileLinks *notifyHumanFileOffer `json:"file_links"`
	}
	payload := map[string]any{
		"subject": subject,
		"body":    body,
		"crossed": crossedWord(force),
	}
	if seen != 0 {
		payload["seen"] = seen
	}
	if all {
		payload["all"] = true
	}
	if len(attach) > 0 {
		payload["later"] = true // only matters for an answer to another machine
	}
	rc, err := sendMessageWithFiles(fmt.Sprintf("/v1/messages/%d/reply", id), payload, attach, nil, &raw, stderr)
	if rc != rcOK {
		return rc
	}
	if err == nil && len(attach) > 0 {
		raw, err = waitForChatFiles(raw, stderr)
	}
	if rc, held := chatHeldBack(err, false, stdout); held {
		return rc
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return MapDaemonErrorToRC(err)
	}
	// An answer to a post, with the post's id as the id.
	var post struct {
		Chat bool `json:"chat"`
		chatPosted
	}
	if json.Unmarshal(raw, &post) == nil && post.Chat {
		fmt.Fprintf(stdout, "Answered in %s: #%d (%s).\n", post.where(), post.Seq, post.ID)
		post.printNames(stdout)
		post.printAbsent(stdout, "")
		post.printWaking(stdout)
		post.printAll(body, all, stdout)
		post.printOffline(stdout)
		post.printMute(stdout)
		post.printToldThere(stdout)
		post.Operator.print(stdout)
		offerChatFiles(post.FileLinks, stdout, stderr)
		post.printLink(stdout)
		post.Crossed.printAfter(stdout)
		return rcOK
	}
	if err := json.Unmarshal(raw, &resp); len(raw) > 0 && err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcIOFailure
	}
	// The inbox row is durable before the asynchronous nudge runs. Pending is
	// the target's unprocessed regular-message backlog, not a delivery verdict.
	state := queuedState(resp.Pending)
	// A reply to a direct (off-group) message has no routing group.
	via := "directly"
	if resp.ViaGroup != "" {
		via = fmt.Sprintf("via group %q", resp.ViaGroup)
	}
	fmt.Fprintf(stdout, "Sent reply #%d %s (%s)\n", resp.ID, via, state)
	silentMail(resp.Waking, stdout)
	offerChatFiles(resp.FileLinks, stdout, stderr)
	return rcOK
}
