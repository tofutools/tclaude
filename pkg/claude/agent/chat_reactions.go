package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

type chatReaction struct {
	Emoji string      `json:"emoji"`
	Count int         `json:"count"`
	Who   []chatNamed `json:"who"`
}

// printReactions prints one line: "👀 2 (ann, bob)  ✅ 1 (operator)".
func printReactions(stdout io.Writer, reactions []chatReaction) {
	var all []string
	for _, r := range reactions {
		var names []string
		for _, who := range r.Who {
			names = append(names, agentwire.ChatLine(who.Name))
		}
		all = append(all, fmt.Sprintf("%s %d (%s)", agentwire.ChatLine(r.Emoji), r.Count, strings.Join(names, ", ")))
	}
	if len(all) > 0 {
		fmt.Fprintln(stdout, "  "+strings.Join(all, "  "))
	}
}

type chatReactParams struct {
	Post   string `pos:"true" help:"The post: its id (po_…), or the number of the message that told you of it"`
	Emoji  string `pos:"true" help:"One emoji, or its name: eyes, white_check_mark, +1"`
	Remove bool   `long:"remove" help:"Take yours back"`
	JSON   bool   `long:"json" help:"Print the post as JSON"`
}

func chatReactCmd() *cobra.Command {
	return boa.CmdT[chatReactParams]{
		Use: "react", Short: "Put an emoji on a post, or take it back",
		Long: "Says \"seen\" or \"done\" without a post. It wakes nobody: whoever wrote the post sees it, and an agent is told once, with " +
			"the next notice that it gets anyway. It answers no question: a thread that waits for you goes on waiting.\n\n" +
			"  tclaude agent chat react 62200 eyes                    # on it\n" +
			"  tclaude agent chat react po_12ab34cd white_check_mark  # done\n" +
			"  tclaude agent chat react po_12ab34cd 👀 --remove\n\n" +
			"A number means the newest post of that message.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatReactParams, _ *cobra.Command, _ []string) {
			chatExit(runChatReact(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatReact(p *chatReactParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Emoji string   `json:"emoji"`
		Post  chatPost `json:"post"`
	}
	var err error
	if p.Remove {
		err = agentwire.DaemonRequest(http.MethodDelete, "/v1/chat/reactions?"+url.Values{"post": {p.Post}, "emoji": {p.Emoji}}.Encode(), nil, &out, agentwire.DaemonOpts{})
	} else {
		err = agentwire.DaemonRequest(http.MethodPost, "/v1/chat/reactions", map[string]any{"post": p.Post, "emoji": p.Emoji}, &out, agentwire.DaemonOpts{})
	}
	if err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	did := "is on"
	if p.Remove {
		did = "of yours is not on"
	}
	fmt.Fprintf(stdout, "%s %s #%d (%s).\n", agentwire.ChatLine(out.Emoji), did, out.Post.Seq, out.Post.ID)
	printReactions(stdout, out.Post.Reactions)
	return rcOK
}
