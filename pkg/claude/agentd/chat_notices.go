package agentd

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Whoever on a linked machine is asked or named by a post here, or takes part in its thread, is
// told by their own machine. It gets a notice through the outbox, as mail does, with ids alone:
// the post stays here, and whoever it is for reads it here, with the rights that they have then.

// chatNoticesPerPass is how many notices one look at the outbox makes.
const chatNoticesPerPass = 50

// chatToldThere is what the sender learns of somebody on another machine whom a post is for.
type chatToldThere struct {
	chatParticipant
	Why string `json:"why"`
	// Untold says why they are not told of it.
	Untold string `json:"untold,omitempty"`
}

// chatNamesElsewhere are those on linked machines whom somebody here can ask or name in the
// channel: who takes part in the thread, and by a link back the agents whom they may message, and
// the operator there when it opens the channels as well. nil while the chat is off, or when the
// channel is not open to other machines.
func chatNamesElsewhere(r *http.Request, by chatCaller, c *db.ChatChannel, root, text string) ([]chatRosterName, error) {
	if !by.here() || !chatMachinesOn() || c.Private || c.Kind == db.ChatDirect || c.GroupID == 0 {
		return nil, nil
	}
	out := []chatRosterName{}
	if !strings.Contains(text, "@") {
		return out, nil
	}
	if root != "" {
		in, err := chatElsewhereIn(c, root)
		if err != nil {
			return nil, err
		}
		for _, id := range in {
			out = append(out, chatCalledElsewhere(id, chatParticipantName(id))...)
		}
	}
	links, err := db.ListFederationGroupLinks(c.GroupID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, l := range links {
		if !chatLinkOpens(l, l.Peer) {
			continue
		}
		op := db.ChatElsewhere{Machine: l.Peer}
		if into, err := chatLinkIntoGroup(op, c.GroupID); err != nil {
			return nil, err
		} else if into == nil {
			continue
		}
		// What reaches the operator there is a channel that they can open, so both sides have to.
		if back, err := chatLinkToMachine(r, by.Conv, PermChatPost, l.Peer, l.RemoteGroupID); err != nil {
			return nil, err
		} else if back != nil {
			out = append(out, chatCalledElsewhere(op.String(), agentwire.ElsewhereName(op, ""))...)
		}
		if l.Mode != db.LinkModeMembersToMembers {
			continue // see chatReachesThere
		}
		if seen[l.Peer+" "+l.RemoteGroupID] {
			continue
		}
		seen[l.Peer+" "+l.RemoteGroupID] = true
		if outboundGroupLink(r, by.Conv, l.Peer, l.RemoteGroupID) == nil {
			continue
		}
		cat, _, err := fedCatalogFor(l.Peer)
		if err != nil {
			return nil, err
		}
		// As for reading, which also asks whether the machine's agents are let in at all.
		opens, err := chatLinkIntoGroup(db.ChatElsewhere{Machine: l.Peer, Agent: "agt_any"}, c.GroupID)
		if err != nil {
			return nil, err
		}
		if cat == nil || opens == nil {
			continue
		}
		for _, g := range cat.Groups {
			if g.ID != l.RemoteGroupID {
				continue
			}
			for _, m := range fedAddressableMembers(g) {
				e := db.ChatElsewhere{Machine: l.Peer, Agent: m.Agent}
				if _, ok := db.ParseChatElsewhere(e.String()); ok && m.Agent != "" {
					out = append(out, chatCalledElsewhere(e.String(), agentwire.ElsewhereName(e, m.Name))...)
				}
			}
		}
	}
	return out, nil
}

// chatCalledElsewhere is somebody on another machine as a post can name them: by name, and an agent
// by its address too, which is its id and the machine.
func chatCalledElsewhere(id, name string) []chatRosterName {
	who := chatParticipant{ID: id, Name: name}
	out := []chatRosterName{{who, chatFold(name)}}
	e, _ := db.ParseChatElsewhere(id)
	if peer, err := db.GetFederationPeer(e.Machine); e.Agent != "" && err == nil && peer != nil {
		out = append(out, chatRosterName{who, chatFold(e.Agent + "@" + chatMachineRef(peer))})
	}
	return out
}

// chatElsewhereIn lists who takes part in the thread from linked machines to which the channel is
// still open.
func chatElsewhereIn(c *db.ChatChannel, root string) ([]string, error) {
	in, err := db.ChatThreadParticipants(root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range in {
		if reaches, err := chatReachesThere(id, c, root); err != nil {
			return nil, err
		} else if reaches {
			out = append(out, id)
		}
	}
	return out, nil
}

// chatReachesThere reports whether the thread is open to somebody on a linked machine. By a link
// for the owners there alone it is to those of its agents who wrote in it: no catalog says who the
// owners are, and their machine asks that before one of them writes.
func chatReachesThere(id string, c *db.ChatChannel, root string) (bool, error) {
	link, err := chatLinkOfElsewhere(id, c)
	if err != nil || link == nil {
		return false, err
	}
	e, _ := db.ParseChatElsewhere(id)
	if e.Agent == "" {
		return true, nil
	}
	links, err := db.ListFederationGroupLinks(c.GroupID)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(links, func(l db.FederationGroupLink) bool {
		return l.Mode == db.LinkModeMembersToMembers && chatLinkOpens(l, e.Machine)
	}) {
		return true, nil
	}
	return db.ChatWroteIn(root, id)
}

// chatNoticesFor decides who on linked machines is told of a post, as chatWakes does for the
// agents here.
func chatNoticesFor(by chatCaller, c *db.ChatChannel, root string, named []chatParticipant, ask, confirm string) ([]db.ChatNotice, error) {
	if !chatMachinesOn() || c.Private || c.Kind == db.ChatDirect || c.GroupID == 0 {
		return nil, nil
	}
	var out []db.ChatNotice
	add := func(id, why string) {
		if _, elsewhere := db.ParseChatElsewhere(id); elsewhere && id != by.ID &&
			!slices.ContainsFunc(out, func(n db.ChatNotice) bool { return n.Participant == id }) {
			out = append(out, db.ChatNotice{Participant: id, Why: why})
		}
	}
	add(cmp.Or(ask, confirm), db.ChatWakeAsked)
	if len(out) > 0 {
		out[0].Confirm = ask == ""
	}
	for _, p := range named {
		add(p.ID, db.ChatWakeNamed)
	}
	if len(out) > fedInboundMailPerMinute {
		return nil, &chatRefError{status: http.StatusConflict, code: "too_many_wakes",
			message: fmt.Sprintf("a post reaches %d on other machines at most, and this one names more; nothing is stored, name fewer", fedInboundMailPerMinute)}
	}
	if root != "" {
		in, err := chatElsewhereIn(c, root)
		if err != nil {
			return nil, err
		}
		for _, id := range in {
			if len(out) == fedInboundMailPerMinute {
				break // a thread that so many are in goes on
			}
			add(id, db.ChatWakeThread)
		}
	}
	return out, nil
}

// chatToldThereViews says of each whether their machine can be told.
func chatToldThereViews(notices []db.ChatNotice) []chatToldThere {
	var out []chatToldThere
	for _, n := range notices {
		e, _ := db.ParseChatElsewhere(n.Participant)
		view := chatToldThere{chatParticipant: chatParticipant{ID: n.Participant, Name: chatParticipantName(n.Participant)}, Why: n.Why}
		if n.Confirm {
			view.Why = db.ChatWakeProposed
		}
		if !chatMachineTakesNotices(e.Machine) {
			view.Untold = "that machine's tclaude can't tell them of posts here yet; they see it when they read the thread"
		}
		out = append(out, view)
	}
	return out
}

// chatNameInCatalog is what an agent's machine says that it is called, "" when it doesn't.
func chatNameInCatalog(e db.ChatElsewhere) string {
	cat, _, err := fedCatalogFor(e.Machine)
	if err != nil || cat == nil || e.Agent == "" {
		return ""
	}
	for _, g := range cat.Groups {
		for _, m := range fedAddressableMembers(g) {
			if m.Agent == e.Agent {
				return m.Name
			}
		}
	}
	return ""
}

func chatMachineTakesNotices(machine string) bool {
	cat, _, err := fedCatalogFor(machine)
	return err == nil && cat != nil && cat.ChatNotices
}

// flushChatNotices puts what linked machines are to be told of into the outbox.
func (rt *fedRuntime) flushChatNotices(now time.Time) {
	if !chatEnabled() {
		return
	}
	// One that can't go out now doesn't hold up those after it.
	after := int64(0)
	for {
		open, err := db.OpenChatNotices(after, chatNoticesPerPass)
		if err != nil {
			slog.Warn("chat: the notices for linked machines could not be read", "error", err)
			return
		}
		for _, n := range open {
			after = n.ID
			if err := queueChatNotice(n, now); err != nil {
				slog.Warn("chat: a notice for a linked machine could not be sent", "post", n.Post, "to", n.Participant, "error", err)
			}
		}
		if len(open) < chatNoticesPerPass {
			break
		}
	}
	if after == 0 {
		return
	}
	if err := db.ForgetChatNotices(now.Add(-2 * fedMailTTL)); err != nil {
		slog.Warn("chat: old notices could not be dropped", "error", err)
	}
}

func queueChatNotice(n db.ChatNotice, now time.Time) error {
	to, _ := db.ParseChatElsewhere(n.Participant)
	peer, err := db.GetFederationPeer(to.Machine)
	if err != nil {
		return err
	}
	ttl := n.CreatedAt.Add(fedMailTTL).Sub(now)
	if peer == nil || !n.Asking && (n.Settled || ttl <= 0) {
		return db.ChatNoticeOver(n.ID)
	}
	if !n.Asking {
		cat, _, err := fedCatalogFor(to.Machine)
		if err != nil || cat == nil {
			return err // it says later what it takes
		}
		if current, err := chatNoticeCurrent(&n); err != nil {
			return err
		} else if !current || !cat.ChatNotices || n.Confirm && !cat.ChatConfirms {
			return db.ChatNoticeOver(n.ID)
		}
	} else {
		// Not confirmed yet: then it is not sent any more.
		if row, err := db.GetFederationOutbox(n.EnvelopeID); err != nil {
			return err
		} else if row != nil && (row.State == db.FedOutboxQueued || row.State == db.FedOutboxSent) {
			if _, err := db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxExpired, "the question is settled"); err != nil {
				return err
			}
			if !n.Arrived {
				return db.ChatNoticeOver(n.ID) // nobody there knows of it
			}
		}
		ttl = fedMailTTL
	}
	if !n.Asking && n.Why != db.ChatWakeAsked {
		named, newer, err := db.ChatNoticesWaiting(n)
		if err != nil {
			return err
		}
		if newer {
			return db.ChatNoticeOver(n.ID)
		}
		if named {
			n.Why = db.ChatWakeNamed
		}
	}
	// The same id each time, so that a stop between the two steps doesn't send it twice.
	id := homeMailID("chat_notice", n.Post, n.Participant, fmt.Sprint(n.Asking))
	if row, err := db.GetFederationOutbox(id); err != nil {
		return err
	} else if row == nil {
		if _, err := queueFederatedEnvelope(fedOutgoing{envelopeID: id, peer: peer, kind: proto.KindChatNotice, toAgent: to.Agent, toLabel: chatParticipantName(n.Participant),
			subject: "chat notice", preview: n.Post, ttl: ttl,
			payload: proto.ChatNoticePayload{Group: n.Group, Channel: n.Channel, Thread: n.Thread, Post: n.Post, Why: n.Why, Confirm: n.Confirm, Settled: n.Asking}}); err != nil {
			return err
		}
	}
	if n.Asking {
		return db.ChatNoticeOver(n.ID)
	}
	return db.ChatNoticeSent(n, id)
}

// chatNoticeCurrent reports whether somebody is to be told of a post still: it is there, and they
// can read it.
func chatNoticeCurrent(n *db.ChatNotice) (bool, error) {
	p, err := db.GetChatPost(n.Post)
	if errors.Is(err, db.ErrChatPostNotFound) {
		return false, nil
	} else if err != nil || !p.DeletedAt.IsZero() {
		return false, err
	}
	c, err := db.GetChatChannel(p.ChannelID)
	if err != nil {
		return false, err
	}
	return chatReachesThere(n.Participant, c, n.Thread)
}

// chatNoticeRowCurrent is chatNoticeCurrent for an envelope that waits in the outbox. That a
// question is settled is told in any case.
func chatNoticeRowCurrent(row db.FederationOutboxRow) (bool, error) {
	n, err := db.ChatNoticeOfEnvelope(row.EnvelopeID)
	if err != nil || n == nil {
		return err == nil, err
	}
	if n.Confirm {
		// Their machine may have an older tclaude by now, which would take it for a question.
		e, _ := db.ParseChatElsewhere(n.Participant)
		if cat, _, err := fedCatalogFor(e.Machine); err != nil || cat != nil && !cat.ChatConfirms {
			return false, err
		}
	}
	if current, err := chatNoticeCurrent(n); err != nil || current {
		return current, err
	}
	if n.Why == db.ChatWakeAsked {
		return false, nil
	}
	return false, db.ChatNoticeGone(*n, time.Now())
}
