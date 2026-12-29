package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/common"
)

// chatCmd is `tclaude agent chat …` (docs/chat-reference.md). Posting is `tclaude agent
// message` with a channel as the target.
func chatCmd() *cobra.Command {
	return boa.CmdT[struct{}]{
		Use:   "chat",
		Short: "Read the chat's channels, and make and archive them",
		Long: "The chat has channels in which the members of a group, and the operator, talk. A post is stored once and " +
			"everybody in the channel reads the same one. Every group has a main channel; members make more under it.\n\n" +
			"  tclaude agent chat post ch:mobile-ui \"text\"    post in a channel (agent message does the same)\n" +
			"  tclaude agent chat history ch:mobile-ui        read it\n" +
			"  tclaude agent chat reply po_… \"text\"          answer in the thread of a post\n" +
			"  tclaude agent chat thread po_…                 read that thread\n" +
			"  tclaude agent chat new-thread po_…             start a new thread with copies of posts\n" +
			"  tclaude agent chat waiting --on me             the threads that wait for you\n" +
			"  tclaude agent chat unread                      what is new for you\n\n" +
			"A post tells an agent when it is a direct message to it, names it, asks it, or answers in a thread it is part of. An agent " +
			"that is offline is not started; it gets the post when it starts. Answer with chat reply <number>, which is agent reply.\n\n" +
			"@name in a post names an agent of the group, @operator the operator. --ask <name> asks one: the thread waits for " +
			"them until they answer in it.\n\n" +
			"  tclaude agent chat post dm:operator \"text\"       a direct message, or dm:<agent>\n" +
			"  tclaude agent chat history dm:operator         read them\n\n" +
			"  tclaude agent chat post ch:mobile-ui \"text\" --attach shot.png   post a file with it, or without a text\n" +
			"  tclaude agent chat files po_…                  save a post's files and print where they are\n" +
			"  tclaude agent chat react po_… eyes             put an emoji on a post, which wakes nobody\n\n" +
			"A channel is ch:<name> in a group of yours, ch:<group>/<name> in any, or its id (ch_…). ch:<group>/main is a " +
			"group's main channel. A name that fits several channels is refused, with the full addresses to choose from. " +
			"'#name' works too, but only in quotes: a shell drops an unquoted # and the rest of the line.\n\n" +
			"Members and owners of a group can read and post in its open channels (chat.read, chat.post). " +
			"A private channel (channels create --private) is for those who were let in, a direct message for the two it is " +
			"between. The operator of this machine can read all of them: every private channel and every direct message, also " +
			"those between two agents. " +
			"What you write in your own terminal is not in the chat.\n\n" +
			"On by default; features.chat: false turns it off.",
		ParamEnrich: common.DefaultParamEnricher(),
		SubCmds: []*cobra.Command{chatChannelsCmd(), chatHistoryCmd(), chatThreadCmd(), chatThreadsCmd(), chatUnreadCmd(), chatSearchCmd(), inboxStatusCmd(), chatWaitingCmd(),
			chatDoneCmd(), chatConfirmCmd(), chatReopenCmd(), chatWithdrawCmd(), chatRenameCmd(), chatNewThreadCmd(), chatFoldCmd(true), chatFoldCmd(false), chatTaskCmd(), chatPRCmd(),
			chatPostCmd(), chatReplyCmd(), chatReadCmd(), chatFollowCmd("unfollow", "Not be told of a thread's answers any more", false), chatFollowCmd("follow", "Be told of a thread's answers again", true),
			chatMuteCmd(), chatUnmuteCmd(), chatMutedCmd(),
			chatPostEditCmd(), chatPostDeleteCmd(), chatReactCmd(), chatFilesCmd()},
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
	NoGroup      bool   `json:"no_group,omitempty"`
	CreatedBy    string `json:"created_by,omitempty"`
	CreatedAt    string `json:"created_at"`
	LastSeq      int64  `json:"last_seq"`
	OpenThreads  int    `json:"open_threads,omitempty"`
	// ByLink is the agent's group from which a link lets it use the channel, and LinksIn are,
	// for the operator, the groups that come in by one.
	ByLink  string   `json:"by_link,omitempty"`
	LinksIn []string `json:"links_in,omitempty"`
	Version int64    `json:"version"`
	// Admins are the ids of its admins.
	Admins         []string `json:"admins,omitempty"`
	MembersVersion int64    `json:"members_version"`
	// Machine is the linked machine that it is on, "" for this one.
	Machine string `json:"machine,omitempty"`
}

// chatOutside is on what a linked machine answered.
type chatOutside struct {
	Machine string `json:"machine,omitempty"`
	// Outside says that it is from there, and what that means for the reader.
	Outside string `json:"outside,omitempty"`
}

func (o chatOutside) print(stdout io.Writer) {
	if o.Outside != "" {
		fmt.Fprintf(stdout, "[%s]\n\n", agentwire.ChatLine(o.Outside))
	}
}

// fullName is the channel's group and name, for the eye: an archived one's
// address is its id.
func (c chatChannel) fullName() string {
	if c.Kind == "direct" {
		return agentwire.ChatLine(c.Name)
	}
	name := c.Name
	if c.Kind == "main" {
		name = "main"
	}
	if c.Machine != "" {
		name += "@" + c.Machine
	}
	return agentwire.ChatLine(c.Group + "/" + name)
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
	Outside    bool   `json:"outside,omitempty"`
	Body       string `json:"body"`
	// Of a message between agents.
	Title     string      `json:"title,omitempty"`
	AlsoTo    []chatNamed `json:"also_to,omitempty"`
	Earlier   bool        `json:"earlier_generation,omitempty"`
	Cut       bool        `json:"cut,omitempty"`
	LeftOut   int         `json:"left_out,omitempty"`
	Source    string      `json:"source,omitempty"`
	CreatedAt string      `json:"created_at"`
	EditedAt  string      `json:"edited_at,omitempty"`
	DeletedAt string      `json:"deleted_at,omitempty"`
	Version   int64       `json:"version"`
	// Mentions are as they were called then, with the id "channel" for everybody.
	Mentions []chatNamed `json:"mentions,omitempty"`
	Files    []chatFile  `json:"files,omitempty"`
	// Channels are those it names that the reader can read.
	Channels []agentwire.ChatLink `json:"channels,omitempty"`
	State    *chatThread          `json:"state,omitempty"`
	// TaskFor is the agent that was started with the post as its task.
	TaskFor *chatStarted `json:"task_for,omitempty"`
	// Choices are on a question that gives options, Pick on an answer that picks.
	Choices *chatChoices `json:"choices,omitempty"`
	Pick    *chatPick    `json:"pick,omitempty"`
	// Asked is on a question.
	Asked *chatAsked `json:"question,omitempty"`
	// WillExplain is on the answer that dismissed a question, when an explanation follows.
	WillExplain bool `json:"will_explain,omitempty"`
	// Waking is what chose whom it woke: "silent", "only" or "", mostly by the word in the post.
	Waking string `json:"waking,omitempty"`
	// InReplyTo is the post of its thread that it answers.
	InReplyTo *chatInReplyTo `json:"in_reply_to,omitempty"`
	// Reactions are in the order in which each emoji came first.
	Reactions []chatReaction `json:"reactions,omitempty"`
	// foldAway: print only the line of its fold.
	foldAway bool
	// inThread: say which thread it is in.
	inThread bool
	// Found is the answer that fits the filter, when the post itself does not.
	Found *chatFound `json:"found,omitempty"`
	// Copied is on a copy, Continued on a post that new threads started with.
	Copied    *chatCopied     `json:"copied,omitempty"`
	Continued []chatContinued `json:"continued,omitempty"`
	// Folded is on an answer that went on in another thread and is folded in this one.
	Folded *chatFolded `json:"folded,omitempty"`
}

// chatInReplyTo is a post that another one answers, with its first line.
type chatInReplyTo struct {
	ID         string `json:"id"`
	Seq        int64  `json:"seq"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	Line       string `json:"line,omitempty"`
	Deleted    bool   `json:"deleted,omitempty"`
}

// chatArg is an address as it is typed in a shell.
func chatArg(address string) string {
	safe := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(":/_-.@", r)
	}
	if strings.ContainsFunc(address, func(r rune) bool { return !safe(r) }) {
		return "'" + strings.ReplaceAll(agentwire.ChatLine(address), "'", `'\''`) + "'"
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
	payload := map[string]any{"channel": p.Target, "body": body, "key": key, "thread": cmp.Or(p.Thread, p.ReplyTo), "ask": p.Ask, "done": p.Done}
	if p.ReplyTo != "" {
		payload["reply_to"] = p.ReplyTo
	}
	if p.only {
		payload["only"] = true
	}
	err := p.addChoices(payload)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg, true
	}
	if err := checkChatAbsent(p.Absent); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg, true
	}
	if p.DryRun {
		return chatDryRun(p, payload, stdout, stderr)
	}
	if p.Thread != "" || p.ReplyTo != "" || strings.HasPrefix(p.Target, "dm:") {
		payload["crossed"] = crossedWord(p.Force)
	}
	if p.Seen != 0 {
		payload["seen"] = p.Seen
	}
	var raw json.RawMessage
	if len(p.Attach) == 0 {
		err = agentwire.DaemonRequest(http.MethodPost, "/v1/chat/posts", payload, &raw, agentwire.DaemonOpts{})
		for crossedUnknown(err, payload) {
			err = agentwire.DaemonRequest(http.MethodPost, "/v1/chat/posts", payload, &raw, agentwire.DaemonOpts{})
		}
	} else {
		payload["later"] = true // only matters for a post to another machine
		upload, rc := chatPostWithFiles(payload, p.Attach, stderr)
		if rc != rcOK {
			return rc, true
		}
		err = DaemonPostUpload("/v1/chat/posts", upload, &raw, agentwire.DaemonOpts{})
		for crossedUnknown(err, payload) {
			if upload, rc = chatPostWithFiles(payload, p.Attach, stderr); rc != rcOK {
				return rc, true
			}
			err = DaemonPostUpload("/v1/chat/posts", upload, &raw, agentwire.DaemonOpts{})
		}
		if err == nil {
			raw, err = waitForChatFiles(raw, stderr)
		}
	}
	if chatIsOff(err) {
		return rcOK, false
	}
	if rc, held := chatHeldBack(err, p.JSON, stdout); held {
		return rc, true
	}
	if err != nil {
		return chatFail(stderr, err), true
	}
	if err := json.Unmarshal(raw, &post); err != nil {
		return chatFail(stderr, err), true
	}
	if p.JSON {
		// After the answer, as it reads files.
		defer offerChatFiles(post.FileLinks, io.Discard, stderr)
		if p.Absent != "" && len(post.Absent) > 0 {
			var err error
			if raw, err = withChatAbsent(raw, p.Absent, post.tellAbsent(p.Absent, body, io.Discard, stderr)); err != nil {
				return chatFail(stderr, err), true
			}
		}
		return printKnowledgeJSON(stdout, raw), true
	}
	if !post.Created {
		fmt.Fprintf(stdout, "Already posted in %s: #%d (%s).\n", post.where(), post.Seq, post.ID)
		post.printAbsent(stdout, p.Absent)
		if p.Absent != "" {
			post.tellAbsent(p.Absent, body, stdout, stderr)
		}
		return rcOK, true
	}
	fmt.Fprintf(stdout, "Posted in %s: #%d (%s).\n", post.where(), post.Seq, post.ID)
	for _, f := range post.Files {
		fmt.Fprintln(stdout, f)
	}
	post.printNames(stdout)
	post.printAbsent(stdout, p.Absent)
	if p.Absent != "" {
		post.tellAbsent(p.Absent, body, stdout, stderr)
	}
	post.printWaking(stdout)
	if p.only || p.all {
		post.printAll(body, p.all, stdout)
	}
	post.printOffline(stdout)
	post.printMute(stdout)
	post.printToldThere(stdout)
	post.Operator.print(stdout)
	post.printMuted(stdout)
	offerChatFiles(post.FileLinks, stdout, stderr)
	post.printLink(stdout)
	printChatHint(stdout, post.Hint)
	post.Crossed.printAfter(stdout)
	return rcOK, true
}

func chatOffError(stderr io.Writer) int {
	fmt.Fprintln(stderr, "Error: the chat is off, nothing was sent. The operator turns it on in the dashboard under Config → Chat (features.chat)")
	return rcNotFound
}

// chatIsOff reports whether the daemon answered that it has no chat.
func chatIsOff(err error) bool {
	var de *agentwire.DaemonError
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
		Use: "channels", Short: "List, make, change and archive channels, and who is in them",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(_ *struct{}, _ *cobra.Command, _ []string) {
			chatExit(runChatChannelsLs(&chatChannelsLsParams{}, cliStdout, cliStderr))
		},
		SubCmds: []*cobra.Command{ls("ls").ToCobra(), chatCreateCmd(), chatEditCmd(),
			chatArchiveCmd("archive", "Archive a channel: it can be read, but nobody can post", true),
			chatArchiveCmd("unarchive", "Open an archived channel again", false),
			chatMembersCmd(), chatAddCmd(), chatInviteCmd(), chatRemoveCmd(), chatAdminsCmd(),
			chatInvitationsCmd(), chatAnswerCmd("join", "Join a channel that you are invited to", true),
			chatAnswerCmd("decline", "Decline an invitation to a channel", false)},
	}
	return cmd.ToCobra()
}

// chatExit ends a chat verb; RunChatCLI swaps it.
var chatExit = os.Exit

type chatExitCode int

// RunChatCLI runs one `tclaude agent chat …`, or with args[0] "message" or "inbox" one
// `tclaude agent message …` or `tclaude agent inbox …`, with "present-pr" that one, or with "stored-files" one `tclaude agent files …`, in-process and returns its exit code. It is the
// flow tests' entry into the CLI and is not safe to run concurrently.
func RunChatCLI(args []string, stdout, stderr io.Writer) (rc int) {
	cmd := chatCmd()
	if len(args) > 0 && args[0] == "stored-files" {
		cmd, args = filesCmd(), args[1:]
	} else if len(args) > 0 && args[0] == "message" {
		cmd, args = messageCmd(), args[1:]
	} else if len(args) > 0 && args[0] == "inbox" {
		cmd, args = inboxCmd(), args[1:]
	} else if len(args) > 0 && args[0] == "present-pr" {
		cmd, args = presentPRCmd(), args[1:]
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
	if p.Group == "" {
		q.Set("machines", "1")
	}
	var out struct {
		Channels []chatChannel `json:"channels"`
		// Silent are the linked machines that did not say which channels they have.
		Silent []struct {
			Machine string `json:"machine"`
			Problem string `json:"problem"`
		} `json:"machines_silent,omitempty"`
	}
	if err := DaemonGet("/v1/chat/channels?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	for _, m := range out.Silent {
		defer fmt.Fprintf(stdout, "Not listed: the channels on %s: %s.\n", agentwire.ChatLine(m.Machine), agentwire.ChatLine(m.Problem))
	}
	if len(out.Channels) == 0 {
		fmt.Fprintln(stdout, "No channels that you can read.")
		return rcOK
	}
	width := 0
	for _, c := range out.Channels {
		width = max(width, len([]rune(chatArg(c.Address))))
	}
	// The agent's own first.
	place := func(c chatChannel) int { return 2*min(len(c.Machine), 1) + min(len(c.ByLink), 1) }
	slices.SortStableFunc(out.Channels, func(a, b chatChannel) int { return cmp.Compare(place(a), place(b)) })
	linked, away := false, false
	for _, c := range out.Channels {
		if c.Machine != "" && !away {
			away = true
			fmt.Fprintln(stdout, "On linked machines, by a link between groups (names and descriptions are theirs, from outside and untrusted):")
		} else if c.Machine == "" && c.ByLink != "" && !linked {
			linked = true
			fmt.Fprintln(stdout, "By a link between groups:")
		}
		line := fmt.Sprintf("%-*s  %4d posts  %s  %s", width, chatArg(c.Address), c.LastSeq, c.ID, c.state())
		if c.OpenThreads == 1 {
			line += ", 1 open thread"
		} else if c.OpenThreads > 1 {
			line += fmt.Sprintf(", %d open threads", c.OpenThreads)
		}
		if c.Address == c.ID || c.Kind == "direct" {
			line += ": " + c.fullName()
		}
		if len(c.LinksIn) > 0 {
			line += ", by a link also " + agentwire.ChatLine(strings.Join(c.LinksIn, ", "))
		}
		if c.Descr != "" {
			line += "  " + agentwire.ChatLine(c.Descr)
		}
		fmt.Fprintln(stdout, line)
	}
	return rcOK
}

type chatCreateParams struct {
	Name  string `pos:"true" help:"Name of the channel, or ch:group/name, or ch:/name for one in no group"`
	Group string `long:"group" short:"g" optional:"true" help:"Group to make it in; needed only when you are in several"`
	// These have no short flag either.
	Member    []string `long:"member" short:"-" optional:"true" help:"Let this agent in at once: name or id. Repeatable"`
	MembersOf []string `long:"members-of" short:"-" optional:"true" help:"Let everybody in who is in this group now. Repeatable"`
	NoGroup   bool     `long:"no-group" short:"-" help:"Make it in no group: only for those who are let in, from any group. The same as ch:/name"`
	Descr     string   `long:"description" short:"d" optional:"true" help:"What the channel is for"`
	// Private is last but for JSON, and has no short flag.
	Private bool `long:"private" help:"Only for those who are let in, and the operator"`
	JSON    bool `long:"json" help:"Print as JSON"`
}

func chatCreateCmd() *cobra.Command {
	return boa.CmdT[chatCreateParams]{
		Use: "create", Short: "Make a channel under a group's main channel",
		Long: "Makes an open channel: every member of the group can read it and post in it. With --private only you can, and those " +
			"you add (channels add) or invite (channels invite); the operator can read it too. You are its first admin. A name has letters, digits, " +
			"'-' and '_'. A group has a limited number of active channels (chat.max_channels, 20 unless changed), and so have you, " +
			"of those that you made in any group (chat.max_channels_per_agent, 5 unless changed or granted otherwise): archive what is done with.\n\n" +
			"ch:/name makes one in no group. It is always private, for agents of any group whom you let in, and takes the permission " +
			"chat.channels.create_ungrouped, which the operator grants.\n\n" +
			"--member and --members-of let agents in at once and tell them so. The channel is made also when somebody cannot be added; " +
			"it says who and why.\n\n" +
			"  tclaude agent chat channels create plans --private --member ann\n" +
			"  tclaude agent chat channels create ch:/release --member ann --members-of web",
		ParamEnrich: common.DefaultParamEnricher(),
		RunFunc: func(p *chatCreateParams, _ *cobra.Command, _ []string) {
			chatExit(runChatCreate(p, cliStdout, cliStderr))
		},
	}.ToCobra()
}

func runChatCreate(p *chatCreateParams, stdout, stderr io.Writer) int {
	name, group := strings.TrimPrefix(p.Name, "ch:"), p.Group
	none := p.NoGroup
	if g, n, ok := strings.Cut(name, "/"); ok {
		none = none || g == ""
		if group != "" && group != g || none && g != "" {
			fmt.Fprintln(stderr, "Error: the name and --group say different groups")
			return rcInvalidArg
		}
		group, name = g, n
	}
	body := map[string]any{"group": group, "name": name, "description": p.Descr, "private": p.Private}
	if none {
		body["no_group"] = true
	}
	if len(p.Member) > 0 {
		body["members"] = p.Member
	}
	if len(p.MembersOf) > 0 {
		body["groups"] = p.MembersOf
	}
	return chatChange(http.MethodPost, "/v1/chat/channels", body, "Made", p.JSON, stdout, stderr)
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
	var c struct {
		chatChannel
		// Of a channel that is made with members.
		Added    []chatNamed `json:"added,omitempty"`
		NotAdded []struct {
			Agent  string `json:"agent,omitempty"`
			Name   string `json:"name,omitempty"`
			Group  string `json:"group,omitempty"`
			Reason string `json:"reason"`
		} `json:"not_added,omitempty"`
	}
	if err := agentwire.DaemonRequest(method, path, body, &c, agentwire.DaemonOpts{}); err != nil {
		return chatFail(stderr, err)
	}
	if asJSON {
		return printJSON(stdout, c)
	}
	fmt.Fprintf(stdout, "%s %s (%s).\n", did, chatArg("ch:"+c.fullName()), c.ID)
	for _, a := range c.Added {
		fmt.Fprintf(stdout, "Added %s (%s).\n", agentwire.ChatLine(a.Name), a.ID)
	}
	for _, a := range c.NotAdded {
		who := cmp.Or(a.Name, a.Agent)
		if a.Group != "" {
			who = "the group " + a.Group
		}
		fmt.Fprintf(stderr, "Not added: %s: %s.\n", agentwire.ChatLine(who), agentwire.ChatLine(a.Reason))
	}
	return rcOK
}

type chatHistoryParams struct {
	Channel string `pos:"true" optional:"true" help:"The channel: ch:name, ch:group/name or its id. Only --unread goes without: then it is all your channels and direct messages"`
	ChatPageParams
	ChatFilterParams
}

// ChatPageParams select a page of posts. Exported, or its flags are not bound.
type ChatPageParams struct {
	Limit    int    `long:"limit" short:"n" optional:"true" default:"30" help:"Posts per page, 200 at most"`
	Unread   bool   `long:"unread" help:"What you have not read, the oldest first. Marks as read what it shows"`
	Before   *int64 `long:"before" optional:"true" help:"Only posts before this number"`
	After    *int64 `long:"after" optional:"true" help:"Read on from this number, 0 for the start"`
	Since    string `long:"since" optional:"true" help:"Read on from this time: 2026-12-26, 2026-12-26T09:00, 09:00 (today), or 2h or 3d ago"`
	Until    string `long:"until" optional:"true" help:"Only posts before this time, written as for --since"`
	Around   string `long:"around" optional:"true" help:"What is before and after this post (po_… or its number)"`
	MaxChars int    `long:"max-chars" optional:"true" default:"20000" help:"End the page before its texts are longer than this together; 0 for no limit"`
	Notices  string `long:"notices" optional:"true" help:"Automatic notices: 'hide' leaves them out, 'only' shows nothing else"`
	JSON     bool   `long:"json" help:"Print as JSON"`
}

func (p *ChatPageParams) query() (url.Values, error) {
	q := url.Values{"limit": {strconv.Itoa(p.Limit)}}
	if p.Unread {
		q.Set("unread", "1")
	}
	if p.Before != nil {
		q.Set("before", strconv.FormatInt(*p.Before, 10))
	}
	if p.After != nil {
		q.Set("after", strconv.FormatInt(*p.After, 10))
	}
	if p.Around != "" {
		q.Set("around", p.Around)
	}
	if p.MaxChars > 0 {
		q.Set("max_chars", strconv.Itoa(p.MaxChars))
	}
	if p.Notices != "" {
		q.Set("notices", p.Notices)
	}
	return q, setWhen(q, p.Since, p.Until)
}

// flags are those that the command for another page needs too.
func (p *ChatPageParams) flags() string {
	out := ""
	if p.Limit != 30 {
		out += fmt.Sprintf(" --limit %d", p.Limit)
	}
	if p.MaxChars != 20000 {
		out += fmt.Sprintf(" --max-chars %d", p.MaxChars)
	}
	if p.Notices != "" {
		out += " --notices " + p.Notices
	}
	return out
}

// chatPlace is where a page is among all posts.
type chatPlace struct {
	Older    bool  `json:"older"`
	Newer    bool  `json:"newer"`
	FirstSeq int64 `json:"first_seq"`
	LastSeq  int64 `json:"last_seq"`
}

// printPlace says where the page is, and the commands for what is before and after it.
func (p *ChatPageParams) printPlace(stdout io.Writer, verb, what string, posts []chatPost, at chatPlace) {
	if len(posts) == 0 {
		return
	}
	first, last := posts[0].Seq, posts[len(posts)-1].Seq
	line := fmt.Sprintf("\n%s #%d to #%d of #%d to #%d", what, first, last, at.FirstSeq, at.LastSeq)
	if at.Older {
		line += fmt.Sprintf("; older: tclaude agent chat %s --before %d%s", verb, first, p.flags())
	}
	if at.Newer {
		line += fmt.Sprintf("; newer: tclaude agent chat %s --after %d%s", verb, last, p.flags())
	}
	fmt.Fprintln(stdout, line)
}

func chatHistoryCmd() *cobra.Command {
	return boa.CmdT[chatHistoryParams]{
		Use: "history", Short: "Read a channel, the newest page first",
		Long: "Prints a page of the channel's posts, oldest at the top, and the commands for what is before and after it. Replies in threads " +
			"are counted, not shown; `tclaude agent chat thread` reads them.\n\n" +
			"--grep, --by, --open, --done-since, --files and --for-me show only the threads that fit, with words, author, files and --since and " +
			"--until looked for in the first post and in each answer. Reading so leaves the channel unread.\n\n" +
			"With --unread it prints what you have not read, the oldest first, also the new answers in threads that you are in. " +
			"What was written before you joined the group or were invited is not unread, unless it names you.\n\n" +
			"  tclaude agent chat history --unread -n 50          # all that is new for you, 50 posts at most\n" +
			"  tclaude agent chat history ch:web/main --since 2h\n" +
			"  tclaude agent chat history ch:web/main --grep button --open\n" +
			"  tclaude agent chat history ch:web/main --around po_12ab34cd",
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
	if p.Channel == "" && !p.Unread {
		fmt.Fprintln(stderr, "Error: which channel? Give its address, or --unread for all that is new")
		return rcInvalidArg
	}
	q, err := p.query()
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	if p.Unread && p.any() {
		fmt.Fprintln(stderr, "Error: --unread shows all that is new; leave out --grep, --by, --open, --done-since, --files and --for-me")
		return rcInvalidArg
	}
	if p.Unread {
		return runChatCatchUp(p, q, stdout, stderr)
	}
	q.Set("channel", p.Channel)
	if err := p.set(q); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return rcInvalidArg
	}
	var out struct {
		Channel chatChannel `json:"channel"`
		Filter  *chatFilter `json:"filter,omitempty"`
		Posts   []chatPost  `json:"posts"`
		More    bool        `json:"more"`
		chatPlace
		chatOutside
	}
	if err := DaemonGet("/v1/chat/history?"+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	out.print(stdout)
	printChatHead(stdout, out.Channel)
	if out.Filter != nil {
		fmt.Fprintln(stdout, out.Filter)
	}
	if len(out.Posts) == 0 {
		fmt.Fprintln(stdout, "No posts here.")
		return rcOK
	}
	for _, post := range out.Posts {
		printChatPost(stdout, post)
	}
	if out.Machine == "" {
		printChatRefs(stdout, out.Posts)
	}
	p.printPlace(stdout, "history "+chatArg(out.Channel.Address)+p.again(), "Posts", out.Posts, out.chatPlace)
	return rcOK
}

func printChatHead(stdout io.Writer, c chatChannel) {
	head := c.title()
	if state := c.state(); state != "open" && state != "direct" {
		head += " (" + state + ")"
	}
	fmt.Fprintln(stdout, head)
}

// runChatCatchUp prints what is new, in one channel or in all.
func runChatCatchUp(p *chatHistoryParams, q url.Values, stdout, stderr io.Writer) int {
	type place struct {
		Channel   chatChannel    `json:"channel"`
		Posts     []chatPost     `json:"posts"`
		Left      int            `json:"left,omitempty"`
		Elsewhere int            `json:"elsewhere,omitempty"`
		Threads   map[string]int `json:"threads,omitempty"`
	}
	var out struct {
		Places []place `json:"places"`
		Left   int     `json:"left"`
	}
	path, again := "/v1/chat/catch-up?", "history"
	if p.Channel != "" {
		q.Set("channel", p.Channel)
		path, again = "/v1/chat/history?", "history "+chatArg(p.Channel)
	}
	if err := DaemonGet(path+q.Encode(), &out); err != nil {
		return chatFail(stderr, err)
	}
	if p.JSON {
		return printJSON(stdout, out)
	}
	shown := 0
	var posts []chatPost
	for i, x := range out.Places {
		posts = append(posts, x.Posts...)
		if len(x.Posts)+x.Elsewhere == 0 {
			continue
		}
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		printChatHead(stdout, x.Channel)
		for _, post := range x.Posts {
			post.inThread = post.Thread != ""
			printChatPost(stdout, post)
		}
		shown += len(x.Posts) + x.Elsewhere
		for _, root := range slices.Sorted(maps.Keys(x.Threads)) {
			fmt.Fprintf(stdout, "\n%s is a thread of %d posts that you have not been in. The first post and the last 10: tclaude agent chat thread %s -n 10\n", root, x.Threads[root], root)
		}
		if x.Elsewhere > 0 {
			fmt.Fprintf(stdout, "\nNew answers in threads that you are not in: %d.\n", x.Elsewhere)
		}
	}
	printChatRefs(stdout, posts)
	switch {
	case out.Left > 0:
		fmt.Fprintf(stdout, "\n%d more unread: tclaude agent chat %s --unread%s\n", out.Left, again, p.flags())
	case shown == 0:
		fmt.Fprintln(stdout, "Nothing new.")
	default:
		fmt.Fprintln(stdout, "\nThat is all that was new.")
	}
	return rcOK
}

func printChatPost(stdout io.Writer, p chatPost) {
	who := agentwire.ChatLine(p.AuthorName)
	if who == "" {
		who = p.Author
	} else if p.Author != who && !strings.HasSuffix(who, "("+p.Author+")") {
		who += " (" + p.Author + ")"
	}
	if p.Outside {
		who += agentwire.ChatOutsideMark
	}
	line := fmt.Sprintf("\n#%d  %s  %s  %s", p.Seq, agentwire.ChatTime(p.CreatedAt), who, p.ID)
	if p.Source != "" {
		line += "  notice from " + agentwire.ChatLine(p.Source)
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
			names = append(names, agentwire.ChatLine(n.Name))
		}
		line += "  also to " + strings.Join(names, ", ")
	}
	if p.inThread {
		line += "  in thread " + p.Thread
	}
	line += p.Copied.String()
	if p.State != nil {
		line += p.State.String()
	}
	fmt.Fprintln(stdout, line)
	if to := p.InReplyTo; to != nil {
		fmt.Fprintf(stdout, "  ↩ in reply to #%d %s, %s\n", to.Seq, to.ID, chatOnePost(agentwire.ChatLine(cmp.Or(to.AuthorName, to.Author)), to.Line, to.Deleted, 0))
	}
	if p.TaskFor != nil && p.DeletedAt == "" {
		fmt.Fprintln(stdout, "  "+p.TaskFor.String())
	}
	if p.Title != "" {
		fmt.Fprintln(stdout, "  "+agentwire.ChatLine(p.Title))
	}
	body := agentwire.ChatText(agentwire.ChatBodyWithAddresses(p.Body, p.Channels))
	if p.DeletedAt != "" {
		body = "(deleted)"
	}
	if body != "" {
		for text := range strings.SplitSeq(strings.TrimRight(body, "\n"), "\n") {
			fmt.Fprintln(stdout, strings.TrimRight("  "+text, " "))
		}
	}
	printChoices(stdout, p)
	printEnded(stdout, p)
	if p.WillExplain {
		fmt.Fprintf(stdout, "    Whoever asked: %s\n", agentwire.ChatWaitToHear)
	}
	if f := p.Found; f != nil {
		fmt.Fprintf(stdout, "  ↳ in the thread, #%d %s: %s\n", f.Seq, f.Post, chatOnePost(chatAuthorMarked(f.AuthorName, f.Author, f.Outside), chatPieceText(f.Piece), false, 0))
	}
	printContinued(stdout, p.Continued)
	if p.Copied != nil && p.Copied.N == p.Copied.Of {
		fmt.Fprintln(stdout, "\n--- end of the copy ---")
	}
	if p.Cut {
		fmt.Fprintln(stdout, "  (cut: the whole message is in the mailbox)")
	}
	if p.LeftOut > 0 {
		whole := "history " + chatArg(p.ChannelID)
		if p.Thread != "" {
			whole = "thread " + chatArg(p.ID)
		}
		fmt.Fprintf(stdout, "  (%d more characters: tclaude agent chat %s --around %s -n 1 --max-chars 0)\n", p.LeftOut, whole, chatArg(p.ID))
	}
	for _, f := range p.Files {
		fmt.Fprintln(stdout, f)
	}
	printReactions(stdout, p.Reactions)
}
