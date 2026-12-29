package agent

import (
	"fmt"
	"io"
	"net/http"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// Posts that went on in a new thread are one line in the old one, when somebody folded them.

type chatFolded struct {
	Fold    int64  `json:"fold"`
	Thread  string `json:"thread"`
	Name    string `json:"name,omitempty"`
	Channel string `json:"channel_id"`
	Address string `json:"address"`
	By      string `json:"by"`
	ByName  string `json:"by_name,omitempty"`
	At      string `json:"at"`
	New     bool   `json:"new,omitempty"`
}

// chatFoldAway has only those of the posts folded that stay so: not the one that was asked for, by
// its id or its number.
func chatFoldAway(posts []chatPost, around string) []chatPost {
	out := append([]chatPost(nil), posts...)
	for i, p := range out {
		if around != "" && (around == p.ID || around == fmt.Sprint(p.Seq)) {
			out[i].Folded = nil
		}
		out[i].foldAway = out[i].Folded != nil
	}
	return out
}

func chatNotFolded(posts []chatPost) (out []chatPost) {
	for _, p := range posts {
		if !p.foldAway {
			out = append(out, p)
		}
	}
	return out
}

// printChatFolded prints the posts, with one line for those that follow each other and are folded
// for the same thread.
func printChatFolded(stdout io.Writer, posts []chatPost) {
	for i := 0; i < len(posts); {
		if !posts[i].foldAway {
			printChatPost(stdout, posts[i])
			i++
			continue
		}
		fold, from, unread := posts[i].Folded, i, 0
		for ; i < len(posts) && posts[i].foldAway && posts[i].Folded.Fold == fold.Fold; i++ {
			if posts[i].Folded.New {
				unread++
			}
		}
		fresh, name := "", ""
		if unread > 0 {
			fresh = fmt.Sprintf(", %d new for you,", unread)
		}
		if fold.Name != "" {
			name = " (" + agentwire.ChatLine(fold.Name) + ")"
		}
		fmt.Fprintf(stdout, "\n▸ %s%s continued in %s, thread %s%s, folded by %s, %s. --all prints them\n",
			chatPostCount(i-from), fresh, chatArg(fold.Address), fold.Thread, name, agentwire.ChatLine(fold.ByName), agentwire.ChatTime(fold.At))
	}
}

type chatFoldParams struct {
	Thread string `pos:"true" help:"The new thread, that the posts were copied into (po_…)"`
	JSON   bool   `long:"json" help:"Print as JSON"`
}

// chatFoldCmd is 'fold', or 'unfold'.
func chatFoldCmd(fold bool) *cobra.Command {
	use, short := "fold", "Make posts that went on in a new thread one line in the old one"
	long := "Whoever reads the old thread sees one line that leads to the new thread, instead of the posts. This is for everybody. " +
		"Nothing is deleted: 'chat thread --all' prints the posts, a search finds them, and 'chat unfold' undoes it. " +
		"A thread's first post and a question that waits for its answer always stay."
	if !fold {
		use, short = "unfold", "Show posts again that were folded in the old thread"
		long = "Everybody sees the posts again in the thread that they were copied from. To read them yourself, 'chat thread --all' is enough."
	}
	return boa.CmdT[chatFoldParams]{
		Use: use, Short: short, Long: long,
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatFoldParams, _ *cobra.Command, _ []string) {
			chatExit(runChatFold(p, fold, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatFold(p *chatFoldParams, fold bool, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Thread  string `json:"thread"`
		Folded  bool   `json:"folded"`
		Changed bool   `json:"changed"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/chat/folds", map[string]any{"thread": p.Thread, "folded": fold}, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	is := "unfolded"
	if fold {
		is = "folded"
	}
	if !out.Changed {
		is += " already"
	}
	fmt.Fprintf(stdout, "The posts that thread %s started with are %s where they came from.\n", out.Thread, is)
	return rcOK
}
