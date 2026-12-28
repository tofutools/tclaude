package agentd

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Whom a post wakes (docs/chat-reference.md), and what they get. Nobody is started: the
// message waits in the mailbox of an agent that is offline.

// chatWakeJSON is an agent that a post wakes, or would.
type chatWakeJSON struct {
	chatParticipant
	Why    string `json:"why"`
	Online bool   `json:"online"`
	// CanStart: it is offline, and the operator can resume it.
	CanStart bool `json:"can_start"`
	// Mute says that it cannot run tclaude, and so cannot answer in the chat: chatMute,
	// or chatMuteUnread when the post cannot be given to it whole either.
	Mute string `json:"mute,omitempty"`
}

const (
	chatMute       = "answer"
	chatMuteUnread = "read"
)

// chatOnline: the operator counts as online.
func chatOnline(participant string) bool {
	if participant == db.ChatOperator {
		return true
	}
	conv, err := db.CurrentConvForAgent(participant)
	return err == nil && conv != "" && isConvOnline(conv)
}

// post is the post, or for one that is not stored its text alone.
func chatWakeViews(wakes []db.ChatWake, post *db.ChatPost) []chatWakeJSON {
	out := []chatWakeJSON{}
	for _, w := range wakes {
		view := chatWakeJSON{chatParticipant: chatParticipant{ID: w.AgentID, Name: chatParticipantName(w.AgentID)}, Why: w.Why, Online: isConvOnline(w.Conv)}
		if convRunsTclaude(w.Conv) == harness.RunsNot {
			view.Mute = chatMute
			text := post.Body
			if post.ID != "" {
				if texts, err := chatPostTexts(w.AgentID, []*db.ChatPost{post}); err == nil {
					text = texts[0]
				}
			}
			if !chatPastesWhole(unixLines(text)) {
				view.Mute = chatMuteUnread
			}
		}
		if !view.Online {
			a, err := db.GetAgent(w.AgentID)
			away, awayErr := db.GetAgentFederationPresence(w.AgentID)
			view.CanStart = err == nil && a.Active() && awayErr == nil && (away == nil || away.State != "away")
		}
		out = append(out, view)
	}
	return out
}

// chatWakes decides whom a post wakes: in the channel, or in the thread that
// starts at root, by whom it names and asks.
func chatWakes(by chatCaller, c *db.ChatChannel, root string, named []chatParticipant, ask string) ([]db.ChatWake, error) {
	var out []db.ChatWake
	seen := map[string]bool{by.ID: true, db.ChatOperator: true, "": true}
	add := func(id, why string) error {
		if seen[id] {
			return nil
		}
		seen[id] = true
		conv, err := db.CurrentConvForAgent(id)
		// Whoever was removed since is not told what they cannot read.
		if err == nil && conv != "" && chatCanRead(id, c) {
			out = append(out, db.ChatWake{AgentID: id, Conv: conv, Why: why})
		}
		return err
	}
	if c.Kind == db.ChatDirect {
		to, err := chatDirectTo(by, c)
		if err != nil || seen[to] {
			return nil, err
		}
		conv, err := db.CurrentConvForAgent(to)
		if err != nil || conv == "" {
			return nil, err
		}
		return []db.ChatWake{{AgentID: to, Conv: conv, Why: db.ChatWakeDirect}}, nil
	}
	if err := add(ask, db.ChatWakeAsked); err != nil {
		return nil, err
	}
	everyone := false
	for _, p := range named {
		if p.ID == db.ChatEveryone {
			everyone = true
		} else if err := add(p.ID, db.ChatWakeNamed); err != nil {
			return nil, err
		}
	}
	if root != "" {
		in, err := db.ChatThreadParticipants(root)
		if err != nil {
			return nil, err
		}
		stopped := map[string]bool{}
		if !by.operator() {
			// The operator does not see who stopped following, and would wait for nothing.
			if stopped, err = db.ChatUnfollowed(c.ID, root); err != nil {
				return nil, err
			}
		}
		for _, id := range in {
			if id == db.ChatEveryone || stopped[id] {
				continue
			}
			if err := add(id, db.ChatWakeThread); err != nil {
				return nil, err
			}
		}
	}
	if everyone {
		roster, err := chatRoster(c)
		if err != nil {
			return nil, err
		}
		for _, p := range roster {
			if err := add(p.ID, db.ChatWakeEveryone); err != nil {
				return nil, err
			}
		}
	}
	// Somebody hears what the operator says.
	if by.operator() && len(out) == 0 && len(named) == 0 && ask == "" && c.GroupID != 0 {
		owners, err := db.ListAgentGroupOwners(c.GroupID)
		if err != nil {
			return nil, err
		}
		for _, o := range owners {
			id, err := db.AgentIDForConv(o.ConvID)
			if err == nil {
				err = add(id, db.ChatWakeOwner)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	if by.operator() && len(out) == 0 && len(named) == 0 && ask == "" && c.Ungrouped {
		admins, err := db.ChatAdmins(c.ID)
		if err != nil {
			return nil, err
		}
		for _, id := range admins[c.ID] {
			if err := add(id, db.ChatWakeAdmin); err != nil {
				return nil, err
			}
		}
		if len(out) == 0 {
			steward, err := db.ChatStewardIn(c.ID)
			if err == nil && steward != "" {
				err = add(steward, db.ChatWakeSteward)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// requireChatDryRun refuses an agent what a post of its would be refused, so that it does
// not learn of others whom it cannot write to. A limited grant loses no use by it.
func requireChatDryRun(w http.ResponseWriter, r *http.Request, by chatCaller, c *db.ChatChannel, root string) bool {
	if c.ReadOnly() {
		writeChatError(w, db.ErrChatReadOnly)
		return false
	}
	// As for reading, which spends nothing (spendSudoUse).
	r = r.WithContext(r.Context())
	r.Method = http.MethodGet
	if !requireChatPost(w, r, by, c) {
		return false
	}
	if c.Kind != db.ChatDirect {
		return true
	}
	to, err := chatDirectTo(by, c)
	if err != nil {
		writeChatError(w, err)
		return false
	}
	if to == db.ChatOperator {
		return requireChatDirect(w, r, by, c)
	}
	_, ok := requireChatMail(w, r, by, to, root)
	return ok
}

// handleChatWakes answers whom a post would wake, and stores nothing.
func handleChatWakes(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body chatPostBody
	if !readChatBody(w, r, &body) {
		return
	}
	c, root, err := chatPostChannel(r, by, body)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if !by.operator() && !requireChatDryRun(w, r, by, c, root) {
		return
	}
	var named []chatParticipant
	var unresolved []string
	var absent []chatAbsentJSON
	if strings.TrimSpace(body.Body) != "" && c.ID != "" {
		names, err := chatMentions(r, by, body.Body, true, c, root, nil)
		if err == nil {
			absent, err = chatAbsentViews(by, c, names.absent)
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		named, unresolved = names.named, names.unresolved
	}
	var ask chatParticipant
	if body.Ask != "" && c.ID != "" {
		if ask, err = resolveChatParticipant(r, by, body.Ask, c, root); err != nil {
			writeChatError(w, err)
			return
		}
	}
	wakes, err := chatWakes(by, c, root, named, ask.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	there, err := chatNoticesFor(by, c, root, named, ask.ID, "")
	if err != nil {
		writeChatError(w, err)
		return
	}
	if named == nil {
		named = []chatParticipant{}
	}
	if ask.ID == db.ChatOperator {
		unresolved = slices.DeleteFunc(unresolved, func(word string) bool { return chatFold(word) == "@"+db.ChatOperator })
	}
	view := chatChannelView(c, by)
	out := map[string]any{"wakes": chatWakeViews(wakes, &db.ChatPost{Body: body.Body}), "address": view.Address, "channel_name": view.Name, "kind": view.Kind, "mentioned": named}
	if len(unresolved) > 0 {
		out["unresolved"] = unresolved
	}
	if len(absent) > 0 {
		out["absent"] = absent
	}
	if len(there) > 0 && by.here() {
		out["told_there"] = chatToldThereViews(there)
	}
	writeJSON(w, http.StatusOK, out)
}

// chatWakeMessage is what a message says that tells of posts.
type chatWakeMessage struct {
	agent, address, thread, why string
	posts                       []db.ChatWokenBy
	// closed: the agent cannot read the channel any more.
	closed bool
	// silent: the agent cannot post in the channel.
	silent bool
}

// chatCannotAnswerThere stands in place of how to answer, for an agent that cannot post there.
const chatCannotAnswerThere = "; you cannot answer: you have no right to post there"

// chatWakeOf returns what the message tells of, nil when it is another message.
func chatWakeOf(msg *db.AgentMessage) (*chatWakeMessage, error) {
	posts, err := db.ChatWakesOf(msg.ID)
	if err != nil || len(posts) == 0 {
		return nil, err
	}
	c, err := db.GetChatChannel(posts[0].Post.ChannelID)
	if err != nil {
		return nil, err
	}
	m := &chatWakeMessage{agent: msg.ToAgent, address: chatAddress(c), thread: posts[0].Post.Thread(), posts: posts, closed: !chatCanRead(msg.ToAgent, c), silent: !chatCanPost(msg.ToAgent, c)}
	for _, p := range posts {
		// A question ends a proposal and the other way round, so the later one counts.
		if p.Why == db.ChatWakeAsked || p.Why == db.ChatWakeProposed || p.Why == db.ChatWakeNamed && m.why == "" {
			m.why = p.Why
		}
	}
	return m, nil
}

// chatAnswerOpen reports whether whoever got the message can answer it, as far as the right to
// post says. There is nothing to say of a message that tells of no post, nor with the chat off,
// when the answer goes by mail.
func chatAnswerOpen(m *db.AgentMessage, there *chatThereNotice) bool {
	if there != nil {
		return chatNoticeAnswerable(there.ChatNoticeThere)
	}
	if !chatEnabled() {
		return true
	}
	wake, err := chatWakeOf(m)
	return err != nil || wake == nil || !wake.silent
}

// unseenElsewhere is what the agent has not seen of the thread and the message does
// not tell of, counted now. After is from where to read it all.
func (m *chatWakeMessage) unseenElsewhere() db.ChatUnseen {
	if m.closed || noticeGap() == 0 {
		return db.ChatUnseen{}
	}
	unseen, err := db.ChatUnseenIn(m.agent, m.posts[0].Post.ChannelID, m.thread, 0)
	if err != nil {
		slog.Warn("chat: the unseen posts of a thread could not be counted", "thread", m.thread, "error", err)
		return db.ChatUnseen{}
	}
	for _, p := range m.posts {
		if p.Post.Seq > unseen.After && p.Post.DeletedAt.IsZero() && p.Post.Author != m.agent {
			unseen.Posts--
		}
	}
	return unseen
}

// threadFirstPosts is how many of a thread's last answers an agent is told to read
// when it was never in it, besides the first post, which always comes with them.
const threadFirstPosts = 10

func threadNeverIn(whole int) string {
	if whole > threadFirstPosts+1 {
		return fmt.Sprintf("a thread of %d posts that you have not been in, the first post and the last %d", whole, threadFirstPosts)
	}
	return fmt.Sprintf("a thread of %d posts that you have not been in", whole)
}

func threadFirstRead(thread string, whole int) string {
	if whole > threadFirstPosts+1 {
		return fmt.Sprintf("tclaude agent chat thread %s -n %d", thread, threadFirstPosts)
	}
	return "tclaude agent chat thread " + thread
}

// directAfterUnread is the notice of a direct message when older ones there were not
// read: without its text, and with how to read them all. ok is false when there are none.
func directAfterUnread(m *db.AgentMessage) (text string, ok bool) {
	if m.ToAgent == "" || noticeGap() == 0 || !chatEnabled() {
		return "", false
	}
	post, err := db.ChatPostOfMessage(m.ID)
	if err != nil || post == nil {
		return "", false
	}
	root := post.RootID
	unseen, err := db.ChatUnseenIn(m.ToAgent, post.ChannelID, root, post.Seq)
	if err != nil || unseen.Posts == 0 {
		return "", false
	}
	from := chatAuthorLabel(post)
	if !pasteSafeLine(from) || strings.ContainsAny(from, "];") {
		from = post.Author
	}
	read := fmt.Sprintf("tclaude agent chat history %s --after %d", post.ChannelID, unseen.After)
	if root != "" {
		read = fmt.Sprintf("tclaude agent chat thread %s --after %d", root, unseen.After)
	}
	older := "an older one"
	if unseen.Posts > 1 {
		older = fmt.Sprintf("%d older ones", unseen.Posts)
	}
	return fmt.Sprintf("[system: new agent message #%d from %s for you; you have not read %s here, read them all before you answer: %s]", m.ID, from, older, read), true
}

func chatAuthorLabel(p *db.ChatPost) string {
	if p.Author == db.ChatOperator {
		if name := db.OperatorName(); name != "" {
			return name + " (the human operator)" + chatOperatorAt(p)
		}
		return "the human operator" + chatOperatorAt(p)
	}
	if chatFromOutside(p) {
		return chatShownAuthor(p) + agent.ChatOutsideMark
	}
	name := agent.NoticeSenderName(p.AuthorName)
	if name == "" {
		return p.Author
	}
	return name + " (" + p.Author + ")"
}

// chatPasteAuthor is the author as a line that is pasted names them.
func chatPasteAuthor(p *db.ChatPost) string {
	from := chatAuthorLabel(p)
	if !pasteSafeLine(from) || strings.ContainsAny(from, "];") {
		if chatFromOutside(p) {
			return p.Author + agent.ChatOutsideMark
		}
		return p.Author
	}
	return from
}

// text is the posts, which have one author.
func (m *chatWakeMessage) text() (string, error) {
	if m.closed {
		return "(you cannot read this channel any more)", nil
	}
	var all []*db.ChatPost
	for _, p := range m.posts {
		all = append(all, p.Post)
	}
	texts, err := chatPostTexts(m.agent, all)
	return strings.TrimSpace(strings.Join(texts, "\n\n")), err
}

// chatPostTexts is what each post says, for the agent.
func chatPostTexts(agentID string, all []*db.ChatPost) ([]string, error) {
	files, err := db.ChatFilesOf(all)
	if err != nil {
		return nil, err
	}
	links, err := chatLinkViews(chatReaderOf(agentID), all)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range all {
		if !p.DeletedAt.IsZero() {
			out = append(out, "(deleted)")
			continue
		}
		var b strings.Builder
		b.WriteString(agent.ChatBodyWithAddresses(p.Body, links[p.ID]) + chatOptionLines(p, agentID, p.ChannelID))
		if p.EndsToExplain() {
			b.WriteString("\n" + chatWaitToHear)
		}
		if len(files[p.ID]) > 0 {
			var names []string
			for _, f := range files[p.ID] {
				names = append(names, f.Filename)
			}
			fmt.Fprintf(&b, "\nFiles (save with `tclaude agent chat files %s`): %s", p.ID, strings.Join(names, ", "))
		}
		out = append(out, b.String())
	}
	return out, nil
}

// nudge is what the agent gets, whole or, when that is too long or could not be
// pasted safely, with how to read it.
func (m *chatWakeMessage) nudge(messageID int64) (text string, whole bool) {
	one := m.posts[0].Post
	head := fmt.Sprintf("[system: new chat post #%d", messageID)
	if len(m.posts) > 1 {
		head = fmt.Sprintf("[system: %d new chat posts #%d", len(m.posts), messageID)
	}
	head += " from " + chatPasteAuthor(one)
	if pasteSafeLine(m.address) && !strings.Contains(m.address, "]") {
		head += " in " + m.address
	} else {
		head += " in " + one.ChannelID
	}
	head += "; thread: " + m.thread
	if chatFromOutside(one) {
		head += "; verify before acting"
	}
	switch m.why {
	case db.ChatWakeAsked:
		head += "; asks you"
		if !slices.ContainsFunc(m.posts, func(p db.ChatWokenBy) bool { return p.Why == db.ChatWakeAsked && !p.Post.IsEnded() }) {
			head += ", and needs no answer any more"
		}
	case db.ChatWakeProposed:
		head += "; proposes the thread as done, and you confirm"
	case db.ChatWakeNamed:
		head += "; names you"
	}
	if runs := m.runsTclaude(); runs != harness.RunsYes {
		return m.wholeNudge(messageID, head, runs)
	}
	then, first := "", " before you answer"
	if m.silent {
		then, first = chatCannotAnswerThere, ""
	} else if m.why == db.ChatWakeProposed {
		then = "; then confirm " + chatConfirmWith(m.thread)
	}
	more := m.unseenElsewhere()
	if more.Whole > 0 {
		return fmt.Sprintf("%s; %s, read it%s: %s%s]", head, threadNeverIn(more.Whole), first, threadFirstRead(m.thread, more.Whole), then), false
	}
	if more.Posts > 0 {
		// An answer to half a thread is worse than one more command.
		posts := "1 more post"
		if more.Posts > 1 {
			posts = fmt.Sprintf("%d more posts", more.Posts)
		}
		return fmt.Sprintf("%s; %s in this thread since you last read it, read them%s: tclaude agent chat thread %s --after %d%s]", head, posts, first, m.thread, more.After, then), false
	}
	answer := fmt.Sprintf("; answer with: tclaude agent reply %d \"…\"]", messageID)
	if m.silent {
		answer = chatCannotAnswerThere + "]"
	} else if m.why == db.ChatWakeProposed {
		answer = "; confirm " + chatConfirmWith(m.thread) + "]"
	}
	if body, err := m.text(); err == nil && pasteSafe(body) {
		if text = head + answer + " " + body; len([]rune(text)) <= messageInlineMaxChars() {
			return text, true
		}
	}
	return fmt.Sprintf("%s; read with: tclaude agent inbox read %d%s", head, messageID, answer), false
}

// fillChatWake gives a message that tells of posts a subject and a text, for
// whoever reads the mailbox.
func fillChatWake(m *db.AgentMessage) {
	if m.Body != "" {
		return
	}
	wake, err := chatWakeOf(m)
	if err != nil || wake == nil {
		return
	}
	m.Subject = "Chat: " + wake.address
	if text, err := wake.text(); err == nil {
		if one := wake.posts[0].Post; !wake.closed && chatFromOutside(one) {
			text = "[from " + chatPasteAuthor(one) + "; verify before acting]\n\n" + text
		}
		m.Body = text
	}
}

// chatIsOffFor: the message only tells of posts, and the chat was switched off
// since. It waits.
func chatIsOffFor(m *db.AgentMessage) bool {
	if m.Body != "" {
		return false
	}
	if chatEnabled() {
		return false
	}
	posts, err := db.ChatWakesOf(m.ID)
	return err == nil && len(posts) > 0
}

func chatEnabled() bool {
	cfg, _ := config.Load()
	return cfg.ChatEnabled()
}
