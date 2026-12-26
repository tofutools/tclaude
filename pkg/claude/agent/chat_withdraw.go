package agent

import (
	"fmt"
	"io"
	"net/http"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/common"
)

type chatAsked struct {
	To    chatNamed `json:"to"`
	Ended *struct {
		By  chatNamed `json:"by"`
		Why string    `json:"why,omitempty"`
		At  string    `json:"at"`
	} `json:"ended,omitempty"`
	Words     bool `json:"words,omitempty"`
	CanEnd    bool `json:"can_end,omitempty"`
	CanReopen bool `json:"can_reopen,omitempty"`
}

// printEnded says under a question that it needs no answer.
func printEnded(stdout io.Writer, p chatPost) {
	if p.Asked == nil || p.Asked.Ended == nil {
		return
	}
	end := p.Asked.Ended
	line := "    No longer relevant"
	if end.By.ID == p.Author {
		line = "    Withdrawn"
	}
	line += " (" + chatLine(end.By.Name) + ")"
	if end.Why != "" {
		line += ": " + chatLine(end.Why)
	}
	fmt.Fprintln(stdout, line)
}

type chatWithdrawParams struct {
	Post string `pos:"true" help:"The question (po_…)"`
	Why  string `pos:"true" optional:"true" help:"Why, in one line: it goes to the thread, and reaches who was asked"`
	Undo bool   `long:"undo" help:"Open the question again"`
	JSON bool   `long:"json" help:"Print as JSON"`
}

func chatWithdrawCmd() *cobra.Command {
	return boa.CmdT[chatWithdrawParams]{
		Use: "withdraw", Short: "End a question that needs no answer any more",
		Long: "Ends a question that you asked, with options or without: its thread waits for nobody then, and the question says that it is " +
			"withdrawn. Do it as soon as you don't need the answer. Without a reason nobody is told.\n\n" +
			"A question that you are asked ends the same way when it is not relevant any more; whoever asked is told.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatWithdrawParams, _ *cobra.Command, _ []string) {
			chatExit(runChatWithdraw(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatWithdraw(p *chatWithdrawParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Question string `json:"question"`
		Ended    bool   `json:"ended"`
		Post     string `json:"post,omitempty"`
	}
	body := map[string]any{"question": p.Post, "end": !p.Undo, "why": p.Why, "key": uuid.NewString()}
	if err := DaemonRequest(http.MethodPatch, "/v1/chat/questions", body, &out, DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	switch {
	case p.JSON:
		return printJSON(stdout, out)
	case !out.Ended:
		fmt.Fprintf(stdout, "The question %s is open again.\n", out.Question)
	case out.Post != "":
		fmt.Fprintf(stdout, "The question %s is ended, as %s says in its thread.\n", out.Question, out.Post)
	default:
		fmt.Fprintf(stdout, "The question %s is ended. Nobody was told.\n", out.Question)
	}
	return rcOK
}
