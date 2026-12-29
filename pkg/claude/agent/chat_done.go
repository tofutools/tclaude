package agent

import (
	"fmt"
	"io"
	"net/http"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// Closing a thread, proposing it as done for somebody else to confirm, and opening it again.

type chatDoneParams struct {
	Thread  string `pos:"true" help:"Any post in the thread (po_…)"`
	Text    string `pos:"true" optional:"true" help:"Posted as an answer in the thread, such as what was done"`
	Propose bool   `long:"propose" help:"Do not mark it: say that it is done, for whoever began the thread to confirm"`
	Ask     string `long:"ask" optional:"true" help:"With --propose: who confirms instead (name, agent id, or operator)"`
	Key     string `long:"key" optional:"true" help:"Your own key for the post that goes with it. A second time with it posts nothing more"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func chatDoneCmd() *cobra.Command {
	return boa.CmdT[chatDoneParams]{
		Use: "done", Short: "Mark a thread done, or with --propose let whoever began it confirm that it is",
		Long: "Marks a thread done. Whoever can post in the channel can. It waits for nobody afterwards.\n\n" +
			"A text is posted in the thread by this command: don't post it before as well.\n\n" +
			"With --propose it stays open until it is confirmed: use that for what somebody else reported or asked for. Whoever began " +
			"the thread confirms; for a thread of your own the one that the text names, or else the last other one who wrote in it.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatDoneParams, _ *cobra.Command, _ []string) {
			if p.Ask != "" && !p.Propose {
				fmt.Fprintln(cliStderr, "Error: --ask goes with --propose")
				chatExit(rcInvalidArg)
				return
			}
			body := map[string]any{"done": true, "body": p.Text, "key": p.Key}
			if p.Propose {
				body = map[string]any{"propose": true, "ask": p.Ask, "body": p.Text, "key": p.Key}
			}
			chatExit(runChatThreadState(p.Thread, body, p.JSON, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatConfirmParams struct {
	Thread string `pos:"true" help:"Any post in the thread (po_…)"`
	Text   string `pos:"true" optional:"true" help:"An answer in the thread that goes with it"`
	Key    string `long:"key" optional:"true" help:"Your own key for the post that goes with it. A second time with it posts nothing more"`
	JSON   bool   `long:"json" help:"Print as JSON"`
}

func chatConfirmCmd() *cobra.Command {
	return boa.CmdT[chatConfirmParams]{
		Use: "confirm", Short: "Confirm that a thread is done, as somebody proposed",
		Long:        "Marks a thread done that somebody proposed as done. When it is not done, say what is missing: chat reopen <po_…> \"…\".",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatConfirmParams, _ *cobra.Command, _ []string) {
			chatExit(runChatThreadState(p.Thread, map[string]any{"done": true, "confirm": true, "body": p.Text, "key": p.Key}, p.JSON, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatReopenParams struct {
	Thread string `pos:"true" help:"Any post in the thread (po_…)"`
	Text   string `pos:"true" optional:"true" help:"What is missing: an answer in the thread, which reaches who thought it was done"`
	Key    string `long:"key" optional:"true" help:"Your own key for the post that goes with it. A second time with it posts nothing more"`
	JSON   bool   `long:"json" help:"Print as JSON"`
}

func chatReopenCmd() *cobra.Command {
	return boa.CmdT[chatReopenParams]{
		Use: "reopen", Short: "Open a thread again, or say that it is not done yet",
		Long:        "Opens a thread that is done, or that somebody proposed as done. Without a text nobody is told.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatReopenParams, _ *cobra.Command, _ []string) {
			chatExit(runChatThreadState(p.Thread, map[string]any{"done": false, "body": p.Text, "key": p.Key}, p.JSON, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatThreadState(thread string, body map[string]any, asJSON bool, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	body["thread"] = thread
	if body["key"] == "" {
		body["key"] = uuid.NewString()
	}
	var t chatThread
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/chat/threads", body, &t, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if asJSON {
		return printJSON(stdout, t)
	}
	if p := t.Posted; p != nil {
		fmt.Fprintf(stdout, "Posted in %s: #%d (%s). ", chatPosted{Kind: p.Kind, Channel: p.Channel, Address: p.Address}.where(), p.Seq, p.ID)
	}
	switch {
	case t.Done:
		fmt.Fprintf(stdout, "The thread %s is done.\n", t.Thread)
	case t.Proposed != nil:
		fmt.Fprintf(stdout, "The thread %s is proposed as done; %s confirms.\n", t.Thread, agentwire.ChatLine(t.Proposed.To.Name))
	default:
		fmt.Fprintf(stdout, "The thread %s is open.\n", t.Thread)
	}
	if t.Posted != nil {
		silentMail(t.Posted.Waking, stdout)
	}
	printChatHint(stdout, t.Hint)
	return rcOK
}

type chatRenameParams struct {
	Thread string  `pos:"true" help:"Any post in the thread (po_…)"`
	Name   *string `pos:"true" optional:"true" help:"Its name, up to 120 characters on one line; \"\" takes it away"`
	JSON   bool    `long:"json" help:"Print as JSON"`
}

func chatRenameCmd() *cobra.Command {
	return boa.CmdT[chatRenameParams]{
		Use: "rename", Short: "Give a thread that you began a name of its own",
		Long: "Names a thread, which is else called after the first line of its first post. Only who began it can, and the operator. " +
			"The post stays as it is, and nobody is told. To rename a channel: chat channels edit --name.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatRenameParams, _ *cobra.Command, _ []string) {
			chatExit(runChatRename(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatRename(p *chatRenameParams, stdout, stderr io.Writer) int {
	if p.Name == nil {
		fmt.Fprintln(stderr, `Error: what is it to be called? "" takes its name away`)
		return rcInvalidArg
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var t chatThread
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": p.Thread, "name": *p.Name}, &t, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	switch {
	case p.JSON:
		return printJSON(stdout, t)
	case t.Name == "":
		fmt.Fprintf(stdout, "The thread %s has no name of its own.\n", t.Thread)
	default:
		fmt.Fprintf(stdout, "The thread %s is called “%s”.\n", t.Thread, agentwire.ChatLine(t.Name))
	}
	return rcOK
}
