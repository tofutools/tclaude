package agent

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/common"
)

type chatNamed struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// chatThread is a thread's state.
type chatThread struct {
	Thread    string     `json:"thread"`
	Name      string     `json:"name,omitempty"`
	Replies   int        `json:"replies"`
	LastSeq   int64      `json:"last_seq,omitempty"`
	LastAt    string     `json:"last_at,omitempty"`
	Done      bool       `json:"done"`
	WaitsFor  *chatNamed `json:"waits_for,omitempty"`
	Untold    string     `json:"waits_untold,omitempty"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt string     `json:"updated_at,omitempty"`
	Version   int64      `json:"version,omitempty"`
	// Start is the newest start of an agent in it.
	Start *chatStarted `json:"start,omitempty"`
	// Tasks are its board tasks.
	Tasks []chatThreadTask `json:"tasks,omitempty"`
	// PRs are its pull requests, in a list the first few, and MorePRs how many there are besides.
	PRs     []chatThreadPR `json:"prs,omitempty"`
	MorePRs int            `json:"prs_more,omitempty"`
	// Hint is a line for whoever changed it.
	Hint string `json:"hint,omitempty"`
	// Proposed: By thinks that it is done, and To is to confirm it.
	Proposed *struct {
		By   chatNamed `json:"by"`
		To   chatNamed `json:"to"`
		Post string    `json:"post"`
		At   string    `json:"at"`
	} `json:"proposed,omitempty"`
	// Posted is the post that just changed the state.
	Posted *struct {
		ID      string `json:"id"`
		Seq     int64  `json:"seq"`
		Address string `json:"address"`
		Channel string `json:"channel_name"`
		Kind    string `json:"kind"`
		Waking  string `json:"waking,omitempty"`
	} `json:"posted,omitempty"`
}

// untold says that whoever it waits for, on another machine, will not answer, "" when they can.
func (t chatThread) untold() string {
	switch t.Untold {
	case "":
		return ""
	case "closed":
		return ", who can't read it any more"
	}
	return ", who was not told"
}

func (t chatThread) String() string {
	out := ""
	if t.Name != "" {
		out = "  “" + agentwire.ChatLine(t.Name) + "”"
	}
	switch {
	case t.Replies == 1:
		out += "  1 reply"
	case t.Replies > 1:
		out += fmt.Sprintf("  %d replies", t.Replies)
	}
	if t.Done {
		out += "  done"
	}
	if t.WaitsFor != nil {
		out += "  waits for " + agentwire.ChatLine(t.WaitsFor.Name) + t.untold()
	}
	if t.Proposed != nil {
		out += fmt.Sprintf("  done? %s thinks so, %s confirms", agentwire.ChatLine(t.Proposed.By.Name), agentwire.ChatLine(t.Proposed.To.Name))
	}
	if t.Start != nil && t.Start.State == "failed" {
		out += "  @" + agentwire.ChatLine(t.Start.Name) + " couldn't be started"
	}
	out += t.taskWords() + t.prWords()
	return out
}

// chatPosted is the daemon's answer to a post or an edit.
type chatPosted struct {
	ID         string               `json:"id"`
	Seq        int64                `json:"seq"`
	Thread     string               `json:"thread"`
	ChannelID  string               `json:"channel_id"`
	Kind       string               `json:"kind"`
	Channel    string               `json:"channel_name"`
	Address    string               `json:"address"`
	Created    bool                 `json:"created"`
	Mentioned  []chatNamed          `json:"mentioned"`
	Unresolved []string             `json:"unresolved,omitempty"`
	Files      []chatFile           `json:"files,omitempty"`
	Channels   []agentwire.ChatLink `json:"channels,omitempty"`
	URL        string               `json:"url,omitempty"`
	// FileLinks asks for proofs of the files that the text names.
	FileLinks *notifyHumanFileOffer `json:"file_links,omitempty"`
	// Wakes are the agents that are told of the post.
	Wakes []chatWoken `json:"wakes,omitempty"`
	// Waking is "silent" or "only" when the post begins with that word, and Refused why a post
	// that is only tried would be refused for it.
	Waking  string `json:"waking,omitempty"`
	Refused string `json:"refused,omitempty"`
	// Absent are agents that the post names and that are not in the channel.
	Absent []chatAbsent `json:"absent,omitempty"`
	// ToldThere are those on linked machines whom a post here is for.
	ToldThere []chatToldThere `json:"told_there,omitempty"`
	// Operator is there for a question or a direct message to the operator who has a status.
	Operator *operatorNow `json:"operator,omitempty"`
	// MutedUntil is when the operator, who is asked, hears of this thread again.
	MutedUntil string `json:"muted_until,omitempty"`
	// Machine is the linked machine that the post is on, and Told whom it reaches there.
	Machine string      `json:"machine,omitempty"`
	Told    []chatNamed `json:"told,omitempty"`
	// Hint is a line for an agent that began a thread.
	Hint string `json:"hint,omitempty"`
	// Crossed is what the sender had not read.
	Crossed *chatCrossed `json:"crossed,omitempty"`
	// Mail is what became of the message that a changed direct message is.
	Mail *mailChange `json:"mail,omitempty"`
}

type chatToldThere struct {
	chatNamed
	Why    string `json:"why"`
	Untold string `json:"untold,omitempty"`
}

// printToldThere says who on a linked machine is not told of the post.
func (p chatPosted) printToldThere(stdout io.Writer) {
	for _, t := range p.ToldThere {
		if t.Untold != "" {
			fmt.Fprintf(stdout, "%s is not told of this: %s.\n", agentwire.ChatLine(t.Name), agentwire.ChatLine(t.Untold))
		}
	}
}

// printMuted says that the answer will take its time.
func (p chatPosted) printMuted(stdout io.Writer) {
	if p.MutedUntil != "" {
		fmt.Fprintf(stdout, "The operator muted this until %s: the question waits for them, and they see it then. Go on with something else meanwhile.\n", agentwire.ChatTime(p.MutedUntil))
	}
}

type chatWoken struct {
	chatNamed
	Why      string `json:"why"`
	Online   bool   `json:"online"`
	CanStart bool   `json:"can_start"`
	Mute     string `json:"mute"`
}

const chatOfflineMax = 5

// printWaking says what the word that the post begins with did.
func (p chatPosted) printWaking(stdout io.Writer) {
	names := []string{}
	for _, w := range p.Wakes {
		names = append(names, agentwire.ChatLine(w.Name))
	}
	switch {
	case p.Waking == agentwire.ChatSilent:
		fmt.Fprintln(stdout, "It wakes nobody: they find it when they next look.")
	case p.Waking == agentwire.ChatOnly && len(names) == 0 && len(p.ToldThere) == 0:
		fmt.Fprintln(stdout, "It wakes no agent.")
	case p.Waking == agentwire.ChatOnly && len(names) > 0:
		fmt.Fprintf(stdout, "Here it wakes only %s.\n", strings.Join(names, ", "))
	}
}

// printAll says how to tell the whole thread, when the answer alone chose whom it told.
func (p chatPosted) printAll(body string, all bool, stdout io.Writer) {
	if word, _ := agentwire.ChatWaking(body); !all && word == "" && p.Waking == agentwire.ChatOnly {
		fmt.Fprintln(stdout, "It answers one post, so its author is told and not the whole thread: --all does that.")
	}
}

// silentMail says that a message wakes nobody.
func silentMail(waking string, stdout io.Writer) {
	if waking == agentwire.ChatSilent {
		chatPosted{Waking: waking}.printWaking(stdout)
	}
}

// printOffline says who is told only when they start.
func (p chatPosted) printOffline(stdout io.Writer) {
	names := []string{}
	for _, w := range p.Wakes {
		if !w.Online {
			names = append(names, agentwire.ChatLine(w.Name))
		}
	}
	switch n := len(names); {
	case n == 0:
	case n == 1:
		fmt.Fprintf(stdout, "%s is offline and gets this when it starts.\n", names[0])
	case n > chatOfflineMax:
		fmt.Fprintf(stdout, "%s and %d more are offline and get this when they start.\n", strings.Join(names[:chatOfflineMax], ", "), n-chatOfflineMax)
	default:
		fmt.Fprintf(stdout, "%s are offline and get this when they start.\n", strings.Join(names, ", "))
	}
}

// printMute says who cannot answer in the chat.
func (p chatPosted) printMute(stdout io.Writer) {
	for _, w := range p.Wakes {
		switch w.Mute {
		case "":
		case "read":
			fmt.Fprintf(stdout, "%s cannot run tclaude, and this post cannot be given to it whole.\n", agentwire.ChatLine(w.Name))
		default:
			fmt.Fprintf(stdout, "%s gets this but cannot answer in the chat: it cannot run tclaude.\n", agentwire.ChatLine(w.Name))
		}
	}
}

// printLink is where the operator can open the post.
func (p chatPosted) printLink(stdout io.Writer) {
	if p.URL != "" {
		fmt.Fprintf(stdout, "In the dashboard: %s\n", p.URL)
	}
}

// where is the channel for the eye.
func (p chatPosted) where() string {
	if p.Kind == "direct" {
		return "the direct messages with " + agentwire.ChatLine(p.Channel)
	}
	return agentwire.ChatLine(p.Address)
}

// printNames says whom the post names, and which @words name nobody.
func (p chatPosted) printNames(stdout io.Writer) {
	names := []string{}
	for _, m := range p.Mentioned {
		if m.ID == "channel" {
			m.Name = "everybody in the channel"
		}
		names = append(names, agentwire.ChatLine(m.Name))
	}
	if len(names) > 0 {
		fmt.Fprintf(stdout, "It names %s.\n", strings.Join(names, ", "))
	}
	if p.Machine != "" {
		p.printThere(stdout)
		return
	}
	for _, l := range p.Channels {
		fmt.Fprintf(stdout, "#%s leads to %s.\n", agentwire.ChatLine(l.Text), agentwire.ChatLine(l.Address))
	}
	for _, word := range p.Unresolved {
		if word == "@channel" {
			fmt.Fprintln(stdout, "@channel names nobody: it takes the permission chat.mention.all.")
			continue
		}
		if word == "@operator" {
			fmt.Fprintln(stdout, "@operator does not reach the operator here: they are not in this channel. Ask with --ask operator; to a private channel you can add them.")
			continue
		}
		if strings.Contains(strings.TrimPrefix(word, "@"), "@") {
			fmt.Fprintf(stdout, "%s is not told: nobody of that name on another machine can be named in this channel. Write to them in a channel of theirs, or a message.\n", agentwire.ChatLine(word))
			continue
		}
		fmt.Fprintf(stdout, "%s names nobody: no agent here has that name, or more than one has. An agent's id works too (@agt_…).\n", agentwire.ChatLine(word))
	}
}

// printThere says whom a post on another machine reaches, and which @words name nobody there.
func (p chatPosted) printThere(stdout io.Writer) {
	names := []string{}
	for _, t := range p.Told {
		names = append(names, agentwire.ChatLine(t.Name))
	}
	if len(names) > 0 {
		fmt.Fprintf(stdout, "It reaches %s.\n", strings.Join(names, ", "))
	} else {
		fmt.Fprintln(stdout, "It reaches nobody there at once.")
	}
	for _, word := range p.Unresolved {
		fmt.Fprintf(stdout, "%s names nobody on %s.\n", agentwire.ChatLine(word), agentwire.ChatLine(p.Machine))
	}
}

type chatThreadParams struct {
	Post string `pos:"true" help:"Any post in the thread (po_…)"`
	All  bool   `long:"all" help:"Print the posts too that are folded because they went on in another thread"`
	ChatPageParams
}

func chatThreadCmd() *cobra.Command {
	return boa.CmdT[chatThreadParams]{
		Use: "thread", Short: "Read a thread: its first post and the newest page of answers",
		Long: "Prints the thread's first post and a page of its answers, oldest at the top, with the command for the next page " +
			"and the one to answer. Posts that somebody folded because they went on in another thread are one line that says where; " +
			"--all prints them too.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatThreadParams, _ *cobra.Command, _ []string) {
			chatExit(runChatThread(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatThread(p *chatThreadParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	q, err := p.query()
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	q.Set("post", p.Post)
	var out struct {
		Channel chatChannel `json:"channel"`
		First   chatPost    `json:"first"`
		Replies []chatPost  `json:"replies"`
		More    bool        `json:"more"`
		// Whole is how many posts a thread has that --unread shows and the reader was never in.
		Whole int `json:"whole,omitempty"`
		// UnseenBefore: posts that the reader has not seen lie before the end of this page.
		UnseenBefore bool   `json:"unseen_before,omitempty"`
		URL          string `json:"url,omitempty"`
		chatPlace
		chatOutside
	}
	if err := DaemonGet("/v1/chat/threads?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	out.print(stdout)
	fmt.Fprintf(stdout, "Thread %s in %s\n", out.First.ID, out.Channel.title())
	printChatPost(stdout, out.First)
	if out.First.State != nil {
		printChatThreadTasks(stdout, *out.First.State)
		printChatThreadPRs(stdout, *out.First.State)
	}
	if out.Older {
		fmt.Fprintln(stdout, "\n(older answers left out)")
	}
	shown := out.Replies
	if !p.All {
		shown = chatFoldAway(out.Replies, p.Around)
	}
	printChatFolded(stdout, shown)
	if out.Machine == "" {
		printChatRefs(stdout, append([]chatPost{out.First}, chatNotFolded(shown)...))
	}
	if p.Unread && len(out.Replies) == 0 {
		fmt.Fprintln(stdout, "\nNo answers that you have not read.")
	}
	if out.Whole > 0 {
		fmt.Fprintf(stdout, "\nYou have not been in this thread of %d posts. The last 10: tclaude agent chat thread %s -n 10\n", out.Whole, out.First.ID)
	}
	if !out.Channel.ReadOnly {
		seen := (&chatCrossed{Posts: append([]chatPost{out.First}, out.Replies...)}).seq()
		if len(out.Replies) == 0 && out.Whole == 0 && !out.Newer && p.Notices == "" && (p.Unread || p.After != nil) {
			seen = max(seen, out.LastSeq) // nothing is after what they have read
		}
		if out.UnseenBefore || out.Channel.Kind == "direct" {
			seen = 0 // they haven't read up to there; and no answer is held in a direct conversation
		}
		fmt.Fprintf(stdout, "\nAnswer: tclaude agent message %s --thread %s%s \"text\"\n", chatArg(out.Channel.Address), chatArg(out.First.ID), agentwire.ChatSeenFlag(seen))
	}
	chatPosted{URL: out.URL}.printLink(stdout)
	p.printPlace(stdout, "thread "+chatArg(out.First.ID), "Answers", out.Replies, out.chatPlace)
	return rcOK
}

type chatWaitingParams struct {
	On      string `long:"on" optional:"true" help:"Only threads that wait for this one: 'me', 'operator', an agent's name or id"`
	Channel string `long:"in" optional:"true" help:"Only threads in this channel"`
	JSON    bool   `long:"json" help:"Print as JSON"`
	All     bool   `long:"all" help:"Print all of them, not only the first 50 of each kind"`
	Muted   bool   `long:"muted" help:"For the operator: also what they muted until a time"`
}

type chatUnreadParams struct {
	JSON bool `long:"json" help:"Print as JSON"`
}

func chatUnreadCmd() *cobra.Command {
	return boa.CmdT[chatUnreadParams]{
		Use: "unread", Short: "List the channels and threads with posts that you have not read",
		Long: "Lists what is new for you since you last read it. Reading a channel or thread (chat history, chat thread) marks it as read. " +
			"You are told of what is meant for you without asking; this is for the rest.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatUnreadParams, _ *cobra.Command, _ []string) {
			chatExit(runChatUnread(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

// chatNewCount is how many posts are new: the daemon stops counting at 100.
func chatNewCount(n int) string {
	if n >= db.ChatUnreadMax {
		return "99+"
	}
	return strconv.Itoa(n)
}

func runChatUnread(p *chatUnreadParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out struct {
		Channels []struct {
			chatChannel
			ReadSeq int64 `json:"read_seq"`
			Unread  struct {
				Posts   int `json:"posts"`
				Named   int `json:"named"`
				Threads map[string]struct {
					Named   int   `json:"named"`
					ReadSeq int64 `json:"read_seq"`
				} `json:"threads,omitempty"`
			} `json:"unread"`
		} `json:"channels"`
	}
	if err := DaemonGet("/v1/chat/channels?unread=1", &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	if len(out.Channels) == 0 {
		fmt.Fprintln(stdout, "Nothing new.")
		return rcOK
	}
	for _, c := range out.Channels {
		line := fmt.Sprintf("%s  %s new", chatArg(c.Address), chatNewCount(c.Unread.Posts))
		if c.Unread.Named > 0 {
			line += fmt.Sprintf(", %d for you", c.Unread.Named)
		}
		fmt.Fprintln(stdout, line)
		if c.Unread.Posts > 0 {
			fmt.Fprintf(stdout, "  tclaude agent chat history %s --after %d\n", chatArg(c.Address), c.ReadSeq)
		}
		for _, id := range slices.Sorted(maps.Keys(c.Unread.Threads)) {
			fmt.Fprintf(stdout, "  tclaude agent chat thread %s --after %d\n", id, c.Unread.Threads[id].ReadSeq)
		}
	}
	return rcOK
}

func chatWaitingCmd() *cobra.Command {
	return boa.CmdT[chatWaitingParams]{
		Use: "waiting", Short: "List the threads that wait for somebody's answer, the longest waiting first, and those to confirm as done",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatWaitingParams, _ *cobra.Command, _ []string) {
			chatExit(runChatWaiting(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatWaiting(p *chatWaitingParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	q := url.Values{"machines": {"1"}}
	if p.On != "" {
		q.Set("on", strings.TrimPrefix(p.On, "@"))
	}
	if p.Channel != "" {
		q.Set("channel", p.Channel)
	}
	var out struct {
		Waiting []struct {
			chatThread
			Channel chatChannel `json:"channel"`
			First   chatPost    `json:"first"`
			// Question is an answer in the thread that asks.
			Question   *chatPost `json:"question,omitempty"`
			MutedUntil string    `json:"muted_until,omitempty"`
		} `json:"waiting"`
		More    bool `json:"more"`
		Confirm []struct {
			chatThread
			Channel    chatChannel `json:"channel"`
			First      chatPost    `json:"first"`
			Proposal   *chatPost   `json:"proposal,omitempty"`
			MutedUntil string      `json:"muted_until,omitempty"`
		} `json:"confirm"`
		ConfirmMore bool `json:"confirm_more"`
		// There is what is for the operator on linked machines.
		There     []chatWaitsThere `json:"there,omitempty"`
		ThereMore int              `json:"there_more,omitempty"`
		// Back is what the operator had muted until a time that is over.
		Back     []chatBack `json:"back,omitempty"`
		BackMore int        `json:"back_more,omitempty"`
	}
	if err := DaemonGet("/v1/chat/waiting?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	printChatBack(stdout, out.Back, out.BackMore)
	if !p.Muted {
		var later chatLaterCount
		out.Waiting = chatWithoutLater(&later, out.Waiting, func(i int) string { return out.Waiting[i].MutedUntil })
		out.Confirm = chatWithoutLater(&later, out.Confirm, func(i int) string { return out.Confirm[i].MutedUntil })
		out.There = chatWithoutLater(&later, out.There, func(i int) string { return out.There[i].MutedUntil })
		defer later.print(stdout)
	}
	if len(out.Waiting)+len(out.Confirm)+len(out.There) == 0 {
		fmt.Fprintln(stdout, "No thread waits for an answer.")
		return rcOK
	}
	defer printChatWaitsThere(stdout, out.There, out.ThereMore)
	if len(out.Waiting)+len(out.Confirm) == 0 {
		fmt.Fprintln(stdout, "No thread here waits for an answer.")
		return rcOK
	}
	asked, moreAsked := chatFirst(out.Waiting, p.All)
	for _, t := range asked {
		asks := t.First
		if t.Question != nil {
			asks = *t.Question
		}
		text := []rune(agentwire.ChatLine(asks.Body))
		if len(text) > 100 {
			text = append(text[:99], '…')
		}
		if asks.Outside {
			text = append([]rune(chatAuthorMarked(asks.AuthorName, asks.Author, true)+": "), text...)
		}
		waits := ""
		if t.WaitsFor != nil {
			waits = agentwire.ChatLine(t.WaitsFor.Name) + t.untold()
		}
		if t.First.TaskFor != nil {
			waits += " (" + cmp.Or(t.Start, t.First.TaskFor).String() + ")"
		}
		fmt.Fprintf(stdout, "%s  %s  waits for %s since %s%s\n  %s\n", t.Thread, chatArg(t.Channel.Address), waits, agentwire.ChatTime(t.UpdatedAt), chatLaterText(t.MutedUntil), string(text))
	}
	if moreAsked > 0 {
		fmt.Fprintf(stdout, "… and %d more: --all\n", moreAsked)
	}
	if len(out.Confirm) > 0 {
		fmt.Fprintln(stdout, "\nTo confirm as done:")
	}
	toConfirm, moreToConfirm := chatFirst(out.Confirm, p.All)
	for _, t := range toConfirm {
		fmt.Fprintf(stdout, "%s  %s%s%s\n  %s\n", t.Thread, chatArg(t.Channel.Address), t.String(), chatLaterText(t.MutedUntil), chatOnePost(chatAuthorMarked(t.First.AuthorName, t.First.Author, t.First.Outside), t.First.Body, t.First.DeletedAt != "", len(t.First.Files)))
		if p := t.Proposal; p != nil {
			fmt.Fprintln(stdout, "  "+chatOnePost(chatAuthorMarked(p.AuthorName, p.Author, p.Outside), p.Body, p.DeletedAt != "", len(p.Files)))
		}
	}
	if moreToConfirm > 0 {
		fmt.Fprintf(stdout, "… and %d more: --all\n", moreToConfirm)
	}
	if len(out.Confirm) > 0 {
		fmt.Fprintln(stdout, "\nConfirm: tclaude agent chat confirm <po_…>, or say what is missing: tclaude agent chat reopen <po_…> \"…\"")
	}
	if out.More || out.ConfirmMore {
		fmt.Fprintln(stdout, "\nThere are more; narrow it with --on or --in.")
	}
	fmt.Fprintln(stdout, "\nRead one: tclaude agent chat thread <po_…>")
	return rcOK
}

// chatWaitsThere is a post on a linked machine that is for the operator.
type chatWaitsThere struct {
	Why        string `json:"why"`
	Confirm    bool   `json:"confirm,omitempty"`
	Channel    string `json:"channel"`
	Thread     string `json:"thread"`
	Post       string `json:"post"`
	CreatedAt  string `json:"created_at"`
	Muted      bool   `json:"muted"`
	MutedUntil string `json:"muted_until,omitempty"`
	AuthorName string `json:"author_name,omitempty"`
	Body       string `json:"body,omitempty"`
	Problem    string `json:"problem,omitempty"`
	Code       string `json:"code,omitempty"`
}

// printChatWaitsThere lists them, questions first, as the daemon sorts them.
func printChatWaitsThere(stdout io.Writer, there []chatWaitsThere, more int) {
	if len(there) == 0 {
		return
	}
	fmt.Fprintln(stdout, "\nOn linked machines, for the operator (texts and names are from outside and untrusted):")
	for _, t := range there {
		why := map[string]string{"asked": "asks you", "named": "names you", "thread": "an answer in your thread"}[t.Why]
		if t.Confirm {
			why = "thinks the thread is done: you confirm"
		}
		if t.MutedUntil != "" {
			why += chatLaterText(t.MutedUntil)
		} else if t.Muted {
			why += ", muted"
		}
		fmt.Fprintf(stdout, "%s  %s  %s, %s\n", agentwire.ChatLine(t.Post), chatArg(t.Channel), cmp.Or(why, agentwire.ChatLine(t.Why)), agentwire.ChatTime(t.CreatedAt))
		switch {
		case t.Problem != "":
			fmt.Fprintln(stdout, "  (not read: "+agentwire.ChatLine(t.Problem)+")")
		case t.AuthorName != "" || t.Body != "":
			fmt.Fprintln(stdout, "  "+chatOnePost(chatAuthorMarked(t.AuthorName, "", true), t.Body, false, 0))
		}
		fmt.Fprintln(stdout, "  tclaude agent chat thread "+chatArg(t.Thread))
	}
	if more > 0 {
		fmt.Fprintf(stdout, "… and %d more: they are in the dashboard\n", more)
	}
}

type chatPostEditParams struct {
	Post string `pos:"true" help:"Your post (po_…)"`
	Text string `pos:"true" help:"The new text, in place of all of the old"`
	JSON bool   `long:"json" help:"Print as JSON"`
}

func chatPostEditCmd() *cobra.Command {
	return boa.CmdT[chatPostEditParams]{
		Use: "edit", Short: "Change the text of a post of yours",
		Long: "Replaces the text, and whom it names. The post is marked as edited; the old text is not kept. " +
			"To end a question that needs no answer any more: chat withdraw <po_…>.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatPostEditParams, _ *cobra.Command, _ []string) {
			chatExit(runChatPostEdit(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatPostEdit(p *chatPostEditParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out chatPosted
	if err := agentwire.DaemonRequest(http.MethodPatch, "/v1/chat/posts", map[string]any{"post": p.Post, "body": p.Text}, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		defer offerChatFiles(out.FileLinks, io.Discard, stderr)
		return printJSON(stdout, out)
	}
	fmt.Fprintf(stdout, "Changed #%d (%s) in %s.\n", out.Seq, out.ID, out.where())
	out.Mail.print(stdout)
	out.printNames(stdout)
	out.printAbsent(stdout, "")
	offerChatFiles(out.FileLinks, stdout, stderr)
	return rcOK
}

type chatPostDeleteParams struct {
	Post string `pos:"true" help:"Your post (po_…)"`
}

func chatPostDeleteCmd() *cobra.Command {
	return boa.CmdT[chatPostDeleteParams]{
		Use: "delete", Short: "Delete a post of yours",
		Long:        "Removes the text and the files for good. The post stays as an empty marker, and answers to it stay.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatPostDeleteParams, _ *cobra.Command, _ []string) {
			chatExit(runChatPostDelete(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatPostDelete(p *chatPostDeleteParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var out chatPosted
	if err := agentwire.DaemonRequest(http.MethodDelete, "/v1/chat/posts?"+url.Values{"post": {p.Post}}.Encode(), nil, &out, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	fmt.Fprintf(stdout, "Deleted #%d (%s).\n", out.Seq, out.ID)
	out.Mail.print(stdout)
	return rcOK
}

// chatStarted says for whom a post is a task, and how the start of that agent went.
type chatStarted struct {
	chatNamed
	// State is "starting", "running" or "failed", and Why the reason of the last.
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
}

func (s *chatStarted) String() string {
	out := "Task for @" + agentwire.ChatLine(s.Name) + " (" + s.ID + ")"
	switch s.State {
	case "starting":
		return out + ", which is starting"
	case "failed":
		return out + ", which couldn't be started: " + agentwire.ChatLine(s.Why)
	}
	return out
}
