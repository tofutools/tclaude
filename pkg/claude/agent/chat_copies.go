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

// A new thread from posts of another one.

type chatCopied struct {
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	WrittenAt  string `json:"written_at"`
	N          int    `json:"n"`
	Of         int    `json:"of"`
	Post       string `json:"post,omitempty"`
	Gone       bool   `json:"gone,omitempty"`
}

// String is what follows the head of a copy: when the original was written, and where it is.
func (c *chatCopied) String() string {
	switch {
	case c == nil:
		return ""
	case c.Gone:
		return "  written " + agentwire.ChatTime(c.WrittenAt) + ", the original is deleted"
	case c.Post == "":
		return "  written " + agentwire.ChatTime(c.WrittenAt)
	}
	return "  written " + agentwire.ChatTime(c.WrittenAt) + " as " + c.Post
}

type chatContinued struct {
	Thread  string `json:"thread"`
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
	Posts   int    `json:"posts"`
}

func chatPostCount(n int) string {
	if n == 1 {
		return "1 post"
	}
	return fmt.Sprintf("%d posts", n)
}

func printContinued(stdout io.Writer, threads []chatContinued) {
	for _, t := range threads {
		name := ""
		if t.Name != "" {
			name = " (" + agentwire.ChatLine(t.Name) + ")"
		}
		fmt.Fprintf(stdout, "  ↳ continued in %s, thread %s%s, with %s from here\n", chatArg(t.Address), t.Thread, name, chatPostCount(t.Posts))
	}
}

type chatNewThreadParams struct {
	Post        string   `pos:"true" help:"The post to start from (po_…)"`
	Channel     string   `pos:"true" optional:"true" help:"Where the new thread goes (ch:…); the same channel when left out"`
	Text        string   `pos:"true" optional:"true" help:"Your own words, as an answer below the copies"`
	With        []string `long:"with" optional:"true" help:"One more post of the same thread to copy (po_…); can be given several times"`
	AllAfter    bool     `long:"all-after" help:"Copy every post that follows in the thread too"`
	Fold        bool     `long:"fold" help:"Make the posts one line in the old thread, for everybody, that leads to the new one"`
	Name        string   `long:"name" optional:"true" help:"What the new thread is called, up to 120 characters"`
	FromPrivate bool     `long:"from-private" help:"The posts are from a private channel or a direct message, and those in the other channel may see them"`
	Key         string   `long:"key" optional:"true" help:"Your own key for this. A second time with it makes nothing more"`
	JSON        bool     `long:"json" help:"Print as JSON"`
}

func chatNewThreadCmd() *cobra.Command {
	return boa.CmdT[chatNewThreadParams]{
		Use: "new-thread", Short: "Start a new thread with copies of posts from another one",
		Long: "Copies one or more posts of a thread, with their files, into a new thread, in the same channel or in another one. " +
			"Each copy shows who wrote it, when, and who copied it. It stays as it is now, whatever happens to the original. " +
			"The new thread is yours: you can rename it, mark it done, or delete it. At most 200 posts at once.\n\n" +
			"  tclaude agent chat new-thread po_… --all-after --name \"Slow pictures\"\n" +
			"  tclaude agent chat new-thread po_… ch:design \"Can we talk about this here?\" --with po_…\n\n" +
			"Those who wrote the posts are told once. Whoever the copied text names is not told again; a name in your own words works as always. " +
			"Tasks and pull requests of the old thread stay there. The old thread says where it was continued. With --fold the posts are one line there; 'chat unfold' undoes that.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatNewThreadParams, _ *cobra.Command, _ []string) {
			chatExit(runChatNewThread(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatNewThread(p *chatNewThreadParams, stdout, stderr io.Writer) int {
	if p.AllAfter && len(p.With) > 0 {
		fmt.Fprintln(stderr, "Error: --all-after copies what --with would name; give one of them")
		return rcInvalidArg
	}
	if p.Text == "" && p.Channel != "" && !isChatTarget(p.Channel) {
		p.Channel, p.Text = "", p.Channel // the channel was left out
	}
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	if p.Key == "" {
		p.Key = uuid.NewString()
	}
	body := map[string]any{"posts": append([]string{p.Post}, p.With...), "all_after": p.AllAfter, "channel": p.Channel, "name": p.Name,
		"fold": p.Fold, "body": p.Text, "key": p.Key, "from_private": p.FromPrivate}
	var out struct {
		chatPosted
		Copied    int      `json:"copied"`
		FilesGone []string `json:"files_gone,omitempty"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/chat/copies", body, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	if !out.Created {
		fmt.Fprintf(stdout, "This key was used before: the thread is %s in %s.\n", out.Thread, out.where())
		return rcOK
	}
	fmt.Fprintf(stdout, "New thread %s in %s, with %s copied.\n", out.Thread, out.where(), chatPostCount(out.Copied))
	for _, name := range out.FilesGone {
		fmt.Fprintf(stdout, "The file %s was removed before and is not in the copy.\n", agentwire.ChatLine(name))
	}
	out.printOffline(stdout)
	if out.URL != "" {
		fmt.Fprintln(stdout, "In the dashboard: "+out.URL)
	}
	return rcOK
}
