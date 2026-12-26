package agent

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/common"
)

// chatCmd is `tclaude agent chat …` (docs/chat.md). Posting is `tclaude agent
// message` with a channel as the target.
func chatCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:   "chat",
		Short: "Read the chat's channels, and make and archive them",
		Long: "The chat has channels in which the members of a group, and the operator, talk. A post is stored once and " +
			"everybody in the channel reads the same one. Every group has a main channel; members make more under it.\n\n" +
			"  tclaude agent message ch:mobile-ui \"text\"      post in a channel\n" +
			"  tclaude agent chat history ch:mobile-ui        read it\n" +
			"  tclaude agent message ch:mobile-ui --thread po_… \"text\"   answer in the thread of a post\n" +
			"  tclaude agent chat thread po_…                 read that thread\n" +
			"  tclaude agent chat waiting --on me             the threads that wait for you\n" +
			"  tclaude agent chat unread                      what is new for you\n\n" +
			"A post tells an agent when it is a direct message to it, names it, asks it, or answers in a thread it is part of. An agent " +
			"that is offline is not started; it gets the post when it starts. Answer with tclaude agent reply <number>.\n\n" +
			"@name in a post names an agent of the group, @operator the operator. --ask <name> asks one: the thread waits for " +
			"them until they answer in it.\n\n" +
			"  tclaude agent message dm:operator \"text\"         a direct message, or dm:<agent>\n" +
			"  tclaude agent chat history dm:operator         read them\n\n" +
			"  tclaude agent message ch:mobile-ui \"text\" --attach shot.png   post a file with it, or without a text\n" +
			"  tclaude agent chat files po_…                  save a post's files and print where they are\n\n" +
			"A channel is ch:<name> in a group of yours, ch:<group>/<name> in any, or its id (ch_…). ch:<group>/main is a " +
			"group's main channel. A name that fits several channels is refused, with the full addresses to choose from. " +
			"'#name' works too, but only in quotes: a shell drops an unquoted # and the rest of the line.\n\n" +
			"Members and owners of a group can read and post in its open channels (chat.read, chat.post). " +
			"A private channel (channels create --private) is for those who are invited, a direct message for the two it is " +
			"between. The operator of this machine can read all of them: every private channel and every direct message, also " +
			"those between two agents. " +
			"What you write in your own terminal is not in the chat.\n\n" +
			"Off by default; features.chat turns it on.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{chatChannelsCmd(), chatHistoryCmd(), chatThreadCmd(), chatUnreadCmd(), chatSearchCmd(), inboxStatusCmd(), chatWaitingCmd(),
			chatDoneCmd("done", "Mark a thread done", true), chatDoneCmd("reopen", "Open a thread again", false),
			chatPostEditCmd(), chatPostDeleteCmd(), chatFilesCmd()},
	}.ToCobra()
}

type chatChannel struct {
	ID           string `json:"id"`
	Address      string `json:"address"`
	Kind         string `json:"kind"`
	Group        string `json:"group,omitempty"`
	Name         string `json:"name"`
	Descr        string `json:"description,omitempty"`
	Private      bool   `json:"private"`
	ReadOnly     bool   `json:"read_only"`
	ArchivedAt   string `json:"archived_at,omitempty"`
	GroupDeleted bool   `json:"group_deleted,omitempty"`
	CreatedBy    string `json:"created_by,omitempty"`
	CreatedAt    string `json:"created_at"`
	LastSeq      int64  `json:"last_seq"`
	Version      int64  `json:"version"`
}

// fullName is the channel's group and name, for the eye: an archived one's
// address is its id.
func (c chatChannel) fullName() string {
	if c.Kind == "direct" {
		return chatLine(c.Name)
	}
	name := c.Name
	if c.Kind == "main" {
		name = "main"
	}
	return chatLine(c.Group + "/" + name)
}

// title is what the channel is headed with.
func (c chatChannel) title() string {
	if c.Kind == "direct" {
		return "Direct messages with " + c.fullName()
	}
	return "ch:" + c.fullName()
}

func (c chatChannel) state() string {
	switch {
	case c.Kind == "direct":
		return "direct"
	case c.GroupDeleted:
		return "group deleted, read only"
	case c.ArchivedAt != "":
		return "archived"
	case c.ReadOnly:
		return "group archived, read only"
	case c.Private:
		return "private"
	}
	return "open"
}

type chatPost struct {
	ID         string `json:"id"`
	ChannelID  string `json:"channel_id"`
	Seq        int64  `json:"seq"`
	Thread     string `json:"thread,omitempty"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	Body       string `json:"body"`
	// Of a message between agents.
	Title     string      `json:"title,omitempty"`
	AlsoTo    []chatNamed `json:"also_to,omitempty"`
	Earlier   bool        `json:"earlier_generation,omitempty"`
	Cut       bool        `json:"cut,omitempty"`
	Source    string      `json:"source,omitempty"`
	CreatedAt string      `json:"created_at"`
	EditedAt  string      `json:"edited_at,omitempty"`
	DeletedAt string      `json:"deleted_at,omitempty"`
	Version   int64       `json:"version"`
	// Mentions are as they were called then, with the id "channel" for everybody.
	Mentions []chatNamed `json:"mentions,omitempty"`
	Files    []chatFile  `json:"files,omitempty"`
	State    *chatThread `json:"state,omitempty"`
}

// chatText makes stored text safe to print: a post must not move the reader's
// cursor, recolour their terminal or turn the reading direction around. Emoji
// and their joiners stay.
func chatText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Bidi_Control, r) && r != '\u200e' && r != '\u200f' {
			return -1
		}
		return r
	}, s)
}

// chatLine is chatText on one line.
func chatLine(s string) string { return strings.Join(strings.Fields(chatText(s)), " ") }

func chatTime(s string) string {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return at.Local().Format("2006-01-02 15:04")
}

// chatArg is an address as it is typed in a shell.
func chatArg(address string) string {
	safe := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(":/_-.@", r)
	}
	if strings.ContainsFunc(address, func(r rune) bool { return !safe(r) }) {
		return "'" + strings.ReplaceAll(chatLine(address), "'", `'\''`) + "'"
	}
	return address
}

func chatFail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "Error: %v\n", err)
	return MapDaemonErrorToRC(err)
}

// isChatTarget reports whether a message's target is written as one in the
// chat.
func isChatTarget(target string) bool {
	for _, prefix := range []string{"ch:", "dm:", "#", "ch_"} {
		if strings.HasPrefix(target, prefix) {
			return true
		}
	}
	return false
}

// runMessageChat posts in the chat. With the chat off, or a daemon that has
// none, nothing is handled: the target is then any other name.
func runMessageChat(p *messageParams, body string, stdout, stderr io.Writer) (rc int, handled bool) {
	key := p.Key
	if key == "" {
		key = uuid.NewString()
	}
	var post chatPosted
	unfit := ""
	switch {
	case p.Subject != "":
		unfit = "--subject"
	case len(p.Cc) > 0:
		unfit = "--cc"
	case p.Role != "":
		unfit = "--role"
	case p.Gen != "":
		unfit = "--gen"
	}
	if unfit != "" {
		// Asked first: with the chat off this is an ordinary message.
		if err := DaemonGet("/v1/chat/channels", nil); chatIsOff(err) {
			return rcOK, false
		}
		fmt.Fprintf(stderr, "Error: a post in the chat takes no %s\n", unfit)
		return rcInvalidArg, true
	}
	payload := map[string]any{"channel": p.Target, "body": body, "key": key, "thread": p.Thread, "ask": p.Ask, "done": p.Done}
	var err error
	if len(p.Attach) == 0 {
		err = DaemonRequest(http.MethodPost, "/v1/chat/posts", payload, &post, DaemonOpts{})
	} else {
		data, contentType, rc := chatPostWithFiles(payload, p.Attach, stderr)
		if rc != rcOK {
			return rc, true
		}
		err = DaemonPostRawWithOptions("/v1/chat/posts", contentType, data, nil, &post, DaemonOpts{})
	}
	if chatIsOff(err) {
		return rcOK, false
	}
	if err != nil {
		return chatFail(stderr, err), true
	}
	if !post.Created {
		fmt.Fprintf(stdout, "Already posted in %s: #%d (%s).\n", post.where(), post.Seq, post.ID)
		return rcOK, true
	}
	fmt.Fprintf(stdout, "Posted in %s: #%d (%s).\n", post.where(), post.Seq, post.ID)
	for _, f := range post.Files {
		fmt.Fprintln(stdout, f)
	}
	post.printNames(stdout)
	post.printOffline(stdout)
	return rcOK, true
}

// chatIsOff reports whether the daemon answered that it has no chat.
func chatIsOff(err error) bool {
	var de *DaemonError
	return errors.As(err, &de) && de.Status == http.StatusNotFound && de.Code != "not_found"
}

type chatChannelsLsParams struct {
	Group    string `pos:"true" optional:"true" help:"Group whose channels to list. Without it: every group of yours"`
	Along    bool   `long:"along" help:"For the operator: also what you are not in: direct messages between agents, private channels, channels you left"`
	Archived bool   `long:"archived" help:"Archived channels too, and for the operator what is kept of deleted groups"`
	JSON     bool   `long:"json" help:"Print as JSON"`
}

func chatChannelsCmd() *cobra.Command {
	ls := func(use string) boa.CmdT[chatChannelsLsParams] {
		return boa.CmdT[chatChannelsLsParams]{
			Use: use, Short: "List the channels you can read",
			ParamEnrich: common.DefaultParamEnricher(),
			RunFunc: func(p *chatChannelsLsParams, _ *cobra.Command, _ []string) {
				chatExit(runChatChannelsLs(p, cliStdout, cliStderr))
			},
		}
	}
	cmd := boa.CmdT[struct{}]{
		Use: "channels", Short: "List, make, change and archive channels, and invite to them",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, _ []string) {
			chatExit(runChatChannelsLs(&chatChannelsLsParams{}, cliStdout, cliStderr))
		},
		SubCmds: []*cobra.Command{ls("ls").ToCobra(), chatCreateCmd(), chatEditCmd(),
			chatArchiveCmd("archive", "Archive a channel: it can be read, but nobody can post", true),
			chatArchiveCmd("unarchive", "Open an archived channel again", false),
			chatMembersCmd(), chatInviteCmd(), chatRemoveCmd()},
	}
	return cmd.ToCobra()
}

// chatExit ends a chat verb; RunChatCLI swaps it.
var chatExit = os.Exit

type chatExitCode int

// RunChatCLI runs one `tclaude agent chat …`, or with args[0] "message" one
// `tclaude agent message …`, in-process and returns its exit code. It is the
// flow tests' entry into the CLI and is not safe to run concurrently.
func RunChatCLI(args []string, stdout, stderr io.Writer) (rc int) {
	cmd := chatCmd()
	if len(args) > 0 && args[0] == "message" {
		cmd, args = messageCmd(), args[1:]
	}
	prevExit, prevOut, prevErr := chatExit, cliStdout, cliStderr
	chatExit = func(code int) { panic(chatExitCode(code)) }
	cliStdout, cliStderr = stdout, stderr
	defer func() {
		chatExit, cliStdout, cliStderr = prevExit, prevOut, prevErr
		if r := recover(); r != nil {
			code, ok := r.(chatExitCode)
			if !ok {
				panic(r)
			}
			rc = int(code)
		}
	}()
	cmd.SetArgs(args)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	if err := cmd.Execute(); err != nil {
		return rcInvalidArg
	}
	return rcOK
}

func runChatChannelsLs(p *chatChannelsLsParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	q := url.Values{}
	if p.Group != "" {
		q.Set("group", p.Group)
	}
	if p.Archived {
		q.Set("archived", "1")
	}
	if p.Along {
		q.Set("along", "1")
	}
	var out struct {
		Channels []chatChannel `json:"channels"`
	}
	if err := DaemonGet("/v1/chat/channels?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	if len(out.Channels) == 0 {
		fmt.Fprintln(stdout, "No channels that you can read.")
		return rcOK
	}
	width := 0
	for _, c := range out.Channels {
		width = max(width, len([]rune(chatArg(c.Address))))
	}
	for _, c := range out.Channels {
		line := fmt.Sprintf("%-*s  %4d posts  %s  %s", width, chatArg(c.Address), c.LastSeq, c.ID, c.state())
		if c.Address == c.ID || c.Kind == "direct" {
			line += ": " + c.fullName()
		}
		if c.Descr != "" {
			line += "  " + chatLine(c.Descr)
		}
		fmt.Fprintln(stdout, line)
	}
	return rcOK
}

type chatCreateParams struct {
	Name  string `pos:"true" help:"Name of the channel, or ch:group/name"`
	Group string `long:"group" short:"g" optional:"true" help:"Group to make it in; needed only when you are in several"`
	Descr string `long:"description" short:"d" optional:"true" help:"What the channel is for"`
	// Private is last but for JSON, and has no short flag.
	Private bool `long:"private" help:"Only for those who are invited, and the operator"`
	JSON    bool `long:"json" help:"Print as JSON"`
}

func chatCreateCmd() *cobra.Command {
	return boa.CmdT[chatCreateParams]{
		Use: "create", Short: "Make a channel under a group's main channel",
		Long: "Makes an open channel: every member of the group can read it and post in it. With --private only you can, and those " +
			"you invite (channels invite); the operator can read it too. A name has letters, digits, " +
			"'-' and '_'. A group has a limited number of active channels (chat.max_channels, 20 unless changed).",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatCreateParams, _ *cobra.Command, _ []string) {
			chatExit(runChatCreate(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatCreate(p *chatCreateParams, stdout, stderr io.Writer) int {
	name, group := strings.TrimPrefix(p.Name, "ch:"), p.Group
	if g, n, ok := strings.Cut(name, "/"); ok {
		if group != "" && group != g {
			fmt.Fprintln(stderr, "Error: the name and --group say different groups")
			return rcInvalidArg
		}
		group, name = g, n
	}
	return chatChange(http.MethodPost, "/v1/chat/channels", map[string]any{"group": group, "name": name, "description": p.Descr, "private": p.Private},
		"Made", p.JSON, stdout, stderr)
}

type chatEditParams struct {
	Channel string  `pos:"true" help:"The channel"`
	Name    *string `long:"name" optional:"true" help:"New name"`
	Descr   *string `long:"description" short:"d" optional:"true" help:"New description, empty for none"`
	JSON    bool    `long:"json" help:"Print as JSON"`
}

func chatEditCmd() *cobra.Command {
	return boa.CmdT[chatEditParams]{
		Use: "edit", Short: "Rename or describe a channel",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatEditParams, _ *cobra.Command, _ []string) {
			body := map[string]any{"channel": p.Channel}
			if p.Name != nil {
				body["name"] = *p.Name
			}
			if p.Descr != nil {
				body["description"] = *p.Descr
			}
			if len(body) == 1 {
				fmt.Fprintln(cliStderr, "Error: give --name, --description or both")
				chatExit(rcInvalidArg)
			}
			chatExit(chatChange(http.MethodPatch, "/v1/chat/channels", body, "Changed", p.JSON, cliStdout, cliStderr))
		},
	}.ToCobra()
}

type chatArchiveParams struct {
	Channel string `pos:"true" help:"The channel"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func chatArchiveCmd(use, short string, archive bool) *cobra.Command {
	did := "Archived"
	if !archive {
		did = "Opened"
	}
	return boa.CmdT[chatArchiveParams]{
		Use: use, Short: short,
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatArchiveParams, _ *cobra.Command, _ []string) {
			chatExit(chatChange(http.MethodPatch, "/v1/chat/channels", map[string]any{"channel": p.Channel, "archived": archive},
				did, p.JSON, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func chatChange(method, path string, body any, did string, asJSON bool, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	var c chatChannel
	if err := DaemonRequest(method, path, body, &c, DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if asJSON {
		return printJSON(stdout, c)
	}
	fmt.Fprintf(stdout, "%s %s (%s).\n", did, chatArg("ch:"+c.fullName()), c.ID)
	return rcOK
}

type chatHistoryParams struct {
	Channel string `pos:"true" help:"The channel: ch:name, ch:group/name or its id"`
	ChatPageParams
}

// ChatPageParams select a page of posts. Exported, or its flags are not bound.
type ChatPageParams struct {
	Limit   int    `long:"limit" short:"n" optional:"true" default:"30" help:"Posts per page, 200 at most"`
	Before  *int64 `long:"before" optional:"true" help:"Only posts before this number"`
	After   *int64 `long:"after" optional:"true" help:"Read on from this number, 0 for the start"`
	Notices string `long:"notices" optional:"true" help:"Automatic notices: 'hide' leaves them out, 'only' shows nothing else"`
	JSON    bool   `long:"json" help:"Print as JSON"`
}

func (p *ChatPageParams) query() url.Values {
	q := url.Values{"limit": {strconv.Itoa(p.Limit)}}
	if p.Before != nil {
		q.Set("before", strconv.FormatInt(*p.Before, 10))
	}
	if p.After != nil {
		q.Set("after", strconv.FormatInt(*p.After, 10))
	}
	if p.Notices != "" {
		q.Set("notices", p.Notices)
	}
	return q
}

// printNext prints the command for the page after this one.
func (p *ChatPageParams) printNext(stdout io.Writer, verb string, posts []chatPost) {
	word, next := "Older", fmt.Sprintf("--before %d", posts[0].Seq)
	if p.After != nil {
		word, next = "Newer", fmt.Sprintf("--after %d", posts[len(posts)-1].Seq)
	}
	if p.Limit != 30 {
		next += fmt.Sprintf(" --limit %d", p.Limit)
	}
	if p.Notices != "" {
		next += " --notices " + p.Notices
	}
	fmt.Fprintf(stdout, "\n%s: tclaude agent chat %s %s\n", word, verb, next)
}

func chatHistoryCmd() *cobra.Command {
	return boa.CmdT[chatHistoryParams]{
		Use: "history", Short: "Read a channel, the newest page first",
		Long: "Prints a page of the channel's posts, oldest at the top, and the command for the next page. Replies in threads " +
			"are counted, not shown; `tclaude agent chat thread` reads them.",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatHistoryParams, _ *cobra.Command, _ []string) {
			chatExit(runChatHistory(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatHistory(p *chatHistoryParams, stdout, stderr io.Writer) int {
	if rc := RequireDaemonOrExit(stderr); rc != rcOK {
		return rc
	}
	q := p.query()
	q.Set("channel", p.Channel)
	var out struct {
		Channel chatChannel `json:"channel"`
		Posts   []chatPost  `json:"posts"`
		More    bool        `json:"more"`
	}
	if err := DaemonGet("/v1/chat/history?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	head := out.Channel.title()
	if state := out.Channel.state(); state != "open" && state != "direct" {
		head += " (" + state + ")"
	}
	fmt.Fprintln(stdout, head)
	if len(out.Posts) == 0 {
		fmt.Fprintln(stdout, "No posts here.")
		return rcOK
	}
	for _, post := range out.Posts {
		printChatPost(stdout, post)
	}
	if out.More {
		p.printNext(stdout, "history "+chatArg(out.Channel.Address), out.Posts)
	}
	return rcOK
}

func printChatPost(stdout io.Writer, p chatPost) {
	who := chatLine(p.AuthorName)
	if who == "" {
		who = p.Author
	} else if p.Author != who {
		who += " (" + p.Author + ")"
	}
	line := fmt.Sprintf("\n#%d  %s  %s  %s", p.Seq, chatTime(p.CreatedAt), who, p.ID)
	if p.Source != "" {
		line += "  notice from " + chatLine(p.Source)
	}
	if p.EditedAt != "" {
		line += "  edited"
	}
	if p.Earlier {
		line += "  to an earlier generation"
	}
	if len(p.AlsoTo) > 0 {
		var names []string
		for _, n := range p.AlsoTo {
			names = append(names, chatLine(n.Name))
		}
		line += "  also to " + strings.Join(names, ", ")
	}
	if p.State != nil {
		line += p.State.String()
	}
	fmt.Fprintln(stdout, line)
	if p.Title != "" {
		fmt.Fprintln(stdout, "  "+chatLine(p.Title))
	}
	body := chatText(p.Body)
	if p.DeletedAt != "" {
		body = "(deleted)"
	}
	if body != "" {
		for text := range strings.SplitSeq(strings.TrimRight(body, "\n"), "\n") {
			fmt.Fprintln(stdout, strings.TrimRight("  "+text, " "))
		}
	}
	if p.Cut {
		fmt.Fprintln(stdout, "  (cut: the whole message is in the mailbox)")
	}
	for _, f := range p.Files {
		fmt.Fprintln(stdout, f)
	}
}
