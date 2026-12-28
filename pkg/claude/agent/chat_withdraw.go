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
		By chatNamed `json:"by"`
		// How is withdrawn, dismissed or will_explain, "" from a machine that is older.
		How string `json:"how,omitempty"`
		Why string `json:"why,omitempty"`
		At  string `json:"at"`
	} `json:"ended,omitempty"`
	Words      bool `json:"words,omitempty"`
	CanEnd     bool `json:"can_end,omitempty"`
	CanDismiss bool `json:"can_dismiss,omitempty"`
	CanReopen  bool `json:"can_reopen,omitempty"`
}

// ChatWaitToHear is what an agent reads under the answer that dismissed its question, when an
// explanation follows.
const ChatWaitToHear = "Wait for that explanation: it comes in this thread and reaches you. Do not choose or go on by yourself."

// printEnded says under a question how it ended.
func printEnded(stdout io.Writer, p chatPost) {
	if p.Asked == nil || p.Asked.Ended == nil {
		return
	}
	end := p.Asked.Ended
	line := "    Dismissed"
	if p.Choices != nil {
		line += ", no option was chosen"
	}
	if end.How == "will_explain" {
		line += "; what to do instead is to be explained in the thread"
	} else if end.By.ID == p.Author {
		line = "    Withdrawn"
	}
	line += " (" + chatLine(end.By.Name) + ")"
	if end.Why != "" {
		line += ": " + chatLine(end.Why)
	}
	fmt.Fprintln(stdout, line)
}

type chatWithdrawParams struct {
	Post    string `pos:"true" help:"The question (po_…)"`
	Why     string `pos:"true" optional:"true" help:"Why, in one line: it goes to the thread, and reaches who was asked"`
	Explain bool   `long:"explain" help:"You are asked, no option fits, and you will say in the thread what to do instead: whoever asked waits for that"`
	Undo    bool   `long:"undo" help:"Open the question again"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func chatWithdrawCmd() *cobra.Command {
	return boa.CmdT[chatWithdrawParams]{
		Use: "withdraw", Short: "End a question that needs no answer any more",
		Long: "Ends a question that you asked, with options or without: its thread waits for nobody then, and the question says that it is " +
			"withdrawn. Do it as soon as you don't need the answer. Without a reason nobody is told.\n\n" +
			"A question that you are asked is dismissed the same way: whoever asked is told that no option was chosen. With --explain they " +
			"are told to wait for what you write next in the thread.",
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
	body := map[string]any{"question": p.Post, "end": !p.Undo, "why": p.Why, "explain": p.Explain, "key": uuid.NewString()}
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
