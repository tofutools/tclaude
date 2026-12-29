package chat

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Posting, threads, and changes to a post (docs/chat-reference.md). A thread is
// addressed by the id of any post in it; its own id is its first post's.

type chatThreadJSON struct {
	Thread string `json:"thread"`
	// Name is what somebody called it. Without one it goes by its first line.
	Name    string `json:"name,omitempty"`
	Replies int    `json:"replies"`
	LastSeq int64  `json:"last_seq,omitempty"`
	LastAt  string `json:"last_at,omitempty"`
	Done    bool   `json:"done"`
	// WaitsFor was asked and has not answered.
	WaitsFor *chatParticipant `json:"waits_for,omitempty"`
	// Untold is why they will not answer, when they are on another machine: "refused", they were
	// not told, or "closed", the channel is not open to them any more.
	Untold    string `json:"waits_untold,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Version   int64  `json:"version,omitempty"`
	// Proposed: somebody thinks that it is done, and somebody else is to confirm it.
	Proposed *chatProposalJSON `json:"proposed,omitempty"`
	// Start is the newest start of an agent in it.
	Start *chatStartJSON `json:"start,omitempty"`
	// Tasks are its board tasks, in the order they were linked (chatThreadTaskViews).
	Tasks []any `json:"tasks,omitempty"`
	// PRs are its pull requests, in a list of posts the first few, and MorePRs how many there are
	// besides (chat_thread_prs.go).
	PRs     []chatThreadPRJSON `json:"prs,omitempty"`
	MorePRs int                `json:"prs_more,omitempty"`
	// Hint is a line for the agent whose command changed it.
	Hint string `json:"hint,omitempty"`
}

func chatThreadView(t db.ChatThread) chatThreadJSON {
	out := chatThreadJSON{Thread: t.RootID, Name: t.Name, Replies: t.Replies, LastSeq: t.LastSeq, LastAt: core.Rfc3339(t.LastAt), Done: t.Done, UpdatedBy: t.UpdatedBy,
		UpdatedAt: core.Rfc3339(t.UpdatedAt), Version: t.Version, Proposed: chatProposalOf(t), Start: chatStartView(t.Start)}
	if t.WaitsFor != "" {
		out.WaitsFor = &chatParticipant{ID: t.WaitsFor, Name: core.ChatParticipantName(t.WaitsFor)}
		out.Untold = t.Untold
	}
	return out
}

func chatNoPost(id string) error {
	return &chatRefError{status: http.StatusNotFound, code: "not_found", message: "no post " + id + " that you can read"}
}

// resolveChatPost finds a post by its id, in a channel that the caller can
// read.
func resolveChatPost(r *http.Request, by chatseam.Caller, id string) (*db.ChatPost, *db.ChatChannel, error) {
	p, c, err := findChatPost(id)
	if err != nil {
		return nil, nil, err
	}
	if ok, err := chatReads(r, by, c); err != nil {
		return nil, nil, err
	} else if !ok {
		return nil, nil, chatNoPost(id)
	}
	return p, c, nil
}

// findChatPost finds a post by its id, whoever can read it.
func findChatPost(id string) (*db.ChatPost, *db.ChatChannel, error) {
	if !db.IsChatPostID(id) {
		if err := chatOnlyThere(id); err != nil {
			return nil, nil, err
		}
		return nil, nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "which post? Give its id (po_…), as chat history shows it"}
	}
	p, err := db.GetChatPost(id)
	if err == db.ErrChatPostNotFound {
		return nil, nil, chatNoPost(id)
	} else if err != nil {
		return nil, nil, err
	}
	c, err := db.GetChatChannel(p.ChannelID)
	return p, c, err
}

// chatMentions resolves whom the caller's post names, if it can be a post.
// root is the thread that it is in, "" for none, and before are those it named before an edit.
func chatMentions(r *http.Request, by chatseam.Caller, body string, files bool, c *db.ChatChannel, root string, before []db.ChatMention) (chatNamed, error) {
	if err := db.CheckChatBody(body, files); err != nil {
		return chatNamed{}, err
	}
	linked, err := chatLinkedNames(by, c, root, body)
	if err != nil {
		return chatNamed{}, err
	}
	var outside func(text string) (*chatNames, error)
	if by.Here() {
		outside = func(text string) (*chatNames, error) { return chatOutside(r, by, c, text) }
	}
	there, err := chatNamesElsewhere(r, by, c, root, body)
	if err != nil {
		return chatNamed{}, err
	}
	out, err := resolveChatMentions(body, c, before, linked, there, func() bool {
		return by.Operator() || by.Agent() && need.Rights.Allows(r, by.Conv, core.PermChatMentionAll, chatseam.In(c))
	}, outside)
	if err != nil || files {
		return out, err
	}
	var names []string
	for _, p := range slices.Concat(out.named, out.absent) {
		names = append(names, p.Name)
	}
	for _, name := range out.unresolved {
		names = append(names, strings.TrimPrefix(name, "@"))
	}
	_, body = agentwire.ChatWaking(body)
	return out, checkChatSays(body, names...)
}

// chatNamesOf splits participants into their ids and their names by id.
func chatNamesOf(who []chatParticipant) (ids []string, names map[string]string) {
	names = map[string]string{}
	for _, p := range who {
		ids = append(ids, p.ID)
		if p.Name != p.ID || !strings.HasPrefix(p.ID, "agt_") {
			names[p.ID] = p.Name
		}
	}
	return ids, names
}

func auditChat(r *http.Request, c *db.ChatChannel) {
	need.Audit.Group(r, c.GroupName)
	need.Audit.Label(r, chatAddress(c))
}

// chatPostBody is what a sender sends as a post.
type chatPostBody struct {
	// Channel may be left out with Thread.
	Channel string `json:"channel"`
	Thread  string `json:"thread"`
	Body    string `json:"body"`
	Key     string `json:"key"`
	// ReplyTo is the post that it answers, the thread's first one or an answer. Thread may be left
	// out with it. Only has its author told, and those whom the text names, unless the text says
	// it with a word.
	ReplyTo string `json:"reply_to"`
	Only    bool   `json:"only"`
	// Ask names the participant that the thread waits for from now on.
	Ask  string `json:"ask"`
	Done bool   `json:"done"`
	// Options are for whom it asks to pick from, with Multi several of them, and
	// Recommend is the number of one, from 1.
	Options   []db.ChatOption `json:"options"`
	Multi     bool            `json:"multi"`
	Recommend int             `json:"recommend"`
	// Pick answers the thread's newest question with the numbers of options. Question
	// is the one that the sender was shown: another one takes no pick.
	Pick     []int  `json:"pick"`
	Question string `json:"question"`
	// ReadTo is up to which number the operator saw the channel, when a filter hid what is
	// new: a post does not mark what is after it as read.
	ReadTo *int64 `json:"read_to"`
	// AttachmentToken names the files that the dashboard has uploaded.
	AttachmentToken string `json:"attachment_token"`
	// Later has a post with files to another machine answered at once: it goes on by itself, and
	// /v1/chat/sending tells how far it is.
	Later bool `json:"later"`

	// Crossed is what to do when others have written in the thread since the sender last read
	// it: "hold" the post once, or send it and "show" theirs.
	Crossed string `json:"crossed"`
	// ReadUpTo is the number of the newest post in the thread that the sender has read: the post
	// is held for any that others wrote after it.
	ReadUpTo int64 `json:"seen"`

	// title is the subject of a reply that was sent as a message.
	title string
	// reply: it answers a message, to the command for that.
	reply bool
	// propose has the thread proposed as done, for Ask to confirm if it is given, and reopen
	// opens it again (handleChatThreadState).
	propose, reopen bool
	// confirm closes it with Done only while it is proposed.
	confirm bool
	// seen goes with confirm: the highest version that was read (db.ConfirmChatThread).
	seen int64
	// ends is a question that the post ends, endWhy why, and endExplains whether its author will
	// explain what to do instead (sendChatQuestionEnd).
	ends, endWhy string
	endExplains  bool
	// start says for which new agent the post is a task. That its author may post here was
	// settled before the spawn, and the post wakes nobody: the agent gets it with its brief,
	// and it is nobody else's to take.
	start *db.ChatStart
}

// handleChatPost adds a post or a reply. The author is the caller, whatever
// the body says.
func handleChatPost(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body chatPostBody
	files, ok := readChatPost(w, r, &body)
	if !ok {
		return
	}
	defer files.finish()
	body.inThread()
	if files.token = body.AttachmentToken; !files.check(w, by) {
		return
	}
	if handleChatPostThere(w, r, by, body, files) {
		return
	}
	if sent, ok := sendChatPost(w, r, by, body, files); ok {
		writeChatPosted(w, by, sent.channel, sent.post, sent.unresolved, sent.answer(by))
	}
}

type chatSent struct {
	channel    *db.ChatChannel
	post       *db.ChatPost
	created    bool
	unresolved []string
	wakes      []db.ChatWake
	notices    []db.ChatNotice
	absent     []chatAbsentJSON
	// toOperator: it is a direct message to the operator.
	toOperator bool
	// done: it marked its thread done.
	done bool
	// waking is what chose whom it wakes (db.ChatPost.Waking).
	waking string
	// crossed is what the sender had not read.
	crossed *chatCrossedJSON
}

// answer is what the sender learns beside the post.
func (s chatSent) answer(by chatseam.Caller) map[string]any {
	if !by.Here() {
		// Whom it reaches, and not whether they are there.
		told := []map[string]string{}
		for _, w := range s.wakes {
			told = append(told, map[string]string{"id": w.AgentID, "name": core.ChatParticipantName(w.AgentID), "why": w.Why})
		}
		// The operator is woken by nothing, but whoever wrote "@operator" is to see whose it was.
		why := ""
		if mentions, err := db.ChatMentionsOf([]*db.ChatPost{s.post}); err == nil &&
			slices.ContainsFunc(mentions[s.post.ID], func(m db.ChatMention) bool { return m.Participant == db.ChatOperator }) {
			why = "named"
		}
		if s.post.Asks == db.ChatOperator {
			why = "asked"
		}
		if why != "" {
			told = append(told, map[string]string{"id": db.ChatOperator, "name": core.OperatorCalled(), "why": why})
		}
		out := map[string]any{"created": s.created, "told": told}
		s.addMuted(out)
		return out
	}
	out := map[string]any{"created": s.created, "wakes": chatWakeViews(s.wakes, s.post)}
	if s.waking != "" {
		out["waking"] = s.waking
	}
	if s.crossed != nil {
		out["crossed"] = s.crossed
	}
	if len(s.absent) > 0 {
		out["absent"] = s.absent
	}
	if len(s.notices) > 0 {
		out["told_there"] = chatToldThereViews(s.notices)
	}
	if !by.Operator() && (s.toOperator || s.post.Asks == db.ChatOperator) {
		if status := core.OperatorStatus(); status != nil {
			out["operator"] = map[string]any{"name": core.OperatorCalled(), "status": status}
		}
	}
	if !by.Operator() {
		s.addMuted(out)
	}
	if s.created && by.Agent() && s.post.RootID == "" && s.post.Source == "" && s.channel.Kind != db.ChatDirect && !s.done {
		out["hint"] = chatNewThreadHint(s.post.ID)
	}
	if s.created {
		if offer := offerChatFileLinks(by.Conv, s.post); offer != nil {
			out["file_links"] = offer
		}
	}
	return out
}

// addMuted says until when the operator muted the place in which they are asked: whoever asks
// can go on with something else. A mute for good is not told.
func (s chatSent) addMuted(out map[string]any) {
	if s.post.Asks != db.ChatOperator {
		return
	}
	later, err := db.ReadChatLater()
	if err != nil {
		slog.Warn("chat: whether a question's thread is muted could not be read", "post", s.post.ID, "error", err)
	} else if at := later.Until(s.channel.ID, s.post.Thread()); !at.IsZero() {
		out["muted_until"] = core.Rfc3339(at)
	}
}

// sendChatPost checks and stores a post, or answers with a refusal.
func sendChatPost(w http.ResponseWriter, r *http.Request, by chatseam.Caller, body chatPostBody, files *chatPostFiles) (sent chatSent, ok bool) {
	c, root, err := chatPostChannel(r, by, body)
	if err != nil {
		writeChatError(w, err)
		return sent, false
	}
	to, err := body.answered(r, by, root)
	if err != nil {
		writeChatError(w, err)
		return sent, false
	}
	auditChat(r, c)
	// The store refuses a new post in a read-only channel, but still answers
	// the retry of one from before.
	if !c.ReadOnly() && body.start == nil && !requireChatPost(w, r, by, c) {
		return sent, false
	}
	// A retry only asks for the post from before, whoever has left since.
	retry, err := db.ChatKeyUsed(c.ID, by.ID, body.Key)
	if err != nil {
		writeChatError(w, err)
		return sent, false
	}
	crossed, err := body.crossing(by, c, root)
	if err != nil && !retry {
		writeChatError(w, err)
		return sent, false
	}
	if crossed != nil && crossed.Hold && !retry {
		// Before anything is asked or stored for it.
		if err := crossed.Look(by.ID, c.ID, root); err != nil {
			writeChatError(w, err)
			return sent, false
		}
		if crossed.Count > 0 {
			writeChatHeld(w, by, c, root, crossed)
			return sent, false
		}
	}
	if root != "" && !retry && (body.Done || body.reopen || body.confirm) {
		first, err := db.GetChatPost(root)
		if err != nil {
			writeChatError(w, err)
			return sent, false
		}
		if !requireChatThreadChange(w, r, by, c, first) {
			return sent, false
		}
	}
	choices, err := body.choices()
	if err != nil {
		writeChatError(w, err)
		return sent, false
	}
	pick, err := body.pick(by, root, retry)
	if err != nil {
		writeChatError(w, err)
		return sent, false
	}
	text := body.Body
	if pick != nil && !retry {
		text = pick.Text()
	}
	var mail *chatMail
	if !retry && c.Kind == db.ChatDirect && !c.ReadOnly() {
		if err := db.CheckChatBody(text, files.any()); err != nil {
			writeChatError(w, err)
			return sent, false
		}
		to, err := chatDirectTo(by, c)
		if err != nil {
			writeChatError(w, err)
			return sent, false
		}
		// Before anything is made or asked for it.
		if !files.any() && pick == nil && !body.propose {
			if err := checkChatSays(text, core.ChatParticipantName(to), db.OperatorName()); err != nil {
				writeChatError(w, err)
				return sent, false
			}
		}
		if to == db.ChatOperator {
			sent.toOperator = true
			if !requireChatDirect(w, r, by, c) {
				return sent, false
			}
		} else if m, ok := requireChatMail(w, r, by, to, root); ok {
			mail = &m
		} else {
			return sent, false
		}
		if c.ID == "" {
			if c, err = db.ChatDirectChannel(by.ID, c.Name, true); err != nil {
				writeChatError(w, err)
				return sent, false
			}
			auditChat(r, c)
		}
	}
	var named []chatParticipant
	var links []db.ChatLink
	if !retry {
		// A name alone says who is to confirm that a thread is done.
		names, err := chatMentions(r, by, body.Body, files.any() || pick != nil || body.propose || body.start != nil, c, root, nil)
		if err == nil {
			sent.absent, err = chatAbsentViews(by, c, names.absent)
		}
		if err != nil {
			writeChatError(w, err)
			return sent, false
		}
		named, sent.unresolved = names.named, names.unresolved
		if body.start != nil {
			named = append([]chatParticipant{{ID: body.start.Agent, Name: body.start.Name}}, named...)
		}
		if links, err = chatLinksIn(r, by, text, c, nil); err != nil {
			writeChatError(w, err)
			return sent, false
		}
	}
	var ask chatParticipant
	if body.Ask != "" && !retry {
		if ask, err = resolveChatParticipant(r, by, body.Ask, c, root); err != nil {
			writeChatError(w, err)
			return sent, false
		}
	}
	var confirmer chatParticipant
	if body.propose && !retry {
		if confirmer, err = chatConfirmer(by, c, root, named, ask); err != nil {
			writeChatError(w, err)
			return sent, false
		}
		ask = chatParticipant{}
	}
	if !requireChatAskInside(w, r, by, c, root, cmp.Or(ask.ID, confirmer.ID)) {
		return sent, false
	}
	if ask.ID == db.ChatOperator || confirmer.ID == db.ChatOperator {
		// The question reaches them.
		sent.unresolved = slices.DeleteFunc(sent.unresolved, func(word string) bool { return chatFold(word) == "@"+db.ChatOperator })
	}
	name := chatWriterName(by)
	ids, names := chatNamesOf(named)
	if ask.ID != "" && names[ask.ID] == "" {
		names[ask.ID] = ask.Name
	}
	if confirmer.ID != "" && names[confirmer.ID] == "" {
		names[confirmer.ID] = confirmer.Name
	}
	if !retry && body.start == nil {
		var waking string
		if body.ends == "" { // else the text is ours, with somebody's reason in it
			waking, _ = agentwire.ChatWaking(body.Body)
		}
		if err := checkChatWaking(waking, c, named, len(sent.unresolved)+len(sent.absent) > 0, cmp.Or(ask.ID, confirmer.ID)); err != nil {
			writeChatError(w, err)
			return sent, false
		}
		waking, also, err := body.tells(by, c, root, to, named, waking)
		if err != nil {
			writeChatError(w, err)
			return sent, false
		}
		sent.waking = waking
		if sent.wakes, err = chatWakes(by, c, root, named, cmp.Or(ask.ID, confirmer.ID), waking, also...); err != nil {
			writeChatError(w, err)
			return sent, false
		}
		if sent.notices, err = chatNoticesFor(by, c, root, named, ask.ID, confirmer.ID, waking, also...); err != nil {
			writeChatError(w, err)
			return sent, false
		}
		for i := range sent.wakes {
			if confirmer.ID != "" && sent.wakes[i].Why == db.ChatWakeAsked {
				sent.wakes[i].Why = db.ChatWakeProposed
			}
		}
	}
	// Last, so that a refused post stores nothing and leaves an upload as it was.
	if !retry && !files.store(w, by) {
		return sent, false
	}
	if !retry && !by.Here() && !chatPeerMayStore(w, r, by, c, len(sent.wakes), len(text)) {
		return sent, false
	}
	if !retry && by.AtMachine() != "" {
		wakes := len(sent.wakes)
		for _, n := range sent.notices {
			// Those who are in the thread only have a limit that a large thread goes on with.
			if n.Why != db.ChatWakeThread {
				wakes++
			}
		}
		if !chatPeerMayWake(w, by.AtMachine(), wakes) {
			return sent, false
		}
	}
	in := db.NewChatPost{ChannelID: c.ID, ReplyTo: body.Thread, InReplyTo: body.ReplyTo, Author: by.ID, AuthorName: name, Title: body.title,
		Body: text, Key: body.Key, Choices: choices, Pick: pick, Ends: body.ends, EndWhy: body.endWhy, EndExplains: body.endExplains, Mentions: ids, Names: names, Links: links, WaitsFor: ask.ID, AskedAs: body.Ask, Done: body.Done,
		Waking: sent.waking, Reopen: body.reopen, Confirm: body.confirm, Seen: body.seen, Propose: body.propose, ProposeTo: confirmer.ID, ReadTo: body.ReadTo, Start: body.start,
		Files: files.stored, HasFiles: files.any(), Crossed: crossed}
	sent.channel, sent.done = c, body.Done
	if mail != nil {
		sent.post, sent.created, err = mail.send(by, in, sent.waking == agentwire.ChatSilent)
	} else {
		// A direct message to an agent is the message that wakes it.
		in.Wakes, in.Notices = sent.wakes, sent.notices
		sent.post, sent.created, err = db.AddChatPost(in)
	}
	if err != nil || !sent.created {
		sent.wakes, sent.notices = nil, nil
	} else if mail == nil {
		for _, wake := range sent.wakes {
			need.Mail.Deliver(wake.Conv)
		}
		if len(sent.notices) > 0 {
			need.Machines.Kick()
		}
	}
	files.kept = err == nil && sent.created
	if full, is := core.AgentMessageQueueFull(err); is {
		core.WriteQueueFull(w, mail.conv, full)
		return sent, false
	} else if errors.Is(err, db.ErrChatCrossed) {
		writeChatHeld(w, by, c, root, crossed)
		return sent, false
	} else if err != nil {
		writeChatError(w, err)
		return sent, false
	}
	if !sent.created && sent.post.DeletedAt.IsZero() {
		// The first answer may not have come through, and with it who is still not there.
		names, err := chatMentions(r, by, sent.post.Body, true, c, root, nil)
		if err == nil {
			sent.absent, err = chatAbsentViews(by, c, names.absent)
		}
		if err != nil {
			writeChatError(w, err)
			return sent, false
		}
	}
	// Writing in a channel puts the operator in it, so that they see what follows.
	if sent.created && by.Operator() && c.Kind != db.ChatDirect {
		if _, err := db.SetChatOperatorIn(c.ID, by.ID, true); err != nil {
			writeChatError(w, err)
			return sent, false
		}
	}
	if sent.created {
		chatPushes.add(sent.post)
	}
	if sent.created && crossed != nil {
		if by.Here() {
			chatCrossings.set(by.ID, cmp.Or(root, c.ID), crossed, false)
		}
		// The post is out: an error here must not have it sent again.
		if sent.crossed, err = chatCrossedView(by, c, root, crossed); err != nil {
			slog.Warn("chat: what crossed with a post is not shown", "post", sent.post.ID, "error", err)
		}
	}
	return sent, true
}

// chatPostChannel finds the channel that a post is for, and the thread, "" for
// none. A direct one that nobody has written in yet has no id.
func chatPostChannel(r *http.Request, by chatseam.Caller, body chatPostBody) (c *db.ChatChannel, root string, err error) {
	switch {
	case strings.HasPrefix(body.Channel, "dm:"):
		// Whom one can message, one need not be able to read.
		c, err = resolveChatDirect(by, body.Channel)
	case body.Channel != "" || body.Thread == "":
		c, err = resolveChatChannel(r, by, body.Channel, false)
	}
	if err != nil || body.Thread == "" {
		return c, "", err
	}
	p, in, err := chatPostToAnswer(r, by, body.Thread)
	if err != nil {
		return nil, "", err
	}
	if c != nil && c.ID != in.ID {
		return nil, "", &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "the thread " + body.Thread + " is not in " + body.Channel}
	}
	return in, p.Thread(), nil
}

// chatPostToAnswer finds a post that the caller knows of: one that they can read, or in
// their direct messages, as whoever is written to can answer without the right to read.
func chatPostToAnswer(r *http.Request, by chatseam.Caller, id string) (*db.ChatPost, *db.ChatChannel, error) {
	p, c, err := findChatPost(id)
	if err != nil {
		return nil, nil, err
	}
	reads := false
	if c.Kind == db.ChatDirect && by.Here() {
		reads, err = db.IsChatMember(c.ID, by.ID)
	}
	if err == nil && !reads {
		reads, err = chatReads(r, by, c)
	}
	if err != nil {
		return nil, nil, err
	} else if !reads {
		return nil, nil, chatNoPost(id)
	}
	return p, c, nil
}

// send puts the post in the agent's mailbox and in the chat, or in neither.
func (m *chatMail) send(by chatseam.Caller, in db.NewChatPost, silent bool) (*db.ChatPost, bool, error) {
	var files []db.AgentMessageAttachment
	for _, f := range in.Files {
		files = append(files, db.AgentMessageAttachment{Filename: f.Filename, ContentType: f.ContentType, SizeBytes: f.SizeBytes, StoragePath: f.StoragePath})
	}
	msg := &db.AgentMessage{GroupID: m.groupID, FromConv: by.Conv, ToConv: m.conv, Subject: in.Title, Body: in.Body, ParentID: m.parentID,
		ToRecipients: []string{m.conv}, OperatorAuthored: by.Operator(), Chat: &db.AgentMessageChat{Post: in, InChat: true, Silent: silent}}
	_, _, err := need.Mail.QueueFiles(msg, files)
	if errors.Is(err, db.ErrChatPostExists) {
		// The same request twice at once: this one only gets the post.
		return db.AddChatPost(in)
	} else if err != nil {
		return nil, false, err
	}
	return msg.Chat.Posted, true, nil
}

// answerChatMessage is a reply to a message that is a post in the chat and has
// no agent to answer in the mailbox: it goes into the post's thread. It reports
// whether the message is one.
func answerChatMessage(w http.ResponseWriter, r *http.Request, conv string, messageID int64, body chatPostBody, files *chatPostFiles) bool {
	if cfg, _ := config.Load(); !cfg.ChatEnabled() {
		return false
	}
	p, err := db.ChatPostOfMessage(messageID)
	if err != nil || p == nil {
		return false
	}
	by, err := chatseam.AgentHereByConv(conv)
	if err != nil || !by.Agent() {
		return false
	}
	body.Thread, body.ReplyTo = p.Thread(), p.ID
	if sent, ok := sendChatPost(w, r, by, body, files); ok {
		answer := sent.answer(by)
		answer["chat"] = true
		writeChatPosted(w, by, sent.channel, sent.post, sent.unresolved, answer)
	}
	return true
}

// writeChatPosted answers a post or an edit, with whom it names. It leaves out
// the text, which the sender has: answers are kept for retries.
func writeChatPosted(w http.ResponseWriter, by chatseam.Caller, c *db.ChatChannel, p *db.ChatPost, unresolved []string, out map[string]any) {
	mentions, err := db.ChatMentionsOf([]*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	files, err := db.ChatFilesOf([]*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	if len(files) > 0 {
		out["files"] = chatFileViews(files[p.ID])
	}
	view := chatChannelView(c, by)
	out["id"], out["seq"], out["thread"], out["channel_id"], out["address"] = p.ID, p.Seq, p.Thread(), c.ID, view.Address
	out["channel_name"], out["kind"] = view.Name, view.Kind
	out["mentioned"] = chatMentionViews(mentions[p.ID])
	links, err := chatLinkViews(chatReader(by), []*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	if len(links) > 0 {
		out["channels"] = links[p.ID]
	}
	if link := chatPostURL(p); link != "" && by.Here() {
		out["url"] = link
	}
	if len(unresolved) > 0 {
		out["unresolved"] = unresolved
	}
	// A retry can give back a post that was deleted since: it is not there.
	if !p.DeletedAt.IsZero() {
		out["deleted_at"] = core.Rfc3339(p.DeletedAt)
	}
	core.WriteJSON(w, http.StatusOK, out)
}

// handleChatPostEdit changes the text of the caller's own post.
func handleChatPostEdit(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		Post string `json:"post"`
		Body string `json:"body"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	p, c, err := resolveChatPost(r, by, body.Post)
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if p.Copied != nil {
		core.WriteError(w, http.StatusForbidden, "auth", "nobody can change a copy: it stays as it was made")
		return
	}
	if p.Author != by.ID || p.Source != "" {
		core.WriteError(w, http.StatusForbidden, "auth", "only its author can change a post, and nobody an automatic notice")
		return
	}
	if !requireChatPost(w, r, by, c) {
		return
	}
	if c.Kind == db.ChatDirect && p.Body != body.Body && !requireChatDirect(w, r, by, c) {
		return
	}
	mail, unlock, ok := chatMailToChange(w, c, p)
	if !ok {
		return
	}
	defer unlock()
	out, unresolved := map[string]any{}, []string(nil)
	if mail != nil && mail.ReadAt.IsZero() {
		if err := core.CheckMailText(mail, body.Body); err != nil {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		edited, not, err := changeChatPost(r, by, c, p, body.Body, mail.ID, out)
		if err == nil {
			out["mail"] = core.MailChangeOf(mail, core.MailReplaced)
			writeChatPosted(w, by, c, edited, not, out)
			return
		} else if !core.MailTooLate(err) {
			writeChatError(w, err)
			return
		}
		// It was read just now.
		if mail, err = db.GetAgentMessage(mail.ID); err != nil {
			writeChatError(w, err)
			return
		}
	}
	p, unresolved, err = changeChatPost(r, by, c, p, body.Body, 0, out)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if mail != nil && !mail.ReadAt.IsZero() {
		out["mail"] = core.MailChangeOf(mail, core.MailRead)
	}
	writeChatPosted(w, by, c, p, unresolved, out)
}

// chatMailToChange returns the message that a direct message to an agent is, nil for any
// other post. Until unlock nothing sends it.
func chatMailToChange(w http.ResponseWriter, c *db.ChatChannel, p *db.ChatPost) (m *db.AgentMessage, unlock func(), ok bool) {
	none := func() {}
	if c.Kind != db.ChatDirect || !p.DeletedAt.IsZero() {
		return nil, none, true
	}
	m, err := db.MessageOfChatPost(p.ID)
	if err != nil {
		writeChatError(w, err)
		return nil, none, false
	}
	if m == nil || !m.ReadAt.IsZero() {
		return m, none, true
	}
	unlock, ok = need.Mail.Still(m.ToConv)
	if !ok {
		core.WriteMailOnItsWay(w, m.ID)
		return nil, none, false
	}
	// It may have been read while we waited.
	if m, err = db.GetAgentMessage(m.ID); err != nil {
		unlock()
		writeChatError(w, err)
		return nil, none, false
	}
	return m, unlock, true
}

// replaceChatMail is an edit of a direct message by its sender, who needs no right for it.
func replaceChatMail(w http.ResponseWriter, r *http.Request, conv string, m *db.AgentMessage, p *db.ChatPost, body string) (done bool, err error) {
	by, err := chatseam.AgentHereByConv(conv)
	if err == nil {
		var c *db.ChatChannel
		if c, err = db.GetChatChannel(p.ChannelID); err == nil {
			_, _, err = changeChatPost(r, by, c, p, body, m.ID, map[string]any{})
		}
	}
	if err == nil || core.MailTooLate(err) {
		return err == nil, err
	}
	writeChatError(w, err)
	return false, nil
}

// changeChatPost gives the post another text, with the names and links in it, and the message
// that it is, 0 for none.
func changeChatPost(r *http.Request, by chatseam.Caller, c *db.ChatChannel, p *db.ChatPost, text string, messageID int64, out map[string]any) (*db.ChatPost, []string, error) {
	before, err := db.ChatMentionsOf([]*db.ChatPost{p})
	if err != nil {
		return nil, nil, err
	}
	files, err := db.ChatFilesOf([]*db.ChatPost{p})
	if err != nil {
		return nil, nil, err
	}
	naming, err := chatMentions(r, by, text, len(files) > 0 || p.Pick != nil, c, p.Thread(), before[p.ID])
	if err != nil {
		return nil, nil, err
	}
	if len(naming.absent) > 0 {
		// Of those that it named already, the author was told then.
		old, err := chatMentions(r, by, p.Body, true, c, p.Thread(), before[p.ID])
		if err != nil {
			return nil, nil, err
		}
		absent, err := chatAbsentViews(by, c, slices.DeleteFunc(naming.absent, func(a chatParticipant) bool { return slices.Contains(old.absent, a) }))
		if err != nil {
			return nil, nil, err
		}
		if len(absent) > 0 {
			out["absent"] = absent
		}
	}
	ids, names := chatNamesOf(naming.named)
	linked, err := db.ChatLinksOf([]*db.ChatPost{p})
	if err != nil {
		return nil, nil, err
	}
	links, err := chatLinksIn(r, by, text, c, linked[p.ID])
	if err != nil {
		return nil, nil, err
	}
	if p, err = db.EditChatPostAndMail(p.ID, messageID, text, ids, names, links...); err != nil {
		return nil, nil, err
	}
	if offer := offerChatFileLinks(by.Conv, p); offer != nil {
		out["file_links"] = offer
	}
	return p, naming.unresolved, nil
}

// handleChatPostDelete empties a post: the caller's own, or for the operator
// any.
func handleChatPostDelete(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	p, c, err := resolveChatPost(r, by, r.URL.Query().Get("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if !by.Operator() {
		if p.Author != by.ID {
			core.WriteError(w, http.StatusForbidden, "auth", "only its author and the operator can delete a post")
			return
		}
		if !requireChatPost(w, r, by, c) {
			return
		}
	}
	mail, unlock, ok := chatMailToChange(w, c, p)
	if !ok {
		return
	}
	defer unlock()
	files, err := db.ChatFilesOf([]*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	out := map[string]any{}
	if mail != nil {
		// Whether it is too late or not, the post goes.
		paths, err := db.TakeBackMail(mail.ID, by.ID, core.MailTakenBackText(by.Conv))
		if err != nil && !core.MailTooLate(err) {
			writeChatError(w, err)
			return
		}
		if err == nil {
			out["mail"] = core.MailChangeOf(mail, core.MailTakenBack)
			defer core.RemoveMailFiles(paths)
		} else if mail, err = db.GetAgentMessage(mail.ID); err != nil {
			writeChatError(w, err)
			return
		} else if mail != nil && !mail.ReadAt.IsZero() {
			out["mail"] = core.MailChangeOf(mail, core.MailRead)
		}
	}
	if p, err = db.DeleteChatPost(p.ID, by.ID); err != nil {
		writeChatError(w, err)
		return
	}
	core.RemoveChatFiles(files[p.ID])
	out["id"], out["seq"], out["deleted_at"] = p.ID, p.Seq, core.Rfc3339(p.DeletedAt)
	core.WriteJSON(w, http.StatusOK, out)
}

// handleChatThread serves a thread's first post and a page of its replies, or without
// ?post= the list of threads.
func handleChatThread(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if r.URL.Query().Has("prs") {
		handleChatThreadPRs(w, r, by)
		return
	}
	if !r.URL.Query().Has("post") {
		handleChatThreadList(w, r, by)
		return
	}
	if there, err := chatIsThere(by, r.URL.Query().Get("post")); err != nil {
		writeChatError(w, err)
		return
	} else if there != nil {
		chatPageThere(w, r, by, there, "thread", "post")
		return
	}
	p, c, err := resolveChatPost(r, by, r.URL.Query().Get("post"))
	if err == nil && p.RootID != "" {
		p, err = db.GetChatPost(p.RootID)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	// Read again: this must not be older than the channel, whose version a
	// reader goes on from.
	if p, err = db.GetChatPost(p.ID); err != nil {
		writeChatError(w, err)
		return
	}
	first, err := chatPostViews(by, []*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	if err := chatAllThreadPRs(by, p.ID, first[0].State); err != nil {
		writeChatError(w, err)
		return
	}
	out := map[string]any{"first": first[0]}
	if link := chatPostURL(p); link != "" && by.Here() {
		out["url"] = link
	}
	if !by.Here() {
		out["can"] = []string{chatCanReact, chatCanDone, chatCanReply}
	}
	if by.Operator() {
		// Where the page draws its line "New", also in a muted thread, which counts nothing.
		if out["read_seq"], err = db.ChatThreadReadSeq(by.ID, c.ID, p.ID); err != nil {
			writeChatError(w, err)
			return
		}
	}
	chatPageAnswer(w, r, by, c, p.ID, "replies", out)
}

// handleChatThreadState marks a thread done, opens it again or proposes it as done, which
// whoever can post in the channel can, or has the caller follow it or not.
func handleChatThreadState(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		chatDoneBody
		// Follow: be told of the answers, or not any more.
		Follow *bool `json:"follow"`
		// LinkTask and UnlinkTask are board tasks (tk_…).
		LinkTask   string `json:"link_task"`
		UnlinkTask string `json:"unlink_task"`
		// Or a pull request, by its address.
		chatPRChange
		// Name names the thread, "" takes its name away.
		Name *string `json:"name"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	given := 0
	for _, is := range []bool{body.Done != nil, body.Follow != nil, body.Propose, body.LinkTask != "", body.UnlinkTask != "", body.Link != "", body.Unlink != "", body.Name != nil} {
		if is {
			given++
		}
	}
	if given != 1 || !body.fits() {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send done or follow, true or false, propose, name, link_task, unlink_task, link_pr or unlink_pr; ask goes with propose, confirm with done, seen with confirm and no body, body with done and propose")
		return
	}
	if chatDoneThere(w, r, by, body.chatDoneBody) {
		return
	}
	p, c, err := resolveChatPost(r, by, body.Thread)
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if body.Follow != nil {
		// It changes nothing for others, so whoever can read can do it.
		in, err := db.ChatThreadParticipants(p.Thread())
		if err == nil && *body.Follow && !slices.Contains(in, by.ID) {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", "you are not in this thread: who writes in it, or is named or asked there, is told of its answers")
			return
		}
		if err == nil {
			err = db.SetChatFollow(by.ID, c.ID, p.Thread(), *body.Follow)
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{"thread": p.Thread(), "follow": *body.Follow})
		return
	}
	if !requireChatPost(w, r, by, c) {
		return
	}
	if body.Done != nil || body.Propose {
		setChatDone(w, r, by, p, c, body.chatDoneBody)
		return
	}
	if !requireChatThreadChange(w, r, by, c, p) {
		return
	}
	if body.Name != nil {
		renameChatThread(w, r, by, c, p, *body.Name)
		return
	}
	if body.LinkTask != "" || body.UnlinkTask != "" {
		changeChatThreadTask(w, r, by, p, body.LinkTask+body.UnlinkTask, body.LinkTask != "")
		return
	}
	changeChatThreadPR(w, r, by, p, body.chatPRChange)
}

// chatDoneBody says what becomes of a thread.
type chatDoneBody struct {
	Thread string `json:"thread"`
	Done   *bool  `json:"done,omitempty"`
	// Propose it as done, for Ask to confirm or for who it falls to (chatConfirmer).
	Propose bool   `json:"propose,omitempty"`
	Ask     string `json:"ask,omitempty"`
	// Confirm closes it with Done only while it is proposed.
	Confirm bool `json:"confirm,omitempty"`
	// Seen goes with Confirm: the highest version that was read (db.ConfirmChatThread).
	Seen int64 `json:"seen,omitempty"`
	// Body is an answer that goes with the change, and Key that post's.
	Body string `json:"body,omitempty"`
	Key  string `json:"key,omitempty"`
}

// fits reports whether what goes only with something else has that.
func (b chatDoneBody) fits() bool {
	return (b.Body == "" || b.Done != nil || b.Propose) && (b.Ask == "" || b.Propose) &&
		(!b.Confirm || b.Done != nil && *b.Done) && (b.Seen == 0 || b.Confirm && b.Body == "")
}

// setChatDone does it, for a caller who may post in the channel.
func setChatDone(w http.ResponseWriter, r *http.Request, by chatseam.Caller, p *db.ChatPost, c *db.ChatChannel, body chatDoneBody) {
	// With words it is a post, which asks for itself.
	if !body.Propose && strings.TrimSpace(body.Body) == "" && !requireChatThreadChange(w, r, by, c, p) {
		return
	}
	post := chatPostBody{Thread: p.ID, Body: body.Body, Key: body.Key, Ask: body.Ask, propose: body.Propose, confirm: body.Confirm}
	if body.Propose {
		need.Audit.Detail(r, "proposed as done")
		if strings.TrimSpace(post.Body) == "" {
			post.Body = chatProposalText
		}
	} else {
		post.Done, post.reopen = *body.Done, !*body.Done
	}
	if post.Body != "" {
		chatThreadChanged(w, r, by, post)
		return
	}
	var t db.ChatThread
	var err error
	if body.Confirm {
		t, err = db.ConfirmChatThread(p.ID, by.ID, body.Seen)
	} else {
		t, err = db.SetChatThreadDone(p.ID, by.ID, *body.Done)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatThreadState(w, by, t.RootID)
}

// requireChatThreadChange refuses to mark a thread done or open and to link its tasks for an
// agent that uses the channel only by a link, unless it began the thread or is waited for there.
func requireChatThreadChange(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel, p *db.ChatPost) bool {
	via, err := chatThreadChangeRefused(r, by, c, p)
	if err != nil {
		writeChatError(w, err)
	} else if via != "" {
		core.WriteError(w, http.StatusForbidden, "auth", "you use this channel by "+via+
			": there only who began a thread, or is asked in it, marks it done or links something to it; you can propose it with done --propose")
	}
	return err == nil && via == ""
}

// chatThreadChangeRefused says by which link alone the caller is let in, when that is why it can't
// change the thread, else "". Whoever is of another machine never has more than a link.
func chatThreadChangeRefused(r *http.Request, by chatseam.Caller, c *db.ChatChannel, p *db.ChatPost) (string, error) {
	via := "a link"
	if by.Here() {
		from, err := chatOnlyByLink(r, by, c)
		if err != nil || from == nil {
			return "", err
		}
		via = "the link from " + from.Name
	}
	first, err := db.GetChatPost(p.Thread())
	if err != nil || first.Author == by.ID {
		return "", err
	}
	state, err := db.ChatThreadsOf([]*db.ChatPost{first})
	if t := state[first.ID]; err != nil || t.WaitsFor == by.ID || t.ProposedTo == by.ID {
		return "", err
	}
	return via, nil
}

// requireChatAskInside refuses that an agent that uses the channel only by a link has a thread
// of somebody else wait for another such agent: who is waited for may mark it done.
func requireChatAskInside(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel, root, asked string) bool {
	if root == "" || asked == "" || asked == db.ChatOperator {
		return true
	}
	if !by.Here() {
		// Whoever is of a linked machine has the channel by a link alone.
		first, err := db.GetChatPost(root)
		if err != nil {
			writeChatError(w, err)
			return false
		}
		if chatReadsOnlyByLink(asked, c) && first.Author != by.ID && first.Author != asked {
			core.WriteError(w, http.StatusForbidden, "auth", "you use this channel by a link: in a thread that you did not begin, ask somebody who is in the channel")
			return false
		}
		return true
	}
	via, err := chatOnlyByLink(r, by, c)
	if err == nil && via != nil && chatReadsOnlyByLink(asked, c) {
		var first *db.ChatPost
		if first, err = db.GetChatPost(root); err == nil && first.Author != by.ID && first.Author != asked {
			core.WriteError(w, http.StatusForbidden, "auth", "you use this channel by the link from "+via.Name+
				": in a thread that you did not begin, ask somebody who is in the channel")
			return false
		}
	}
	if err != nil {
		writeChatError(w, err)
	}
	return err == nil
}

// renameChatThread names the thread that p is in, for the operator or who began it.
func renameChatThread(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel, p *db.ChatPost, name string) {
	first := p
	if p.RootID != "" {
		var err error
		if first, err = db.GetChatPost(p.RootID); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if !by.Operator() {
		if first.Author != by.ID || first.Source != "" {
			core.WriteError(w, http.StatusForbidden, "auth", "only who began a thread names it, and the operator")
			return
		}
		// The other one reads the name as they would a post.
		if c.Kind == db.ChatDirect && strings.TrimSpace(name) != "" && !requireChatDirect(w, r, by, c) {
			return
		}
	}
	need.Audit.Detail(r, "named the thread")
	if err := db.RenameChatThread(first.ID, by.ID, name); err != nil {
		writeChatError(w, err)
		return
	}
	writeChatThreadState(w, by, first.ID)
}

// handleChatWaiting lists the open threads that wait for somebody, and in confirm those that
// somebody is to confirm as done, in the
// channels that the caller can read: ?on= a participant, ?channel= one
// channel. Read-only channels are left out, since nobody can answer there. For the operator, there
// has what is for them on linked machines, with ?machines=1 read there now, and =only alone, and
// back what they had muted until a time that is over.
func handleChatWaiting(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	q := r.URL.Query()
	machines := q.Get("machines")
	if machines == "only" {
		answer := map[string]any{"there": []chatWaitingThereJSON{}, "there_more": 0}
		if by.Operator() {
			if err := addChatWaitingThere(r, answer, true); err != nil {
				writeChatError(w, err)
				return
			}
		}
		core.WriteJSON(w, http.StatusOK, answer)
		return
	}
	var only *db.ChatChannel
	var err error
	if q.Has("channel") {
		if only, err = resolveChatChannel(r, by, q.Get("channel"), false); err != nil {
			writeChatError(w, err)
			return
		}
	}
	on := chatFold(q.Get("on"))
	if need.Who.OperatorsName(on) {
		on = db.ChatOperator
	}
	var in db.ChatPlaces
	var later db.ChatLater
	if by.Operator() {
		if in, err = db.ChatPlacesOf(by.ID); err == nil {
			later, err = db.ReadChatLater()
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
	}
	channels, names := map[string]*db.ChatChannel{}, map[string]string{}
	byLink := map[string]bool{}
	type waiting struct {
		chatThreadJSON
		Channel chatChannelJSON `json:"channel"`
		First   chatPostJSON    `json:"first"`
		// Question is an answer in the thread that asks and gives options.
		Question *chatPostJSON `json:"question,omitempty"`
		// Proposal is the post that proposes the thread as done.
		Proposal *chatPostJSON `json:"proposal,omitempty"`
		// Last is the newest answer, when it came after the proposal.
		Last *chatPostJSON `json:"last,omitempty"`
		// MutedUntil is for the operator, who is asked in what they muted until then.
		MutedUntil string `json:"muted_until,omitempty"`
	}
	list := func(threads []db.ChatThread, whom func(db.ChatThread) string, second func(db.ChatThread) (*db.ChatPost, error)) (out []waiting, more bool, err error) {
		out = []waiting{}
		for _, t := range threads {
			if only != nil && t.ChannelID != only.ID {
				continue
			}
			c, seen := channels[t.ChannelID]
			if !seen {
				if c, err = db.GetChatChannel(t.ChannelID); err != nil {
					return nil, false, err
				}
				if ok, err := chatReads(r, by, c); err != nil {
					return nil, false, err
				} else if !ok || c.ReadOnly() {
					c = nil
				}
				channels[t.ChannelID] = c
				if c != nil && only == nil {
					via, err := chatOnlyByLink(r, by, c)
					if err != nil {
						return nil, false, err
					}
					byLink[c.ID] = via != nil
				}
			}
			if c == nil {
				continue
			}
			who := whom(t)
			if byLink[c.ID] && who != by.ID {
				if in, err := db.ChatThreadHasPostBy(t.RootID, by.ID); err != nil {
					return nil, false, err
				} else if !in {
					continue
				}
			}
			if names[who] == "" {
				names[who] = chatFold(core.ChatParticipantName(who))
			}
			if on != "" && on != who && on != names[who] && (on != "me" || who != by.ID) {
				continue
			}
			if more = len(out) == chatPageMax; more {
				break
			}
			p, err := db.GetChatPost(t.RootID)
			if err != nil {
				return nil, false, err
			}
			posts := []*db.ChatPost{p}
			if asked, err := second(t); err != nil {
				return nil, false, err
			} else if asked != nil && asked.ID != p.ID {
				posts = append(posts, asked)
				if t.ProposedTo != "" {
					if later, err := db.ChatAnswerSince(t, asked); err != nil {
						return nil, false, err
					} else if later != nil {
						posts = append(posts, later)
					}
				}
			}
			views, err := chatPostViews(by, posts)
			if err != nil {
				return nil, false, err
			}
			view := chatChannelView(c, by)
			if by.Operator() {
				view.Along = chatAlong(c, in)
			}
			row := waiting{chatThreadJSON: chatThreadView(t), Channel: view, First: views[0]}
			if len(views) > 1 {
				if t.ProposedTo != "" {
					row.Proposal = &views[1]
				} else {
					row.Question = &views[1]
				}
			}
			if by.Operator() && who == by.ID {
				row.MutedUntil = core.Rfc3339(later.Until(t.ChannelID, t.RootID))
			}
			if len(views) > 2 {
				row.Last = &views[2]
			}
			out = append(out, row)
		}
		return out, more, nil
	}
	questions, err := db.ListChatWaiting("")
	if err != nil {
		writeChatError(w, err)
		return
	}
	proposals, err := db.ListChatProposals()
	if err != nil {
		writeChatError(w, err)
		return
	}
	out, more, err := list(questions, func(t db.ChatThread) string { return t.WaitsFor }, db.ChatWaitedQuestion)
	if err != nil {
		writeChatError(w, err)
		return
	}
	confirm, moreConfirm, err := list(proposals, func(t db.ChatThread) string { return t.ProposedTo }, func(t db.ChatThread) (*db.ChatPost, error) { return db.GetChatPost(t.ProposedPost) })
	if err != nil {
		writeChatError(w, err)
		return
	}
	answer := map[string]any{"waiting": out, "more": more, "confirm": confirm, "confirm_more": moreConfirm}
	whole := by.Operator() && only == nil && (on == "" || on == "me" || on == db.ChatOperator)
	if whole {
		if err := addChatBack(by, answer); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if whole && core.ChatMachinesOn() {
		if err := addChatWaitingThere(r, answer, machines == "1"); err != nil {
			writeChatError(w, err)
			return
		}
	}
	core.WriteJSON(w, http.StatusOK, answer)
}
