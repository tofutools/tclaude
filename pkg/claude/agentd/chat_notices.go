package agentd

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agent"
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
// channel: who takes part in the thread, and the agents whom they may message by a link back. nil
// while the chat is not used across machines, or when the channel is not open to one.
func chatNamesElsewhere(r *http.Request, by chatCaller, c *db.ChatChannel, root, text string) ([]chatRosterName, error) {
	if !by.here() || !chatMachinesOn() || c.Private || c.Kind == db.ChatDirect || c.GroupID == 0 {
		return nil, nil
	}
	out := []chatRosterName{}
	if !strings.Contains(text, "@") {
		return out, nil
	}
	add := func(id, name string) {
		e, _ := db.ParseChatElsewhere(id)
		who := chatParticipant{ID: id, Name: name}
		out = append(out, chatRosterName{who, chatFold(name)})
		if peer, err := db.GetFederationPeer(e.Machine); e.Agent != "" && err == nil && peer != nil {
			// As its address reads everywhere: the id, and the machine.
			out = append(out, chatRosterName{who, chatFold(e.Agent + "@" + chatMachineRef(peer))})
		}
	}
	if root != "" {
		in, err := chatElsewhereIn(c, root)
		if err != nil {
			return nil, err
		}
		for _, id := range in {
			add(id, chatParticipantName(id))
		}
	}
	links, err := db.ListFederationGroupLinks(c.GroupID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, l := range links {
		if !chatLinkOpens(l, l.Peer) || seen[l.Peer+" "+l.RemoteGroupID] {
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
		if cat == nil {
			continue
		}
		for _, g := range cat.Groups {
			if g.ID != l.RemoteGroupID {
				continue
			}
			for _, m := range fedAddressableMembers(g) {
				e := db.ChatElsewhere{Machine: l.Peer, Agent: m.Agent}
				if _, ok := db.ParseChatElsewhere(e.String()); ok && m.Agent != "" {
					add(e.String(), agent.ElsewhereName(e, m.Name))
				}
			}
		}
	}
	return out, nil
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
		if e, ok := db.ParseChatElsewhere(id); ok {
			if link, err := chatLinkIntoGroup(e, c.GroupID); err != nil {
				return nil, err
			} else if link != nil {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

// chatNoticesFor decides who on linked machines is told of a post, as chatWakes does for the
// agents here.
func chatNoticesFor(by chatCaller, c *db.ChatChannel, root string, named []chatParticipant, ask string) ([]db.ChatNotice, error) {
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
	add(ask, db.ChatWakeAsked)
	for _, p := range named {
		add(p.ID, db.ChatWakeNamed)
	}
	if root != "" {
		in, err := chatElsewhereIn(c, root)
		if err != nil {
			return nil, err
		}
		for _, id := range in {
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
	open, err := db.OpenChatNotices(chatNoticesPerPass)
	if err != nil {
		slog.Warn("chat: the notices for linked machines could not be read", "error", err)
		return
	}
	for _, n := range open {
		if err := queueChatNotice(n, now); err != nil {
			slog.Warn("chat: a notice for a linked machine could not be sent", "post", n.Post.ID, "to", n.Participant, "error", err)
		}
	}
}

func queueChatNotice(n db.ChatNotice, now time.Time) error {
	to, _ := db.ParseChatElsewhere(n.Participant)
	peer, err := db.GetFederationPeer(to.Machine)
	if err != nil {
		return err
	}
	expires := n.CreatedAt.Add(fedMailTTL)
	if peer == nil || !n.Asking && (n.Settled || !expires.After(now) || !chatNoticeCurrent(&n)) {
		return db.ChatNoticeOver(n.ID)
	}
	c, err := db.GetChatChannel(n.Post.ChannelID)
	if err != nil {
		return err
	}
	group, err := db.FederationGroupIdentity(c.GroupID)
	if err != nil {
		return err
	}
	if n.Asking {
		// Not delivered yet: then it is not sent any more. Whether it arrived is not known for
		// sure, so that it is settled there in any case.
		if row, err := db.GetFederationOutbox(n.EnvelopeID); err != nil {
			return err
		} else if row != nil && (row.State == db.FedOutboxQueued || row.State == db.FedOutboxSent) {
			if _, err := db.SettleFederationOutbox(row.EnvelopeID, db.FedOutboxExpired, "the question is settled"); err != nil {
				return err
			}
		}
		expires = now.Add(fedMailTTL)
	}
	// The same id each time, so that a stop between the two steps doesn't send it twice.
	id := homeMailID("chat_notice", n.Post.ID, n.Participant, fmt.Sprint(n.Asking))
	if row, err := db.GetFederationOutbox(id); err != nil {
		return err
	} else if row == nil {
		if _, err := queueFederatedEnvelope(fedOutgoing{envelopeID: id, peer: peer, kind: proto.KindChatNotice, toAgent: to.Agent, toLabel: chatParticipantName(n.Participant),
			subject: "chat notice", preview: n.Post.ID, ttl: expires.Sub(now),
			payload: proto.ChatNoticePayload{Group: group, Channel: c.ID, Thread: n.Post.Thread(), Post: n.Post.ID, Why: n.Why, Settled: n.Asking}}); err != nil {
			return err
		}
	}
	if n.Asking {
		return db.ChatNoticeOver(n.ID)
	}
	return db.ChatNoticeSent(n.ID, id)
}

// chatNoticeCurrent reports whether somebody is to be told of a post still: it is there, they can
// read it, and their machine takes the notice.
func chatNoticeCurrent(n *db.ChatNotice) bool {
	to, ok := db.ParseChatElsewhere(n.Participant)
	if !ok || !chatMachinesOn() || !n.Post.DeletedAt.IsZero() || !chatMachineTakesNotices(to.Machine) {
		return false
	}
	c, err := db.GetChatChannel(n.Post.ChannelID)
	if err != nil {
		return false
	}
	link, err := chatLinkOfElsewhere(n.Participant, c)
	return err == nil && link != nil
}

// chatNoticeRowCurrent is chatNoticeCurrent for an envelope that waits in the outbox. That a
// question is settled is told in any case.
func chatNoticeRowCurrent(row db.FederationOutboxRow) bool {
	n, err := db.ChatNoticeOfEnvelope(row.EnvelopeID)
	return err != nil || n == nil || chatNoticeCurrent(n)
}
