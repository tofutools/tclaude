package chat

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
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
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
func acceptChatNotice(peer *db.FederationPeer, env *proto.Envelope, allow func(peer string) bool, ack func(proto.AckPayload)) {
	refuse := func(code, reason string) {
		slog.Info("federation: refused a chat notice", "from", env.From.Instance, "to_agent", env.To.Agent, "code", code)
		ack(proto.AckPayload{Status: proto.AckRefused, Code: code, Reason: reason})
	}
	var in proto.ChatNoticePayload
	if err := env.DecodePayload(&in); err != nil || !db.IsChatPostID(in.Post) || !db.IsChatPostID(in.Thread) || !db.IsChatChannelID(in.Channel) ||
		in.Group == "" || len(in.Group) > 100 || !slices.Contains([]string{db.ChatWakeAsked, db.ChatWakeNamed, db.ChatWakeThread}, in.Why) ||
		in.Confirm && in.Why != db.ChatWakeAsked || env.ExpiresAt.IsZero() || env.ExpiresAt.After(time.Now().Add(core.FedMaxInboundTTL)) {
		refuse(core.FedCodeMalformed, "bad chat notice")
		return
	}
	n := db.ChatNoticeThere{Peer: peer.InstanceID, Group: in.Group, Channel: in.Channel, Thread: in.Thread, Post: in.Post, Participant: cmp.Or(env.To.Agent, db.ChatOperator),
		Why: in.Why, Confirm: in.Confirm, CreatedAt: time.Now()}
	if in.Settled {
		// Whoever got the question hears of its end, whatever is open to them by now.
		if err := db.SettleChatNoticeThere(n.Peer, n.Post, n.Participant); err != nil {
			refuse(core.FedCodeInternal, "could not store it")
			return
		}
		ack(proto.AckPayload{Status: proto.AckAccepted})
		return
	}
	if seen, _ := db.FederationEnvelopeSeen(peer.InstanceID, env.ID); seen {
		ack(proto.AckPayload{Status: proto.AckAccepted})
		return
	}
	if !allow(peer.InstanceID) {
		refuse(core.FedCodeRateLimited, "peer exceeded inbound mail rate")
		return
	}
	conv := ""
	if n.Participant != db.ChatOperator {
		if conv, _ = db.CurrentConvForAgent(n.Participant); conv == "" {
			refuse(core.FedCodeNotExported, "not for anybody here")
			return
		}
	}
	// One answer for all that is not let in: why is nothing for the other machine.
	let, err := chatNoticeLetIn(n, conv)
	if err == nil && let && n.Why == db.ChatWakeAsked {
		// Who can't answer there is not asked, so that whoever asks can turn to somebody else.
		let, err = chatNoticeOpen(n, conv, core.PermChatPost)
	}
	if err != nil {
		refuse(core.FedCodeInternal, "could not check it")
		return
	} else if !let {
		refuse(core.FedCodeNotExported, "not for anybody here")
		return
	}
	if waiting, err := db.CountChatNoticesThere(n); err != nil {
		refuse(core.FedCodeInternal, "could not store it")
		return
	} else if conv != "" && waiting >= chatNoticesThereMost {
		refuse("too_many_notices", "too many of its notices wait there")
		return
	}
	_, err = db.AddChatNoticeThere(n, conv, env.ID, env.ExpiresAt)
	if err != nil && !errors.Is(err, db.ErrFederationDuplicate) {
		slog.Error("federation: a chat notice could not be stored", "error", err)
		refuse(core.FedCodeInternal, "could not store it")
		return
	}
	if conv == "" && err == nil {
		chatPushes.addThere(n)
	}
	ack(proto.AckPayload{Status: proto.AckAccepted})
	if conv != "" {
		need.Mail.Deliver(conv)
	}
}

// chatNoticeRequest is what the permission checks take, as nobody asks here.
func chatNoticeRequest() (*http.Request, error) {
	return http.NewRequest(http.MethodGet, "http://tclaude/internal/chat-notice", nil)
}

// chatNoticeReadable reports whether somebody here may read the group's open channels there now.
func chatNoticeReadable(n db.ChatNoticeThere, conv string) (bool, error) {
	return chatNoticeOpen(n, conv, core.PermChatRead)
}

// chatNoticeOpen is chatNoticeReadable, or with PermChatPost whether they may post there.
func chatNoticeOpen(n db.ChatNoticeThere, conv, slug string) (bool, error) {
	r, err := chatNoticeRequest()
	if err != nil {
		return false, err
	}
	link, err := need.Machines.LinkTo(r, conv, slug, n.Peer, n.Group)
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
	link, err := need.Machines.LinkTo(r, conv, core.PermChatPost, n.Peer, n.Group)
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

const (
	// chatThereFresh is how old a text may be that an agent is given. An agent can be busy for long
	// after it was read.
	chatThereFresh = time.Minute
	// chatThereRetry is after a fault here.
	chatThereRetry = 30 * time.Second
)

func chatThereTextOf(messageID int64) *core.ChatThereText {
	core.ChatTheresRead.Lock()
	defer core.ChatTheresRead.Unlock()
	if text := core.ChatTheresRead.Texts[messageID]; text != nil && core.NoticeNow().Sub(text.At) < chatThereFresh {
		return text
	}
	return nil
}

// chatReadLater runs what waits for another machine. Tests run it at once.
var chatReadLater = core.GoBackground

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
		if !core.ChatMachinesOn() {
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
		if core.NudgeRetryDue(m, time.Now()) {
			due = append(due, *n)
		}
		return true
	})
	if len(due) == 0 || !mayGive() {
		return out
	}
	core.ChatTheresRead.Lock()
	due = slices.DeleteFunc(due, func(n db.ChatNoticeThere) bool { return core.ChatTheresRead.Reading[n.MessageID] })
	for _, n := range due {
		core.ChatTheresRead.Reading[n.MessageID] = true
	}
	core.ChatTheresRead.Unlock()
	if len(due) > 0 {
		chatReadLater(func() {
			if readChatNoticesThere(due) {
				need.Mail.Nudge(agentID)
			} else {
				core.NoticeAfter(chatThereRetry, func() { need.Mail.Nudge(agentID) })
			}
		})
	}
	return out
}

// chatNoticeMayGoTo reports whether the agent could be given a notice now, so that no post is read
// for one who can't. If it only has to wait, the queue is served again. The caller holds
// lockNotices.
func chatNoticeMayGoTo(agentID, conv string) bool {
	if !core.DeliverablePane(conv) {
		return false
	}
	sess := core.PickNudgeSession(conv)
	if sess == nil {
		return false
	}
	starting := core.HarnessStarting(sess, core.NoticeNow())
	anything, taken := need.Mail.NoticeWaits(conv, sess, core.NoticeNow())
	if starting || anything || taken {
		need.Mail.WakeLater(conv, "agent:"+agentID, core.NoticeGap(), starting)
		return false
	}
	return true
}

// forgetChatTheresBut drops the texts for messages that the agent is not to be given any more, and
// whatever is old.
func forgetChatTheresBut(agentID string, msgs []*db.AgentMessage) {
	core.ChatTheresRead.Lock()
	defer core.ChatTheresRead.Unlock()
	for id, text := range core.ChatTheresRead.Texts {
		if core.NoticeNow().Sub(text.At) >= chatThereFresh || text.Agent == agentID && !slices.ContainsFunc(msgs, func(m *db.AgentMessage) bool { return m.ID == id }) {
			delete(core.ChatTheresRead.Texts, id)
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
				text, gone, err := &core.ChatThereText{Silent: true}, false, error(nil)
				if silent {
					gone, err = chatNoticeGoneNow(n)
				} else {
					text, gone, err = readChatNoticeThere(ctx, n)
					silent = text.Silent
				}
				if err != nil {
					slog.Warn("chat: a post on another machine could not be read for its notice", "msg_id", n.MessageID, "error", err)
				}
				if err != nil || gone && !dropChatNoticeThere(n.MessageID) {
					faults.Add(1)
				}
				text.Agent, text.At = n.Participant, core.NoticeNow()
				core.ChatTheresRead.Lock()
				delete(core.ChatTheresRead.Reading, n.MessageID)
				if !gone && err == nil {
					core.ChatTheresRead.Texts[n.MessageID] = text
				}
				core.ChatTheresRead.Unlock()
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
func readChatNoticeThere(ctx context.Context, n db.ChatNoticeThere) (text *core.ChatThereText, gone bool, err error) {
	text = &core.ChatThereText{Refused: true}
	if gone, err = chatNoticeGoneNow(n); gone || err != nil {
		return text, gone, err
	}
	by, us := chatseam.TheOperator(), db.ChatElsewhere{}
	if n.Participant != db.ChatOperator {
		if by, err = chatseam.AgentHereByID(n.Participant); err != nil {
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
	groups, err := chatGroupsThere(r, by, core.PermChatRead, peer)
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
		out := &core.ChatThereText{Silent: silent, Refused: !silent}
		if refused != nil && !silent {
			out.Code, out.Problem = refused.code, refused.message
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
	text = &core.ChatThereText{Author: cmp.Or(post.AuthorName, post.Author), Address: channel.Address, Body: post.Body, Seq: post.Seq}
	if post.LeftOut > 0 {
		text.Body = "" // half a post is none
	}
	if post.DeletedAt != "" {
		text.Body = "(deleted)"
	}
	if post.WillExplain && text.Body != "" {
		text.Body += "\n(" + agentwire.ChatWaitToHear + ")"
	}
	if len(post.Files) > 0 && text.Body != "" {
		text.Body += fmt.Sprintf("\n(with %d files, which stay on that machine)", len(post.Files))
	}
	us.Machine = view.ours
	if to := post.InReplyTo; to != nil {
		text.InReplyTo = chatReplyThere(to, us.String())
	}
	text.Group, text.Begin, text.LeftOut, text.Deleted = g.name, post.Body, post.LeftOut, post.DeletedAt != ""
	text.Names = slices.ContainsFunc(post.Mentions, func(p chatParticipant) bool { return p.ID == us.String() || p.ID == db.ChatEveryone })
	if n.Confirm {
		text.Ended = true
		if page.First != nil && page.First.State != nil {
			state, ok := view.thread(*page.First.State)
			text.Ended = !ok || state.Done || state.Proposed == nil || state.Proposed.To.ID != us.String() || state.Proposed.Post != view.at(n.Post)
		}
	} else if n.Why == db.ChatWakeAsked {
		text.Ended = post.DeletedAt != "" || post.Asked == nil || post.Asked.Ended != nil || post.Asked.Words
		if page.First != nil && page.First.State != nil {
			// Answered, done, or asked of somebody else by now.
			state, ok := view.thread(*page.First.State)
			text.Ended = text.Ended || ok && (state.WaitsFor == nil || state.WaitsFor.ID != us.String())
		}
	}
	return text, false, nil
}

// chatThereNotice is a message that tells of a post on another machine.
type chatThereNotice struct {
	db.ChatNoticeThere
	ref  string
	text *core.ChatThereText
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
		if gone, err := chatNoticeGoneNow(*n); gone || err != nil || !core.ChatMachinesOn() {
			out.text = nil
		}
	}
	if peer, err := db.GetFederationPeer(n.Peer); err == nil && peer != nil {
		out.ref = core.ChatMachineRef(peer)
	}
	if out.text == nil {
		out.text = &core.ChatThereText{}
	}
	return out
}

func (n *chatThereNotice) thread() string { return n.Thread + "@" + n.ref }

func (n *chatThereNotice) address() string {
	if a := n.text.Address; a != "" && core.PasteSafeLine(a) && !strings.ContainsAny(a, "];") {
		return a
	}
	return n.Channel + "@" + n.ref
}

// from is who wrote it, with the mark that it comes from another machine.
func (n *chatThereNotice) from() string { return n.author() + agentwire.ChatOutsideMark }

func (n *chatThereNotice) author() string {
	who := n.text.Author
	if who == "" || !core.PasteSafeLine(who) || strings.ContainsAny(who, "];") {
		who = "somebody on " + n.ref
	}
	return who
}

func (n *chatThereNotice) read() string {
	return "tclaude agent chat thread " + n.thread() + " --around " + cmp.Or(n.Earlier, n.Post) + "@" + n.ref
}

// namedBefore: it was an earlier post that named them, not this one.
func (n *chatThereNotice) namedBefore() bool {
	return n.Why == db.ChatWakeNamed && n.text.Address != "" && !n.text.Names
}

// Seen is the number of the post, for whoever answers it, when that is all there is to know: 0
// without its whole text, or with earlier posts that they were not told of.
func (n *chatThereNotice) Seen() int64 {
	if n.text.Body == "" || n.Earlier != "" || n.namedBefore() {
		return 0
	}
	return n.text.Seq
}

// nudge is what the agent is given, as chatWakeMessage.nudge.
func (n *chatThereNotice) nudge(messageID int64) (text string, whole bool) {
	head := fmt.Sprintf("[system: new chat post #%d from %s in %s; thread: %s; verify before acting", messageID, n.from(), n.address(), n.thread())
	switch {
	case n.Confirm && (n.Settled || n.text.Ended):
		head += "; proposed the thread as done, and you need not confirm it any more"
	case n.Confirm:
		head += "; proposes the thread as done, and you confirm"
	case n.Why == db.ChatWakeAsked && (n.Settled || n.text.Ended):
		head += "; asks you, and needs no answer any more"
	case n.Why == db.ChatWakeAsked:
		head += "; asks you"
	case n.namedBefore():
		head += "; an earlier post there names you"
	case n.Why == db.ChatWakeNamed:
		head += "; names you"
	}
	if n.text.InReplyTo != "" {
		head += "; " + n.text.InReplyTo
	}
	conv, _ := db.CurrentConvForAgent(n.Participant)
	runs := need.Mail.RunsTclaude(conv)
	answer, plain := chatAnswerWith(messageID, 0)+"]", true
	if n.Confirm && !n.Settled && !n.text.Ended {
		answer, plain = "; confirm "+core.ChatConfirmWith(n.thread())+"]", false
	}
	most, first := core.MessageInlineMaxChars(), " before you answer"
	if !chatNoticeAnswerable(n.ChatNoticeThere) {
		answer, first, plain = chatCannotAnswerThere+"]", "", false
	}
	if runs == harness.RunsNot {
		answer, most, plain = "; you cannot answer there]", wholePostMaxChars, false
	}
	before := n.Earlier != "" || n.namedBefore()
	if before && runs != harness.RunsNot {
		// An answer to half a thread is worse than one more command.
		return head + "; you were not told of earlier posts there, read them" + first + ": " + n.read() + answer, false
	}
	if body := unixLines(n.text.Body); body != "" && core.PasteSafe(body) {
		if plain {
			answer = chatAnswerWith(messageID, n.Seen()) + "]"
		}
		if text = head + answer + " " + body; len([]rune(text)) <= most {
			return text, true
		}
	}
	why := ""
	if n.text.Silent {
		why = "; " + n.ref + " did not answer just now"
	} else if n.text.Refused {
		why = "; " + n.ref + " did not give the post"
	}
	if runs == harness.RunsNot {
		return head + why + answer + " The post cannot be shown here.", false
	}
	return head + why + "; read with: " + n.read() + answer, false
}

// fillChatThere gives such a message a subject and a text, as fillChatWake. text is nil for the
// one that was read for its notice.
func fillChatThere(m *db.AgentMessage, text *core.ChatThereText) *chatThereNotice {
	n := chatThereNoticeOf(m)
	if n == nil {
		return nil
	}
	if text != nil {
		n.text = text
	}
	m.Subject = "Chat: " + n.address()
	m.Body = "(the post is on " + n.ref + "; read it with: " + n.read() + ")"
	if n.text.Body != "" {
		m.Body = "[from " + n.from() + "; verify before acting]\n\n" + n.text.Body
		if n.text.InReplyTo != "" {
			m.Body = "[" + n.text.InReplyTo + "]\n" + m.Body
		}
		if n.Earlier != "" || n.namedBefore() {
			m.Body += "\n\n(you were not told of earlier posts there; read them first: " + n.read() + ")"
		}
	}
	return n
}

// readChatThereFor reads the post again for whoever reads the message now. gone: it is not for
// them any more, and the message is dropped. off: the notice waits until the switch is on again.
func readChatThereFor(m *db.AgentMessage) (text *core.ChatThereText, gone, off bool) {
	n := chatThereNoticeOf(m)
	if n == nil {
		return nil, false, false
	}
	if !core.ChatMachinesOn() {
		return nil, false, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatNoticeReadWait)
	defer cancel()
	text, gone, err := readChatNoticeThere(ctx, n.ChatNoticeThere)
	if err != nil {
		slog.Warn("chat: a post on another machine could not be read for its message", "msg_id", m.ID, "error", err)
		return &core.ChatThereText{}, false, false
	}
	if gone {
		dropChatNoticeThere(m.ID)
	}
	return text, gone, false
}

// answerChatThere is a reply to such a message: it goes into the thread on the other machine.
func answerChatThere(w http.ResponseWriter, r *http.Request, conv string, m *db.AgentMessage, a chatseam.Answer) bool {
	n := chatThereNoticeOf(m)
	if n == nil || !core.ChatMachinesOn() {
		return false
	}
	by, err := chatseam.AgentHereByConv(conv)
	if err != nil {
		writeChatError(w, err)
		return true
	}
	return handleChatPostThere(w, r, by, chatPostBody{Thread: n.thread(), ReplyTo: n.Post + "@" + n.ref, Only: !a.All, Body: a.Body, Later: a.Later, Crossed: a.Crossed, ReadUpTo: a.Seen, reply: true}, a.Files.(*chatPostFiles))
}
