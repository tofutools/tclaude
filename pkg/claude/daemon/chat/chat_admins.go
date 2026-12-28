package chat

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Admins of a channel, invitations to one, and the limit on making them (docs/chat-reference.md).

// chatIsAdmin reports whether the caller is an admin of the channel with a say in it now:
// one that is in it, may post there and is not denied to change it.
func chatIsAdmin(r *http.Request, by chatseam.Caller, c *db.ChatChannel) (bool, error) {
	admins, err := db.ChatAdmins(c.ID)
	if err != nil || !slices.Contains(admins[c.ID], by.ID) ||
		need.Rights.Denied(r, by, core.PermChatChannelsManage, chatseam.In(c)) || need.Rights.Denied(r, by, core.PermChatPost, chatseam.In(c)) {
		return false, err
	}
	return chatHoldsItself(r, by, core.PermChatPost, c)
}

// chatMayManage is requireChatManage for a participant who is not calling. It uses up
// nothing.
func chatMayManage(id string, c *db.ChatChannel) (bool, error) {
	if id == db.ChatOperator {
		return true, nil
	}
	by, err := chatseam.AgentHereByID(id)
	if err != nil || !by.Agent() {
		return false, err
	}
	r := need.Who.AskAs(by.Conv)
	if reads, err := chatReads(r, by, c); err != nil || !reads {
		return false, err
	}
	if is, err := chatIsAdmin(r, by, c); err != nil || is {
		return is, err
	}
	if c.Private && !need.Rights.GrantNames(r, by, core.PermChatChannelsManage, c) {
		if is, err := chatIsIn(by, c); err != nil || !is {
			return false, err
		}
	}
	return need.Rights.Allows(r, by.Conv, core.PermChatChannelsManage, chatseam.In(c)), nil
}

// chatParticipantIsIn reports whether an agent is in the channel, stored, by its group or as
// the Steward.
func chatParticipantIsIn(id string, c *db.ChatChannel) (bool, error) {
	if is, err := chatParticipantIsInItself(id, c); err != nil || is {
		return is, err
	}
	return chatIsInAsSteward(id, c)
}

// chatParticipantIsInItself is chatParticipantIsIn, but not as the Steward: whoever is in only
// as that can be added, and then stays when the seat goes to another.
func chatParticipantIsInItself(id string, c *db.ChatChannel) (bool, error) {
	by, err := chatseam.AgentHereByID(id)
	if err != nil || !by.Agent() {
		return false, err
	}
	if is, err := chatIsInItself(by, c); err != nil || is || c.Private {
		return is, err
	}
	return chatInGroup(by, c.GroupID)
}

// handleChatAdminAdd makes an agent in the channel an admin of it.
func handleChatAdminAdd(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		Channel string `json:"channel"`
		Agent   string `json:"agent"`
	}
	if readChatBody(w, r, &body) {
		chatSetAdmin(w, r, by, body.Channel, body.Agent, true)
	}
}

func handleChatAdminRemove(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	chatSetAdmin(w, r, by, r.URL.Query().Get("channel"), r.URL.Query().Get("agent"), false)
}

func chatSetAdmin(w http.ResponseWriter, r *http.Request, by chatseam.Caller, channel, who string, admin bool) {
	c, id, ok := chatMemberTarget(w, r, by, channel, who)
	if !ok {
		return
	}
	switch {
	case c.Kind != db.ChatTopic:
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a group's main channel has no admins: its owners manage it")
		return
	case id == db.ChatOperator:
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "the operator can do everything already")
		return
	case id == db.ChatSteward:
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "the Steward is a role; an admin is an agent that is in the channel itself")
		return
	case (admin || id != by.ID) && !requireChatManage(w, r, by, c):
		return
	}
	if admin {
		if in, err := chatParticipantIsInItself(id, c); err != nil {
			writeChatError(w, err)
			return
		} else if !in {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", core.ChatParticipantName(id)+" is not in the channel; add them first")
			return
		}
	}
	changed, err := db.SetChatAdmin(c.ID, id, by.ID, admin)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatMember(w, c, id, changed)
}

// chatAdminCount is how many admins the channel has, nil if it can have none.
func chatAdminCount(c *db.ChatChannel) *int {
	if c.Kind != db.ChatTopic {
		return nil
	}
	admins, err := db.ChatAdmins(c.ID)
	if err != nil {
		return nil
	}
	return new(len(admins[c.ID]))
}

// chatInvitationVoid says why an invitation holds no longer, "" if it does. That is asked
// when it is shown and when it is answered, as all of this can change meanwhile.
func chatInvitationVoid(i db.ChatInvitation, c *db.ChatChannel) (string, error) {
	if c.ReadOnly() {
		return "the channel is archived", nil
	}
	by, err := chatseam.AgentHereByID(i.Participant)
	if err != nil {
		return "", err
	}
	if !by.Agent() {
		return "the agent is gone", nil
	}
	if need.Rights.Denied(need.Who.AskAs(by.Conv), by, core.PermChatRead, chatseam.In(c)) {
		return "a deny of " + core.PermChatRead + " covers the channel", nil
	}
	in, err := chatInGroup(by, c.GroupID)
	if err != nil {
		return "", err
	}
	if !i.Guest && !in {
		return "it was for a member of the group", nil
	}
	if may, err := chatMayManage(i.InvitedBy, c); err != nil {
		return "", err
	} else if !may {
		return "whoever sent it may not invite any more", nil
	}
	if may, err := chatMayAsk(i.InvitedBy, by.Conv, in, c); err != nil {
		return "", err
	} else if !may {
		return "whoever sent it may not message the agent any more", nil
	}
	return "", nil
}

// chatMayAsk reports whether an inviter who is not calling may message the agent, which
// takes nothing when both are of the channel's group. It uses up nothing.
func chatMayAsk(inviter, conv string, inGroup bool, c *db.ChatChannel) (bool, error) {
	if inviter == db.ChatOperator {
		return true, nil
	}
	by, err := chatseam.AgentHereByID(inviter)
	if err != nil || !by.Agent() {
		return false, err
	}
	from := by.Conv
	if inGroup {
		if together, err := chatInGroup(by, c.GroupID); err != nil || together {
			return together, err
		}
	}
	if via, _, err := db.CanSenderReachTarget(from, conv); err != nil {
		return false, err
	} else if via != nil {
		return !via.IsArchived(), nil
	}
	return need.Rights.Unscoped(need.Who.AskAs(from), from, core.PermMessageDirect) == core.PermAllow, nil
}

// chatPending lists who is invited to the channel and has not answered.
func chatPending(c *db.ChatChannel) ([]chatPendingJSON, error) {
	out := []chatPendingJSON{}
	if c.Kind == db.ChatDirect {
		return out, nil
	}
	invitations, err := db.ListChatInvitations(c.ID, "")
	if err != nil {
		return nil, err
	}
	for _, i := range invitations {
		if in, err := chatParticipantIsInItself(i.Participant, c); err != nil {
			return nil, err
		} else if in {
			continue
		}
		if void, err := chatInvitationVoid(i, c); err != nil {
			return nil, err
		} else if void == "" {
			out = append(out, chatPendingJSON{chatParticipant: chatWho(i.Participant), InvitedBy: chatWho(i.InvitedBy), InvitedAt: core.Rfc3339(i.InvitedAt)})
		}
	}
	return out, nil
}

func chatWho(id string) chatParticipant {
	return chatParticipant{ID: id, Name: core.ChatParticipantName(id)}
}

type chatPendingJSON struct {
	chatParticipant
	InvitedBy chatParticipant `json:"invited_by"`
	InvitedAt string          `json:"invited_at"`
}

// chatInvitationJSON is an invitation as whom it is for sees it, who learns no more of a
// private channel.
type chatInvitationJSON struct {
	ChannelID string          `json:"channel_id"`
	Name      string          `json:"name"`
	Group     string          `json:"group"`
	NoGroup   bool            `json:"no_group,omitempty"`
	Descr     string          `json:"description,omitempty"`
	Private   bool            `json:"private"`
	InvitedBy chatParticipant `json:"invited_by"`
	InvitedAt string          `json:"invited_at"`
}

// handleChatInvitations lists the caller's own invitations.
func handleChatInvitations(w http.ResponseWriter, _ *http.Request, by chatseam.Caller) {
	own, err := chatInvitationsOf(by)
	if err != nil {
		writeChatError(w, err)
		return
	}
	out := []chatInvitationJSON{}
	for _, i := range own {
		if i.void == "" {
			out = append(out, chatInvitationJSON{ChannelID: i.c.ID, Name: i.c.Name, Group: i.c.GroupName, NoGroup: i.c.Ungrouped, Descr: i.c.Descr, Private: i.c.Private,
				InvitedBy: chatWho(i.InvitedBy), InvitedAt: core.Rfc3339(i.InvitedAt)})
		}
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"invitations": out})
}

type chatOwnInvitation struct {
	db.ChatInvitation
	c    *db.ChatChannel
	void string
}

func chatInvitationsOf(by chatseam.Caller) ([]chatOwnInvitation, error) {
	stored, err := db.ListChatInvitations("", by.ID)
	if err != nil {
		return nil, err
	}
	out := []chatOwnInvitation{}
	for _, i := range stored {
		c, err := db.GetChatChannel(i.ChannelID)
		if err != nil {
			return nil, err
		}
		void, err := chatInvitationVoid(i, c)
		if err != nil {
			return nil, err
		}
		out = append(out, chatOwnInvitation{i, c, void})
	}
	return out, nil
}

// handleChatInvitationAnswer lets the caller into a channel that it is invited to, or
// declines.
func handleChatInvitationAnswer(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		Channel string `json:"channel"`
		Join    *bool  `json:"join"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if body.Join == nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send join, true or false")
		return
	}
	own, err := chatInvitationsOf(by)
	if err != nil {
		writeChatError(w, err)
		return
	}
	// By what the invitation shows: the caller cannot read the channel.
	ref := chatFold(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(body.Channel), "ch:"), "#"))
	fits := slices.DeleteFunc(own, func(i chatOwnInvitation) bool {
		return ref != i.c.ID && ref != chatFold(i.c.Name) && ref != chatFold(i.c.GroupName+"/"+i.c.Name) &&
			(i.c.Kind != db.ChatMain || ref != chatFold(i.c.GroupName+"/"+db.ChatMainName))
	})
	if len(fits) > 1 {
		fits = slices.DeleteFunc(fits, func(i chatOwnInvitation) bool { return i.void != "" })
	}
	switch {
	case len(fits) == 0:
		core.WriteError(w, http.StatusNotFound, "not_found", "no invitation to "+body.Channel+"; `tclaude agent chat channels invitations` lists yours")
		return
	case len(fits) > 1:
		ids := []string{}
		for _, i := range fits {
			ids = append(ids, i.c.ID)
		}
		core.WriteError(w, http.StatusConflict, "ambiguous", body.Channel+" fits several invitations; use one of: "+strings.Join(ids, ", "))
		return
	}
	i := fits[0]
	auditChat(r, i.c)
	if !*body.Join {
		changed, err := db.RemoveChatInvitation(i.c.ID, by.ID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		if i.void != "" {
			// What it is called by now is not theirs to know.
			core.WriteJSON(w, http.StatusOK, map[string]any{"channel_id": i.c.ID, "address": i.c.ID, "agent": chatWho(by.ID), "changed": changed})
			return
		}
		writeChatInvited(w, i.c, by.ID, changed)
		return
	}
	if i.void != "" {
		core.WriteError(w, http.StatusConflict, "invitation_void", "the invitation holds no longer: "+i.void)
		return
	}
	in, err := chatInGroup(by, i.c.GroupID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if in && !i.c.Private {
		// Joined the group meanwhile, and is in the channel by that.
		changed, err := db.RemoveChatInvitation(i.c.ID, by.ID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		chatNameNow(i.Posts, by.ID)
		writeChatMember(w, i.c, by.ID, changed)
		return
	}
	// Never a guest by an invitation for one of the group, who may have left it just now:
	// such a member is in the channel only while in the group.
	i.Guest = i.Guest && !in
	changed, err := db.AcceptChatInvitation(i.ChatInvitation)
	if err != nil {
		writeChatError(w, err)
		return
	}
	chatNameNow(i.Posts, by.ID)
	writeChatMember(w, i.c, by.ID, changed)
}

// handleChatInvitationAdd asks an agent into a channel. It is in once it says yes.
func handleChatInvitationAdd(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	c, id, post, guest, ok := chatLetIn(w, r, by)
	if !ok {
		return
	}
	if id == db.ChatOperator {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "the operator needs no invitation; add them")
		return
	}
	if id == db.ChatSteward {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "the Steward is a role, which cannot answer an invitation; add it, or invite the agent by its name")
		return
	}
	if is, err := chatParticipantIsInItself(id, c); err != nil {
		writeChatError(w, err)
		return
	} else if is {
		chatNameNow(post, id)
		writeChatInvited(w, c, id, false)
		return
	}
	if stored, err := db.ListChatInvitations(c.ID, id); err != nil {
		writeChatError(w, err)
		return
	} else if len(stored) > 0 {
		if void, err := chatInvitationVoid(stored[0], c); err != nil {
			writeChatError(w, err)
			return
		} else if void == "" {
			if post != "" {
				if err := db.AddChatInvitationPost(c.ID, id, post); err != nil {
					writeChatError(w, err)
					return
				}
			}
			writeChatInvited(w, c, id, false)
			return
		}
	}
	i := db.ChatInvitation{ChannelID: c.ID, Participant: id, InvitedBy: by.ID, Guest: guest, Posts: post}
	if void, err := chatInvitationVoid(i, c); err != nil {
		writeChatError(w, err)
		return
	} else if void != "" {
		// Also when a human allowed only this one call: nobody could answer it later.
		core.WriteError(w, http.StatusConflict, "invitation_void", "such an invitation would not hold: "+void)
		return
	}
	if err := db.AddChatInvitation(i); err != nil {
		writeChatError(w, err)
		return
	}
	chatTell(id, "Invited to "+chatAddress(c), chatIntro(by, "invites you to", c)+
		"\n\nJoin with `tclaude agent chat channels join "+c.ID+"`, or `tclaude agent chat channels decline "+c.ID+"`. You are in it only once you join.")
	writeChatInvited(w, c, id, true)
}

// handleChatInvitationCancel takes an invitation back.
func handleChatInvitationCancel(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	c, id, ok := chatMemberTarget(w, r, by, r.URL.Query().Get("channel"), r.URL.Query().Get("agent"))
	if !ok || !requireChatManage(w, r, by, c) {
		return
	}
	changed, err := db.RemoveChatInvitation(c.ID, id)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatInvited(w, c, id, changed)
}

func writeChatInvited(w http.ResponseWriter, c *db.ChatChannel, id string, changed bool) {
	core.WriteJSON(w, http.StatusOK, map[string]any{"channel_id": c.ID, "address": chatAddress(c), "agent": chatWho(id), "changed": changed})
}

// chatIntro says who did what with a channel, and what it is for.
func chatIntro(by chatseam.Caller, did string, c *db.ChatChannel) string {
	kind := "channel"
	if c.Private {
		kind = "private channel"
	}
	out := fmt.Sprintf("%s %s the %s %s.", core.ChatParticipantName(by.ID), did, kind, chatAddress(c))
	if descr := strings.Join(strings.Fields(c.Descr), " "); descr != "" {
		out += "\nIt is for: " + descr
	}
	return out
}

// chatTell sends an agent a message from tclaude. What it is about is done by then, so
// that a full mailbox only leaves the agent untold.
func chatTell(id, subject, body string) {
	conv, err := db.CurrentConvForAgent(id)
	if err == nil && conv != "" {
		_, _, err = need.Mail.Queue(&db.AgentMessage{ToConv: conv, ToRecipients: []string{conv}, Subject: "[chat] " + subject, Body: body})
	}
	if err != nil {
		slog.Warn("chat: could not tell an agent of a channel", "agent", id, "error", err)
	}
}

// writeChatOwnLimit refuses a channel with those that the caller has made. slug is the
// permission to make it.
func writeChatOwnLimit(w http.ResponseWriter, r *http.Request, by chatseam.Caller, slug string, e *db.ChatOwnLimitError) {
	type channel struct {
		ID      string `json:"id"`
		Address string `json:"address"`
	}
	channels, addresses := []channel{}, []string{}
	for _, c := range e.Channels {
		at := channel{ID: c.ID, Address: chatAddress(c)}
		if reads, err := chatReads(r, by, c); err != nil || !reads {
			at.Address = c.ID // what it is called now is not theirs to know
		}
		channels, addresses = append(channels, at), append(addresses, at.Address)
	}
	message := e.Error()
	if e.Limit > 0 {
		message += ": " + strings.Join(addresses, ", ") + ". Archive one that is done with, or ask the operator for a grant of " +
			slug + " with a higher --limit"
	} else if slug == core.PermChatChannelsCreateUngrouped {
		message = "making a channel in no group takes a grant of " + slug + " with a --limit here"
	}
	core.WriteJSON(w, http.StatusConflict, map[string]any{"error": message, "code": "chat_own_limit", "limit": e.Limit, "channels": channels})
}
