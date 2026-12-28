package agent

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// Board tasks of a thread.

type chatThreadTask struct {
	ID        string     `json:"id"`
	Hidden    bool       `json:"hidden,omitempty"`
	Gone      string     `json:"gone,omitempty"`
	Group     string     `json:"group,omitempty"`
	Title     string     `json:"title,omitempty"`
	Stage     string     `json:"stage,omitempty"`
	StageName string     `json:"stage_name,omitempty"`
	Status    string     `json:"status,omitempty"`
	Blocked   string     `json:"blocked,omitempty"`
	Archived  bool       `json:"archived,omitempty"`
	Assignee  *chatNamed `json:"assignee,omitempty"`
	PR        *struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
		State  string `json:"state,omitempty"`
	} `json:"pr,omitempty"`
}

func (t chatThreadTask) closed() bool {
	return t.Status == "done" || t.Status == "dropped" || t.Gone != ""
}

func (t chatThreadTask) String() string {
	switch {
	case t.Hidden:
		return t.ID + "  a task on another board"
	case t.Gone != "":
		return t.ID + "  " + agentwire.ChatLine(t.Gone)
	}
	out := t.ID + "  " + agentwire.ChatLine(t.Title) + "  " + agentwire.ChatLine(t.StageName)
	if t.Blocked != "" {
		out += ", blocked: " + agentwire.ChatLine(t.Blocked)
	}
	if t.Assignee != nil && t.Assignee.Name != "" {
		out += "  " + agentwire.ChatLine(t.Assignee.Name)
	}
	if t.PR != nil {
		out += fmt.Sprintf("  #%d", t.PR.Number)
		if t.PR.State != "" {
			out += " " + agentwire.ChatLine(t.PR.State)
		}
	}
	return out
}

// taskWords is what the line of a thread says of its tasks.
func (t chatThread) taskWords() string {
	switch len(t.Tasks) {
	case 0:
		return ""
	case 1:
		if one := t.Tasks[0]; one.StageName != "" {
			return "  task: " + agentwire.ChatLine(one.Title) + " (" + agentwire.ChatLine(one.StageName) + ")"
		}
		return "  1 task"
	}
	done, dropped, deleted := 0, 0, 0
	for _, one := range t.Tasks {
		switch {
		case one.Gone != "":
			deleted++
		case one.Status == "done":
			done++
		case one.Status == "dropped":
			dropped++
		}
	}
	words := fmt.Sprintf("  %d tasks, %d done", len(t.Tasks), done)
	if dropped > 0 { // so that one sees how many remain
		words += fmt.Sprintf(", %d dropped", dropped)
	}
	if deleted > 0 {
		words += fmt.Sprintf(", %d deleted", deleted)
	}
	return words
}

func printChatThreadTasks(stdout io.Writer, t chatThread) {
	if len(t.Tasks) == 0 {
		return
	}
	fmt.Fprintln(stdout, "\nTasks:")
	open := false
	for _, one := range t.Tasks {
		fmt.Fprintln(stdout, "  "+one.String())
		open = open || !one.closed()
	}
	if !open && !t.Done && t.Proposed == nil && !strings.Contains(t.Thread, "@") {
		fmt.Fprintf(stdout, "All of them are done. Is the thread done? tclaude agent chat done %s, with --propose if somebody else began it\n", t.Thread)
	}
}

type chatTaskParams struct {
	Thread string `pos:"true" help:"Any post in the thread (po_…)"`
	Task   string `pos:"true" help:"The board task (tk_…)"`
	JSON   bool   `long:"json" help:"Print as JSON"`
}

func chatTaskCmd() *cobra.Command {
	one := func(use, short, field string) *cobra.Command {
		return boa.CmdT[chatTaskParams]{
			Use: use, Short: short,
			ParamEnrich: common.DefaultParamEnricher(),
			RunFunc: func(p *chatTaskParams, _ *cobra.Command, _ []string) {
				chatExit(runChatTask(p, field, cliStdout, cliStderr))
			},
		}.ToCobra()
	}
	return boa.CmdT[boa.NoParams]{
		Use: "task", Short: "Link board tasks to a thread, which then shows them and their stage",
		Long: "A thread can have several tasks of a group's Task board, and a task can be on several threads. The thread shows each as " +
			"the board has it: a task that moves on writes nothing in the thread and wakes nobody. Linking needs that you can post " +
			"in the channel and read the board. Who cannot read the board sees only that there is a task. " +
			"A new task is linked as it is made with: tclaude agent taskboard add … --thread <po_…>",
		SubCmds: []*cobra.Command{
			one("add", "Link a task to a thread", "link_task"),
			one("rm", "Take a task off a thread; the task itself stays", "unlink_task"),
		},
		ParamEnrich: common.DefaultParamEnricher(),
	}.ToCobra()
}

func runChatTask(p *chatTaskParams, field string, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var t chatThread
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/chat/threads", map[string]any{"thread": p.Thread, field: p.Task}, &t, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, t)
	}
	if len(t.Tasks) == 0 {
		fmt.Fprintf(stdout, "The thread %s has no tasks.\n", t.Thread)
		return rcOK
	}
	fmt.Fprintf(stdout, "The thread %s has:\n", t.Thread)
	for _, one := range t.Tasks {
		fmt.Fprintln(stdout, "  "+one.String())
	}
	return rcOK
}
