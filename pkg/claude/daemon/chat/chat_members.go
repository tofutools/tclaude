package chat

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Private channels, guests and direct messages (docs/chat-reference.md).

// chatOther is the other participant of a direct channel that id is in, "" if
// it is not in it.
func chatOther(members []db.ChatMember, id string) string {
	other, in := "", false
	for _, m := range members {
		if m.Participant == id {
			in = true
		} else {
			other = m.Participant
		}
	}
	if !in {
		return ""
	}
	return other
}

// resolveChatDirect finds the caller's direct channel with whom ref names. One
// that nobody has written in yet is returned without an id.
func resolveChatDirect(by chatseam.Caller, ref string) (*db.ChatChannel, error) {
	name := strings.TrimSpace(strings.TrimPrefix(ref, "dm:"))
	if name == "" {
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "a direct message to whom? For example dm:operator or dm:<agent>"}
	}
	to := db.ChatOperator
	if strings.HasPrefix(name, "agt_") {
		// A conversation from before stays, also when the agent is deleted.
		if c, err := db.ChatDirectChannel(by.ID, name, false); !errors.Is(err, db.ErrChatChannelNotFound) && name != by.ID {
			return c, err
		}
	}
	if !need.Who.OperatorsName(name) {
		found, matches, err := agentwire.ResolveSelectorCached(name)
		if err != nil {
			e := &chatRefError{status: http.StatusNotFound, code: "not_found", message: err.Error()}
			if len(matches) > 0 {
				e.status, e.code = http.StatusConflict, "ambiguous"
			}
			return nil, e
		}
		if to, err = db.AgentIDForConv(found.ConvID); err != nil {
			return nil, err
		}
		if to == "" {
			return nil, &chatRefError{status: http.StatusNotFound, code: "not_found", message: name + " is not an agent"}
		}
	}
	if to == by.ID {
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "a direct message to yourself has no reader"}
	}
	c, err := db.ChatDirectChannel(by.ID, to, false)
	if errors.Is(err, db.ErrChatChannelNotFound) {
		return &db.ChatChannel{Kind: db.ChatDirect, Private: true, Name: to}, nil
	}
	return c, err
}

// chatDirectTo is whom the caller writes to in a direct channel, "" if they are
// not in it.
func chatDirectTo(by chatseam.Caller, c *db.ChatChannel) (string, error) {
	if c.ID == "" {
		return c.Name, nil
	}
	members, err := db.ListChatMembers(c.ID)
	return chatOther(members, by.ID), err
}

// chatMail is how a direct message reaches an agent: as a message in its
// mailbox, whose post it is.
type chatMail struct {
	agent, conv       string
	groupID, parentID int64
}

// requireChatMail gates a direct message to an agent by the rule for messages:
// whoever may message them may, and in a thread that they wrote in, anybody may
// answer, as with a reply. A deleted agent is written to by nobody.
func requireChatMail(w http.ResponseWriter, r *http.Request, by chatseam.Caller, to, thread string) (mail chatMail, ok bool) {
	mail.agent = to
	if mail.conv, ok = chatAgentConv(w, to); !ok {
		return mail, false
	}
	if p, err := db.GetAgentFederationPresence(to); err != nil {
		writeChatError(w, err)
		return mail, false
	} else if p != nil && p.State == "away" {
		writeChatError(w, db.ErrChatAgentAway)
		return mail, false
	}
	if thread != "" {
		answer, err := db.ChatThreadHasPostBy(thread, to)
		if err == nil {
			mail.parentID, mail.groupID, err = db.ChatMessageToAnswer(thread, by.ID)
		}
		if err != nil {
			writeChatError(w, err)
			return mail, false
		}
		if answer {
			return mail, true
		}
	}
	if !by.Operator() {
		mail.groupID, _, ok = need.Mail.Route(w, r, by.Conv, mail.conv)
	}
	return mail, ok
}

// requireChatDirect gates a direct message to the operator, and an edit of one
// to anybody: whoever may message the other may, and whoever was written to may
// answer. A deleted agent is written to by nobody.
func requireChatDirect(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel) bool {
	other := c.Name
	if c.ID != "" {
		members, err := db.ListChatMembers(c.ID)
		if err != nil {
			writeChatError(w, err)
			return false
		}
		other = chatOther(members, by.ID)
	}
	if other != db.ChatOperator {
		if _, ok := chatAgentConv(w, other); !ok {
			return false
		}
	}
	if by.Operator() {
		return true
	}
	if other == db.ChatOperator && need.Rights.Denied(r, by, core.PermHumanNotify, chatseam.About{}) {
		core.WriteError(w, http.StatusForbidden, "auth", "a deny of "+core.PermHumanNotify+" also covers direct messages to the operator")
		return false
	}
	if c.ID != "" {
		if answered, err := db.ChatHasPostBy(c.ID, other); err != nil {
			writeChatError(w, err)
			return false
		} else if answered {
			return true
		}
	}
	if other == db.ChatOperator {
		groups, err := chatOwnGroups(by)
		if err != nil {
			writeChatError(w, err)
			return false
		}
		for _, g := range groups {
			if !g.IsArchived() {
				return true
			}
		}
		_, ok := need.Rights.Require(w, r, core.PermHumanNotify, chatseam.About{})
		return ok
	}
	return chatMayMessage(w, r, by, other)
}

// chatMayMessage answers with a refusal unless today's rule for messages lets
// the caller write to the agent.
func chatMayMessage(w http.ResponseWriter, r *http.Request, by chatseam.Caller, agentID string) bool {
	conv, ok := chatAgentConv(w, agentID)
	if ok {
		_, _, ok = need.Mail.Route(w, r, by.Conv, conv)
	}
	return ok
}

// chatAgentConv is the agent's conversation now. It answers with a refusal if
// the agent is deleted.
func chatAgentConv(w http.ResponseWriter, agentID string) (string, bool) {
	conv, err := db.CurrentConvForAgent(agentID)
	if err != nil {
		writeChatError(w, err)
		return "", false
	}
	if conv == "" {
		core.WriteError(w, http.StatusNotFound, "not_found", "the agent "+agentID+" is gone")
		return "", false
	}
	return conv, true
}

// chatDirectName is what a direct channel is called for the caller: the other
// participant, or both for the operator looking on.
func chatDirectName(members []db.ChatMember, by chatseam.Caller, name func(id string) string) string {
	if other := chatOther(members, by.ID); other != "" {
		return name(other)
	}
	names := []string{}
	for _, m := range members {
		names = append(names, name(m.Participant))
	}
	return strings.Join(names, ", ")
}

// chatStoredIsIn is chatIsIn for a stored member.
func chatStoredIsIn(m db.ChatMember, c *db.ChatChannel) (bool, error) {
	if m.Guest || c.Kind == db.ChatDirect || m.Participant == db.ChatOperator {
		return true, nil
	}
	by, err := chatseam.AgentHereByID(m.Participant)
	if err != nil {
		return false, err
	}
	return chatInGroup(by, c.GroupID)
}

type chatMemberJSON struct {
	chatParticipant
	Online bool `json:"online"`
	// Invited: a stored member, and not only by being in the group.
	Invited bool `json:"invited"`
	// Steward: it is in as the Steward, for as long as it has the seat. Unless Invited too, it
	// is taken out as "steward".
	Steward bool `json:"steward,omitempty"`
	// Guest: from outside the group.
	Guest   bool   `json:"guest,omitempty"`
	AddedBy string `json:"added_by,omitempty"`
	// Owner: it owns the channel's group now.
	Owner bool `json:"owner,omitempty"`
	// Admin of the channel.
	Admin bool `json:"admin,omitempty"`
	// State is there with ?state=1, of those that the caller may see it of.
	State *chatMemberState `json:"state,omitempty"`
}

// handleChatMembers lists who can read a channel, the operator of the machine
// aside unless it is in a direct one. With ?state=1 also what they do.
func handleChatMembers(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if by.Operator() {
		if there, err := chatIsThere(by, r.URL.Query().Get("channel")); err != nil {
			writeChatError(w, err)
			return
		} else if there != nil {
			chatMembersThere(w, r, by, there)
			return
		}
	}
	c, err := resolveChatChannel(r, by, r.URL.Query().Get("channel"), false)
	if err != nil {
		writeChatError(w, err)
		return
	}
	stored, err := db.ListChatMembers(c.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	out, seen := []chatMemberJSON{}, map[string]bool{}
	stewardIn := false
	for _, m := range stored {
		if m.Participant == db.ChatSteward {
			stewardIn = true
			continue
		}
		if in, err := chatStoredIsIn(m, c); err != nil {
			writeChatError(w, err)
			return
		} else if !in {
			continue
		}
		seen[m.Participant] = true
		out = append(out, chatMemberJSON{chatParticipant: chatParticipant{ID: m.Participant, Name: core.ChatParticipantName(m.Participant)},
			Online: chatOnline(m.Participant), Invited: true, Guest: m.Guest && !c.Ungrouped, AddedBy: m.AddedBy})
	}
	if !c.Private {
		roster, err := chatRoster(c)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, p := range roster {
			if !seen[p.ID] && p.ID != db.ChatOperator && chatCanRead(p.ID, c) {
				out = append(out, chatMemberJSON{chatParticipant: p, Online: chatOnline(p.ID)})
			}
		}
	}
	if stewardIn {
		id, err := db.ChatStewardIn(c.ID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		at := slices.IndexFunc(out, func(m chatMemberJSON) bool { return m.ID == id })
		if at < 0 && id != "" {
			at, out = len(out), append(out, chatMemberJSON{chatParticipant: chatWho(id), Online: chatOnline(id)})
		}
		if at >= 0 {
			out[at].Steward = true
		}
	}
	if c.GroupID != 0 {
		owners, err := db.ListAgentGroupOwners(c.GroupID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for i := range out {
			out[i].Owner = slices.ContainsFunc(owners, func(o *db.AgentGroupOwner) bool { return o.AgentID == out[i].ID })
		}
	}
	admins, err := db.ChatAdmins(c.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	for i := range out {
		out[i].Admin = slices.Contains(admins[c.ID], out[i].ID)
	}
	pending, err := chatPending(c)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if r.URL.Query().Get("state") == "1" {
		if ok, err := addChatMemberStates(w, r, by, out); err != nil {
			writeChatError(w, err)
			return
		} else if !ok {
			return
		}
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"channel": chatChannelView(c, by), "members": out, "pending": pending, "steward": stewardIn})
}

// handleChatAddMember lets an agent into a private channel, or as a guest into an open one,
// at once and tells it so. For the operator it puts the channel in their list, which
// anybody who can post there may do.
func handleChatAddMember(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	c, id, post, guest, ok := chatLetIn(w, r, by)
	if !ok {
		return
	}
	if id == db.ChatOperator {
		if by.Operator() || requireChatPost(w, r, by, c) {
			chatSetOperatorIn(w, by, c, true)
		}
		return
	}
	if id == db.ChatSteward {
		if chatMayLetStewardIn(w, r, by, c) {
			chatSetSteward(w, by, c, true)
		}
		return
	}
	is, err := chatParticipantIsInItself(id, c)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if is {
		chatNameNow(post, id)
		writeChatMember(w, c, id, false)
		return
	}
	// Whoever was invited for a post is told of it also when somebody adds them.
	invited, err := db.ListChatInvitations(c.ID, id)
	if err != nil {
		writeChatError(w, err)
		return
	}
	for _, i := range invited {
		post = i.Posts + " " + post
	}
	changed, err := db.SetChatMember(c.ID, id, by.ID, true, guest)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if changed {
		chatTellIn(by, id, c)
	}
	chatNameNow(post, id)
	writeChatMember(w, c, id, changed)
}

// chatMayLetStewardIn gates letting the Steward in: that takes the right to add somebody and,
// for an agent, to message who has the seat.
func chatMayLetStewardIn(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel) bool {
	if !requireChatManage(w, r, by, c) {
		return false
	}
	if by.Operator() {
		return true
	}
	id, err := db.ActiveStewardAgent()
	if err != nil {
		writeChatError(w, err)
		return false
	}
	if id == "" {
		core.WriteError(w, http.StatusNotFound, "not_found", chatNoSteward)
		return false
	}
	return id == by.ID || chatMayMessage(w, r, by, id)
}

const chatNoSteward = "nobody is the Steward now"

// chatSetSteward lets the Steward in or out, whoever it is.
func chatSetSteward(w http.ResponseWriter, by chatseam.Caller, c *db.ChatChannel, in bool) {
	changed, err := chatStewardInOut(by, c, in)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatMember(w, c, db.ChatSteward, changed)
}

func chatStewardInOut(by chatseam.Caller, c *db.ChatChannel, in bool) (changed bool, err error) {
	id, err := db.ActiveStewardAgent()
	if err != nil {
		return false, err
	}
	was := false
	if in && id != "" {
		if was, err = chatParticipantIsIn(id, c); err != nil {
			return false, err
		}
	}
	if changed, err = db.SetChatMember(c.ID, db.ChatSteward, by.ID, in, true); err != nil {
		return false, err
	}
	if in && changed && id != "" && id != by.ID && !was {
		chatTell(id, "You are in "+chatAddress(c), chatIntro(by, "added the Steward to", c)+
			"\n\nYou are in it for as long as you are the Steward. Read it with `tclaude agent chat history "+c.ID+"`.")
	}
	return changed, nil
}

// chatTellIn tells an agent that it was added.
func chatTellIn(by chatseam.Caller, id string, c *db.ChatChannel) {
	chatTell(id, "You are in "+chatAddress(c), chatIntro(by, "added you to", c)+
		"\n\nRead it with `tclaude agent chat history "+c.ID+"`, leave with `tclaude agent chat channels remove "+c.ID+" me`.")
}

// chatLetIn reads whom the caller lets in or invites, and gates it: that takes being an
// admin of the channel or the right to manage it, and unless both are of the group also
// the right to message the agent. guest is whether the agent is from outside the group.
// One that is in already passes ungated, as do the operator and what the caller goes on
// to ask of them.
func chatLetIn(w http.ResponseWriter, r *http.Request, by chatseam.Caller) (c *db.ChatChannel, id, post string, guest, ok bool) {
	var body struct {
		Channel string `json:"channel"`
		Agent   string `json:"agent"`
		// Post named the agent, which is told of it once it is in.
		Post string `json:"post"`
	}
	if !readChatBody(w, r, &body) {
		return nil, "", "", false, false
	}
	c, id, ok = chatMemberTarget(w, r, by, body.Channel, body.Agent)
	if !ok || id == db.ChatOperator || id == db.ChatSteward {
		return c, id, "", false, ok
	}
	named, err := chatNamingPost(body.Post, c, id)
	if err != nil {
		writeChatError(w, err)
		return nil, "", "", false, false
	}
	if id == by.ID {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "you can read this channel already")
		return nil, "", "", false, false
	}
	conv, ok := chatAgentConv(w, id)
	if !ok {
		return nil, "", "", false, false
	}
	inGroup, err := chatInGroup(chatseam.AgentHere(conv, id), c.GroupID)
	if err != nil {
		writeChatError(w, err)
		return nil, "", "", false, false
	}
	if inGroup && !c.Private {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "every agent of the group is in an open channel already")
		return nil, "", "", false, false
	}
	if is, err := chatParticipantIsInItself(id, c); err != nil {
		writeChatError(w, err)
		return nil, "", "", false, false
	} else if is {
		// Before the gates, which can use up a permission. So only the author and the
		// operator have the post count.
		if named != nil && named.Author != by.ID && !by.Operator() {
			body.Post = ""
		}
		return c, id, body.Post, !inGroup, true
	}
	if !requireChatManage(w, r, by, c) {
		return nil, "", "", false, false
	}
	if !by.Operator() {
		together := false
		if inGroup {
			if together, err = chatInGroup(by, c.GroupID); err != nil {
				writeChatError(w, err)
				return nil, "", "", false, false
			}
		}
		if !together && !chatMayMessage(w, r, by, id) {
			return nil, "", "", false, false
		}
	}
	return c, id, body.Post, !inGroup, true
}

// handleChatRemoveMember takes a stored member out of a channel. Anybody can
// take out themselves.
func handleChatRemoveMember(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	c, id, ok := chatMemberTarget(w, r, by, r.URL.Query().Get("channel"), r.URL.Query().Get("agent"))
	if !ok {
		return
	}
	if id == db.ChatOperator {
		if !by.Operator() {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", "only the operator can take themselves out")
			return
		}
		chatSetOperatorIn(w, by, c, false)
		return
	}
	if id != by.ID && !requireChatManage(w, r, by, c) {
		return
	}
	if id == db.ChatSteward {
		chatSetSteward(w, by, c, false)
		return
	}
	if m, err := db.GetChatMember(c.ID, id); err != nil {
		writeChatError(w, err)
		return
	} else if m == nil {
		if is, err := chatIsInAsSteward(id, c); err != nil {
			writeChatError(w, err)
			return
		} else if is {
			core.WriteError(w, http.StatusConflict, "in_as_steward", core.ChatParticipantName(id)+" is in the channel as the Steward; an admin takes that out with: tclaude agent chat channels remove "+c.ID+" steward")
			return
		}
	}
	changed, err := db.SetChatMember(c.ID, id, by.ID, false, false)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatMember(w, c, id, changed)
}

// chatMemberTarget resolves the channel and the agent of a change of members.
func chatMemberTarget(w http.ResponseWriter, r *http.Request, by chatseam.Caller, channel, who string) (c *db.ChatChannel, id string, ok bool) {
	c, err := resolveChatChannel(r, by, channel, false)
	if err != nil {
		writeChatError(w, err)
		return nil, "", false
	}
	auditChat(r, c)
	who = strings.TrimPrefix(strings.TrimSpace(who), "@")
	defer func() {
		if ok {
			need.Audit.Detail(r, "agent="+id)
		}
	}()
	switch {
	case c.Kind == db.ChatDirect:
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a direct message stays between those it was started with; make a private channel for more")
		return nil, "", false
	case chatFold(who) == db.ChatOperator && !by.Operator():
		if !c.Private {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", "the operator is in an open channel unless they leave it")
			return nil, "", false
		}
		return c, db.ChatOperator, true
	case chatFold(who) == db.ChatSteward:
		// Reserved: an agent with that name has its id.
		return c, db.ChatSteward, true
	case chatFold(who) == "me" || by.Operator() && chatFold(who) == db.ChatOperator:
		return c, by.ID, true
	}
	found, _, err := agentwire.ResolveSelectorCached(who)
	if err == nil {
		id, err = db.AgentIDForConv(found.ConvID)
	}
	if err != nil || id == "" {
		// A deleted agent can still be taken out.
		if is, memberErr := db.ChatHasName(c.ID, who); memberErr == nil && is {
			return c, who, true
		}
		core.WriteError(w, http.StatusNotFound, "not_found", "no one agent is called "+who+"; its agent id works too")
		return nil, "", false
	}
	return c, id, true
}

// chatSetOperatorIn lets the operator in or out, for themselves or as whom an
// agent invites.
func chatSetOperatorIn(w http.ResponseWriter, by chatseam.Caller, c *db.ChatChannel, in bool) {
	changed, err := db.SetChatOperatorIn(c.ID, by.ID, in)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeChatMember(w, c, db.ChatOperator, changed)
}

func writeChatMember(w http.ResponseWriter, c *db.ChatChannel, id string, changed bool) {
	out := map[string]any{"channel_id": c.ID, "address": chatAddress(c), "member": chatWho(id), "changed": changed}
	if admins := chatAdminCount(c); admins != nil {
		out["admins"] = *admins
	}
	core.WriteJSON(w, http.StatusOK, out)
}
