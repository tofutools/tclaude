package agentd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// A linked machine tells of posts there that are for somebody here (chat_notices.go is its side).
// What comes has ids alone. It waits in the agent's mailbox as a message, and the post is read
// there when the agent is given it, with the rights that the agent has then.

const (
	// chatNoticesThereMost is how many of a machine's notices wait for one agent.
	chatNoticesThereMost = 10
	// chatNoticeReadWait is for all that one machine is asked for at one time.
	chatNoticeReadWait = 3 * time.Second
)

// acceptChatNotice takes a notice in.
func (rt *fedRuntime) acceptChatNotice(peer *db.FederationPeer, env *proto.Envelope) {
	ack := func(p proto.AckPayload) { rt.sendControl(env.From.Instance, proto.KindAck, env.ID, p) }
	refuse := func(code, reason string) {
		slog.Info("federation: refused a chat notice", "from", env.From.Instance, "to_agent", env.To.Agent, "code", code)
		ack(proto.AckPayload{Status: proto.AckRefused, Code: code, Reason: reason})
	}
	var in proto.ChatNoticePayload
	if err := env.DecodePayload(&in); err != nil || !db.IsChatPostID(in.Post) || !db.IsChatPostID(in.Thread) || !db.IsChatChannelID(in.Channel) ||
		in.Group == "" || len(in.Group) > 100 || !slices.Contains([]string{db.ChatWakeAsked, db.ChatWakeNamed, db.ChatWakeThread}, in.Why) ||
		in.Confirm && in.Why != db.ChatWakeAsked || env.ExpiresAt.IsZero() || env.ExpiresAt.After(time.Now().Add(fedMaxInboundTTL)) {
		refuse(fedCodeMalformed, "bad chat notice")
		return
	}
	n := db.ChatNoticeThere{Peer: peer.InstanceID, Group: in.Group, Channel: in.Channel, Thread: in.Thread, Post: in.Post, Participant: cmp.Or(env.To.Agent, db.ChatOperator),
		Why: in.Why, Confirm: in.Confirm, CreatedAt: time.Now()}
	if in.Settled {
		// Whoever got the question hears of its end, whatever is open to them by now.
		if err := db.SettleChatNoticeThere(n.Peer, n.Post, n.Participant); err != nil {
			refuse(fedCodeInternal, "could not store it")
			return
		}
		ack(proto.AckPayload{Status: proto.AckAccepted})
		return
	}
	if seen, _ := db.FederationEnvelopeSeen(peer.InstanceID, env.ID); seen {
		ack(proto.AckPayload{Status: proto.AckAccepted})
		return
	}
	if !rt.allowInbound(peer.InstanceID) {
		refuse(fedCodeRateLimited, "peer exceeded inbound mail rate")
		return
	}
	conv := ""
	if n.Participant != db.ChatOperator {
		if conv, _ = db.CurrentConvForAgent(n.Participant); conv == "" {
			refuse(fedCodeNotExported, "not for anybody here")
			return
		}
	}
	// One answer for all that is not let in: why is nothing for the other machine.
	let, err := chatNoticeLetIn(n, conv)
	if err == nil && let && n.Why == db.ChatWakeAsked {
		// Who can't answer there is not asked, so that whoever asks can turn to somebody else.
		let, err = chatNoticeOpen(n, conv, PermChatPost)
	}
	if err != nil {
		refuse(fedCodeInternal, "could not check it")
		return
	} else if !let {
		refuse(fedCodeNotExported, "not for anybody here")
		return
	}
	if waiting, err := db.CountChatNoticesThere(n); err != nil {
		refuse(fedCodeInternal, "could not store it")
		return
	} else if conv != "" && waiting >= chatNoticesThereMost {
		refuse("too_many_notices", "too many of its notices wait there")
		return
	}
	_, err = db.AddChatNoticeThere(n, conv, env.ID, env.ExpiresAt)
	if err != nil && !errors.Is(err, db.ErrFederationDuplicate) {
		slog.Error("federation: a chat notice could not be stored", "error", err)
		refuse(fedCodeInternal, "could not store it")
		return
	}
	if conv == "" && err == nil {
		chatPushes.addThere(n)
	}
	ack(proto.AckPayload{Status: proto.AckAccepted})
	if conv != "" {
		enqueueDeliveryForConv(conv)
	}
}

// chatNoticeRequest is what the permission checks take, as nobody asks here.
func chatNoticeRequest() (*http.Request, error) {
	return http.NewRequest(http.MethodGet, "http://tclaude/internal/chat-notice", nil)
}

// chatNoticeReadable reports whether somebody here may read the group's open channels there now.
func chatNoticeReadable(n db.ChatNoticeThere, conv string) (bool, error) {
	return chatNoticeOpen(n, conv, PermChatRead)
}

// chatNoticeOpen is chatNoticeReadable, or with PermChatPost whether they may post there.
func chatNoticeOpen(n db.ChatNoticeThere, conv, slug string) (bool, error) {
	r, err := chatNoticeRequest()
	if err != nil {
		return false, err
	}
	link, err := chatLinkToMachine(r, conv, slug, n.Peer, n.Group)
	return link != nil, err
}

// chatNoticeAnswerable is chatCanPost for a post there.
func chatNoticeAnswerable(n db.ChatNoticeThere) bool {
	conv, err := db.CurrentConvForAgent(n.Participant)
	if err != nil || conv == "" {
		return true
	}
	r, err := chatNoticeRequest()
	if err != nil {
		return true
	}
	link, err := chatLinkToMachine(r, conv, PermChatPost, n.Peer, n.Group)
	return err != nil || link != nil
}

// chatNoticeLetIn: somebody here is told of a post there that they may read. An agent also has to
// have written in the thread, or a link leads from the group there to one that it is in, as for
// mail. For the operator it is enough that a link lets them read it.
func chatNoticeLetIn(n db.ChatNoticeThere, conv string) (bool, error) {
	if reads, err := chatNoticeReadable(n, conv); err != nil || !reads || conv == "" {
		return reads, err
	}
	if wrote, err := db.ChatWroteThere(n.Peer, n.Thread, n.Participant, time.Now()); err != nil || wrote {
		return wrote, err
	}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		return false, err
	}
	for _, l := range links {
		if l.Direction != "in" || l.Peer != n.Peer || l.RemoteGroupID != n.Group || l.LocalState != "active" || l.RemoteState != "active" || l.MessagingOff {
			continue
		}
		if member, err := db.FindMemberInGroup(l.LocalGroupID, conv); err != nil {
			return false, err
		} else if member != nil {
			return true, nil
		}
	}
	return false, nil
}

// chatThereText is what the machine said of a post when it was read, for the agent.
type chatThereText struct {
	author, address, body string
	// ended: it asks, and needs no answer any more.
	ended bool
	// names: it names the agent, or everybody.
	names bool
	// begin is as much of the text as was given, and leftOut how much was not: body is whole or empty.
	begin   string
	leftOut int
	deleted bool
	// group is what the machine calls it.
	group string
	// silent: the machine did not answer. refused: it did, but not with the post. The rest is empty.
	silent, refused bool
	// code and problem say why there is no post.
	code, problem string

	agent string
	at    time.Time
}

const (
	// chatThereFresh is how old a text may be that an agent is given. An agent can be busy for long
	// after it was read.
	chatThereFresh = time.Minute
	// chatThereRetry is after a fault here.
	chatThereRetry = 30 * time.Second
)

// chatTheresRead are the posts that were read for messages which are not delivered yet.
var chatTheresRead = struct {
	sync.Mutex
	texts   map[int64]*chatThereText
	reading map[int64]bool
}{texts: map[int64]*chatThereText{}, reading: map[int64]bool{}}

func chatThereTextOf(messageID int64) *chatThereText {
	chatTheresRead.Lock()
	defer chatTheresRead.Unlock()
	if text := chatTheresRead.texts[messageID]; text != nil && noticeNow().Sub(text.at) < chatThereFresh {
		return text
	}
	return nil
}

// chatReadLater runs what waits for another machine. Tests run it at once.
var chatReadLater = goBackground

// withoutChatUnread takes out of what an agent is to be given the notices from other machines whose
// post was not read just now, and has them read if the agent can be given anything. The agent is
// served again when that is done, so that nothing else waits for another machine.
func withoutChatUnread(agentID string, msgs []*db.AgentMessage, mayGive func() bool) []*db.AgentMessage {
	forgetChatTheresBut(agentID, msgs)
	var due []db.ChatNoticeThere
	out := slices.DeleteFunc(msgs, func(m *db.AgentMessage) bool {
		if m.Body != "" || m.FromConv != "" {
			return false
		}
		n, err := db.ChatNoticeThereOf(m.ID)
		if err != nil {
			slog.Warn("chat: a notice from another machine could not be read", "msg_id", m.ID, "error", err)
			return true
		}
		if n == nil {
			return false
		}
		if !chatMachinesOn() {
			return true // it waits, as chatIsOffFor
		}
		if chatThereTextOf(m.ID) != nil {
			// The rights are asked again: they may be others than when it was read.
			gone, err := chatNoticeGoneNow(*n)
			if gone {
				dropChatNoticeThere(m.ID)
			}
			return gone || err != nil
		}
		if nudgeRetryDue(m, time.Now()) {
			due = append(due, *n)
		}
		return true
	})
	if len(due) == 0 || !mayGive() {
		return out
	}
	chatTheresRead.Lock()
	due = slices.DeleteFunc(due, func(n db.ChatNoticeThere) bool { return chatTheresRead.reading[n.MessageID] })
	for _, n := range due {
		chatTheresRead.reading[n.MessageID] = true
	}
	chatTheresRead.Unlock()
	if len(due) > 0 {
		chatReadLater(func() {
			if readChatNoticesThere(due) {
				enqueueAgentNudge(agentID)
			} else {
				noticeAfter(chatThereRetry, func() { enqueueAgentNudge(agentID) })
			}
		})
	}
	return out
}

// chatNoticeMayGoTo reports whether the agent could be given a notice now, so that no post is read
// for one who can't. If it only has to wait, the queue is served again. The caller holds
// lockNotices.
func chatNoticeMayGoTo(agentID, conv string) bool {
	if !deliverablePane(conv) {
		return false
	}
	sess := pickNudgeSession(conv)
	if sess == nil {
		return false
	}
	starting := harnessStarting(sess, noticeNow())
	anything, taken := noticeWaits(conv, sess, noticeNow())
	if starting || anything || taken {
		wakeQueueLater(conv, "agent:"+agentID, noticeGap(), starting)
		return false
	}
	return true
}

// forgetChatTheresBut drops the texts for messages that the agent is not to be given any more, and
// whatever is old.
func forgetChatTheresBut(agentID string, msgs []*db.AgentMessage) {
	chatTheresRead.Lock()
	defer chatTheresRead.Unlock()
	for id, text := range chatTheresRead.texts {
		if noticeNow().Sub(text.at) >= chatThereFresh || text.agent == agentID && !slices.ContainsFunc(msgs, func(m *db.AgentMessage) bool { return m.ID == id }) {
			delete(chatTheresRead.texts, id)
		}
	}
}

// dropChatNoticeThere deletes the message about a post that is not for the agent any more.
func dropChatNoticeThere(messageID int64) bool {
	if _, err := db.DeleteAgentMessagesByIDs([]int64{messageID}); err != nil {
		slog.Warn("chat: a notice that is not for the agent any more could not be dropped", "msg_id", messageID, "error", err)
		return false
	}
	return true
}

// readChatNoticesThere reads the posts for the messages. Machines are asked side by side, and one
// that is silent is not asked for the rest. ok is false after a fault here.
func readChatNoticesThere(all []db.ChatNoticeThere) (ok bool) {
	byPeer := map[string][]db.ChatNoticeThere{}
	for _, n := range all {
		byPeer[n.Peer] = append(byPeer[n.Peer], n)
	}
	var wg sync.WaitGroup
	var faults atomic.Int64
	for _, notices := range byPeer {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), chatNoticeReadWait)
			defer cancel()
			silent := false
			for _, n := range notices {
				text, gone, err := &chatThereText{silent: true}, false, error(nil)
				if silent {
					gone, err = chatNoticeGoneNow(n)
				} else {
					text, gone, err = readChatNoticeThere(ctx, n)
					silent = text.silent
				}
				if err != nil {
					slog.Warn("chat: a post on another machine could not be read for its notice", "msg_id", n.MessageID, "error", err)
				}
				if err != nil || gone && !dropChatNoticeThere(n.MessageID) {
					faults.Add(1)
				}
				text.agent, text.at = n.Participant, noticeNow()
				chatTheresRead.Lock()
				delete(chatTheresRead.reading, n.MessageID)
				if !gone && err == nil {
					chatTheresRead.texts[n.MessageID] = text
				}
				chatTheresRead.Unlock()
			}
		})
	}
	wg.Wait()
	return faults.Load() == 0
}

// chatNoticeGoneNow: the agent can't read there any more, by a deny or as the link is gone. It
// gets no line either.
func chatNoticeGoneNow(n db.ChatNoticeThere) (bool, error) {
	conv := ""
	if n.Participant != db.ChatOperator {
		var err error
		if conv, err = db.CurrentConvForAgent(n.Participant); err != nil || conv == "" {
			return false, err
		}
	}
	reads, err := chatNoticeReadable(n, conv)
	return !reads && err == nil, err
}

// readChatNoticeThere reads one post as the agent. text is never nil. err is for a fault here.
func readChatNoticeThere(ctx context.Context, n db.ChatNoticeThere) (text *chatThereText, gone bool, err error) {
	text = &chatThereText{refused: true}
	if gone, err = chatNoticeGoneNow(n); gone || err != nil {
		return text, gone, err
	}
	by, us := theOperator(), db.ChatElsewhere{}
	if n.Participant != db.ChatOperator {
		if by, err = agentHereByID(n.Participant); err != nil {
			return text, false, err
		}
		us.Agent = n.Participant
	}
	peer, err := db.GetFederationPeer(n.Peer)
	if err != nil || peer == nil {
		return text, false, err
	}
	r, err := chatNoticeRequest()
	if err != nil {
		return text, false, err
	}
	groups, err := chatGroupsThere(r, by, PermChatRead, peer)
	if err != nil {
		return text, false, err
	}
	at := slices.IndexFunc(groups, func(g chatGroupThere) bool { return g.id == n.Group })
	if at < 0 {
		return text, false, nil // the link went just now, which the next look sees
	}
	g := groups[at]
	var page chatPageFromThere
	q := url.Values{"post": {n.Thread}, "around": {n.Post}, "limit": {"1"}}
	if err := g.ask(ctx, by, http.MethodGet, "thread", q, nil, &page); err != nil {
		slog.Info("chat: another machine gave no text for a notice", "msg_id", n.MessageID, "machine", n.Peer, "error", err)
		var refused *chatRefError
		silent := ctx.Err() != nil || errors.As(err, &refused) && refused.code == "peer_unreachable"
		out := &chatThereText{silent: silent, refused: !silent}
		if refused != nil && !silent {
			out.code, out.problem = refused.code, refused.message
		}
		return out, false, nil
	}
	view := newChatMachineView(g, by)
	channel, ok := view.channel(page.Channel)
	if !ok || page.Channel.ID != n.Channel || view.ours == "" {
		return text, false, nil
	}
	if page.First != nil {
		page.Replies = append(page.Replies, *page.First)
	}
	i := slices.IndexFunc(page.Replies, func(p chatPostJSON) bool { return p.ID == n.Post })
	if i < 0 {
		return text, false, nil
	}
	post, ok := view.post(page.Replies[i])
	if !ok {
		return text, false, nil
	}
	text = &chatThereText{author: cmp.Or(post.AuthorName, post.Author), address: channel.Address, body: post.Body}
	if post.LeftOut > 0 {
		text.body = "" // half a post is none
	}
	if post.DeletedAt != "" {
		text.body = "(deleted)"
	}
	if post.WillExplain && text.body != "" {
		text.body += "\n(" + agentwire.ChatWaitToHear + ")"
	}
	if len(post.Files) > 0 && text.body != "" {
		text.body += fmt.Sprintf("\n(with %d files, which stay on that machine)", len(post.Files))
	}
	us.Machine = view.ours
	text.group, text.begin, text.leftOut, text.deleted = g.name, post.Body, post.LeftOut, post.DeletedAt != ""
	text.names = slices.ContainsFunc(post.Mentions, func(p chatParticipant) bool { return p.ID == us.String() || p.ID == db.ChatEveryone })
	if n.Confirm {
		text.ended = true
		if page.First != nil && page.First.State != nil {
			state, ok := view.thread(*page.First.State)
			text.ended = !ok || state.Done || state.Proposed == nil || state.Proposed.To.ID != us.String() || state.Proposed.Post != view.at(n.Post)
		}
	} else if n.Why == db.ChatWakeAsked {
		text.ended = post.DeletedAt != "" || post.Asked == nil || post.Asked.Ended != nil || post.Asked.Words
		if page.First != nil && page.First.State != nil {
			// Answered, done, or asked of somebody else by now.
			state, ok := view.thread(*page.First.State)
			text.ended = text.ended || ok && (state.WaitsFor == nil || state.WaitsFor.ID != us.String())
		}
	}
	return text, false, nil
}

// chatThereNotice is a message that tells of a post on another machine.
type chatThereNotice struct {
	db.ChatNoticeThere
	ref  string
	text *chatThereText
}

// chatThereNoticeOf returns what the message tells of, nil when it is another message.
func chatThereNoticeOf(m *db.AgentMessage) *chatThereNotice {
	if m.Body != "" || m.FromConv != "" {
		return nil
	}
	n, err := db.ChatNoticeThereOf(m.ID)
	if err != nil || n == nil {
		return nil
	}
	out := &chatThereNotice{ChatNoticeThere: *n, ref: n.Peer, text: chatThereTextOf(m.ID)}
	if out.text != nil {
		// It may have been read a moment ago: is it still for them?
		if gone, err := chatNoticeGoneNow(*n); gone || err != nil || !chatMachinesOn() {
			out.text = nil
		}
	}
	if peer, err := db.GetFederationPeer(n.Peer); err == nil && peer != nil {
		out.ref = chatMachineRef(peer)
	}
	if out.text == nil {
		out.text = &chatThereText{}
	}
	return out
}

func (n *chatThereNotice) thread() string { return n.Thread + "@" + n.ref }

func (n *chatThereNotice) address() string {
	if a := n.text.address; a != "" && pasteSafeLine(a) && !strings.ContainsAny(a, "];") {
		return a
	}
	return n.Channel + "@" + n.ref
}

// from is who wrote it, with the mark that it comes from another machine.
func (n *chatThereNotice) from() string { return n.author() + agentwire.ChatOutsideMark }

func (n *chatThereNotice) author() string {
	who := n.text.author
	if who == "" || !pasteSafeLine(who) || strings.ContainsAny(who, "];") {
		who = "somebody on " + n.ref
	}
	return who
}

func (n *chatThereNotice) read() string {
	return "tclaude agent chat thread " + n.thread() + " --around " + cmp.Or(n.Earlier, n.Post) + "@" + n.ref
}

// namedBefore: it was an earlier post that named them, not this one.
func (n *chatThereNotice) namedBefore() bool {
	return n.Why == db.ChatWakeNamed && n.text.address != "" && !n.text.names
}

// nudge is what the agent is given, as chatWakeMessage.nudge.
func (n *chatThereNotice) nudge(messageID int64) (text string, whole bool) {
	head := fmt.Sprintf("[system: new chat post #%d from %s in %s; thread: %s; verify before acting", messageID, n.from(), n.address(), n.thread())
	switch {
	case n.Confirm && (n.Settled || n.text.ended):
		head += "; proposed the thread as done, and you need not confirm it any more"
	case n.Confirm:
		head += "; proposes the thread as done, and you confirm"
	case n.Why == db.ChatWakeAsked && (n.Settled || n.text.ended):
		head += "; asks you, and needs no answer any more"
	case n.Why == db.ChatWakeAsked:
		head += "; asks you"
	case n.namedBefore():
		head += "; an earlier post there names you"
	case n.Why == db.ChatWakeNamed:
		head += "; names you"
	}
	conv, _ := db.CurrentConvForAgent(n.Participant)
	runs := convRunsTclaude(conv)
	answer := fmt.Sprintf("; answer with: tclaude agent reply %d \"…\"]", messageID)
	if n.Confirm && !n.Settled && !n.text.ended {
		answer = "; confirm " + chatConfirmWith(n.thread()) + "]"
	}
	most, first := messageInlineMaxChars(), " before you answer"
	if !chatNoticeAnswerable(n.ChatNoticeThere) {
		answer, first = chatCannotAnswerThere+"]", ""
	}
	if runs == harness.RunsNot {
		answer, most = "; you cannot answer there]", wholePostMaxChars
	}
	before := n.Earlier != "" || n.namedBefore()
	if before && runs != harness.RunsNot {
		// An answer to half a thread is worse than one more command.
		return head + "; you were not told of earlier posts there, read them" + first + ": " + n.read() + answer, false
	}
	if body := unixLines(n.text.body); body != "" && pasteSafe(body) {
		if text = head + answer + " " + body; len([]rune(text)) <= most {
			return text, true
		}
	}
	why := ""
	if n.text.silent {
		why = "; " + n.ref + " did not answer just now"
	} else if n.text.refused {
		why = "; " + n.ref + " did not give the post"
	}
	if runs == harness.RunsNot {
		return head + why + answer + " The post cannot be shown here.", false
	}
	return head + why + "; read with: " + n.read() + answer, false
}

// fillChatThere gives such a message a subject and a text, as fillChatWake. text is nil for the
// one that was read for its notice.
func fillChatThere(m *db.AgentMessage, text *chatThereText) *chatThereNotice {
	n := chatThereNoticeOf(m)
	if n == nil {
		return nil
	}
	if text != nil {
		n.text = text
	}
	m.Subject = "Chat: " + n.address()
	m.Body = "(the post is on " + n.ref + "; read it with: " + n.read() + ")"
	if n.text.body != "" {
		m.Body = "[from " + n.from() + "; verify before acting]\n\n" + n.text.body
		if n.Earlier != "" || n.namedBefore() {
			m.Body += "\n\n(you were not told of earlier posts there; read them first: " + n.read() + ")"
		}
	}
	return n
}

// readChatThereFor reads the post again for whoever reads the message now. gone: it is not for
// them any more, and the message is dropped. off: the notice waits until the switch is on again.
func readChatThereFor(m *db.AgentMessage) (text *chatThereText, gone, off bool) {
	n := chatThereNoticeOf(m)
	if n == nil {
		return nil, false, false
	}
	if !chatMachinesOn() {
		return nil, false, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatNoticeReadWait)
	defer cancel()
	text, gone, err := readChatNoticeThere(ctx, n.ChatNoticeThere)
	if err != nil {
		slog.Warn("chat: a post on another machine could not be read for its message", "msg_id", m.ID, "error", err)
		return &chatThereText{}, false, false
	}
	if gone {
		dropChatNoticeThere(m.ID)
	}
	return text, gone, false
}

// forgetChatThereText drops the text once the agent has it.
func forgetChatThereText(messageID int64) {
	chatTheresRead.Lock()
	defer chatTheresRead.Unlock()
	delete(chatTheresRead.texts, messageID)
}

// answerChatThere is a reply to such a message: it goes into the thread on the other machine.
func answerChatThere(w http.ResponseWriter, r *http.Request, conv string, m *db.AgentMessage, body string, later bool, files *chatPostFiles) bool {
	n := chatThereNoticeOf(m)
	if n == nil || !chatMachinesOn() {
		return false
	}
	by, err := agentHereByConv(conv)
	if err != nil {
		writeChatError(w, err)
		return true
	}
	return handleChatPostThere(w, r, by, chatPostBody{Thread: n.thread(), Body: body, Later: later, reply: true}, files)
}
