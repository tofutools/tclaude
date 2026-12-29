package chat

import (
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

// Who may do what in the chat (docs/chat-reference.md). The operator may read and post
// everywhere on this machine. For an agent:
//
//   - Membership or ownership of a group confers chat.read, chat.post and
//     chat.channels.create in it, asked at every request.
//   - A grant without a scope or with group= reaches open channels only. A
//     private one takes a stored member, or a grant whose channel= names it.
//   - A stored member of an open channel is a guest: it reads and posts there.
//   - A direct message is for its two participants, whatever the grants. Who
//     may write to whom is the rule of `tclaude agent message`.
//   - An explicit deny of chat.read or chat.post wins over all of these.
//   - An archived group's channels can still be read by its members and
//     owners, though the group confers nothing else then.
//
// Somebody on a linked machine has what a link gives (chat_machines.go), and its operator what
// waits for the operator here (peer_human_chat.go). Whose a request is says chatCallerOf.

// chatRoute gates a chat route: the feature is on, and the caller is this
// machine's operator or one of its live agents.
func chatRoute(fn func(http.ResponseWriter, *http.Request, chatseam.Caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cfg, _ := config.Load(); !cfg.ChatEnabled() {
			core.WriteError(w, http.StatusNotFound, "feature_disabled",
				"the chat is off; the operator turns it on in the dashboard under Config → Chat (features.chat)")
			return
		}
		by, err := need.Who.CallerOf(r)
		if err != nil {
			core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if !by.Here() {
			refuseChatCaller(w, r, by, core.PermChatRead)
			return
		}
		fn(w, r, by)
	}
}

// refuseChatCaller answers a request that is not of this machine, or of which nobody knows whose
// it is.
func refuseChatCaller(w http.ResponseWriter, r *http.Request, by chatseam.Caller, slug string) {
	slog.Warn("chat: refused a caller", "route", r.Method+" "+r.URL.Path, "caller", by.Kind(), "id", by.ID,
		"process", need.Who.Process(r), "module", "agentd")
	if !by.Nobody() {
		core.WriteError(w, http.StatusForbidden, "chat_local", "the chat cannot be reached from another machine")
		return
	}
	if conv := need.Who.AgentConv(r); conv != "" {
		core.WriteError(w, http.StatusForbidden, "auth", "tclaude knows this conversation, but it is no agent of any group yet; the operator adds it to one in the dashboard, or with `tclaude agent groups add <group> "+conv+"`")
		return
	}
	// The shared gate has the right refusal for everybody else.
	if _, ok := need.Rights.Require(w, r, slug, chatseam.About{}); ok {
		core.WriteError(w, http.StatusForbidden, "auth", "tclaude cannot tell who is calling, so it does nothing. An agent has to be started by tclaude; the operator uses the dashboard, or a terminal with the operator token")
	}
}

// chatInGroup reports whether the agent is a member or an owner of the
// group, archived or not.
func chatInGroup(by chatseam.Caller, groupID int64) (bool, error) {
	if groupID == 0 || !by.Agent() {
		return false, nil
	}
	if m, err := db.FindMemberInGroup(groupID, by.Conv); err != nil || m != nil {
		return m != nil, err
	}
	return db.IsAgentGroupOwner(groupID, by.Conv)
}

// chatIsIn reports whether the participant is in the channel by being stored
// there: as a guest, in a direct message, or invited as one of the group for as
// long as it is in the group, or as the Steward for as long as it has the seat.
func chatIsIn(by chatseam.Caller, c *db.ChatChannel) (bool, error) {
	if is, err := chatIsInItself(by, c); err != nil || is {
		return is, err
	}
	return chatIsInAsSteward(by.ID, c)
}

// chatIsInItself is chatIsIn, but not as the Steward.
func chatIsInItself(by chatseam.Caller, c *db.ChatChannel) (bool, error) {
	if !by.Here() {
		return false, nil
	}
	m, err := db.GetChatMember(c.ID, by.ID)
	if err != nil || m == nil {
		return false, err
	}
	if m.Guest || c.Kind == db.ChatDirect || by.Operator() {
		return true, nil
	}
	return chatInGroup(by, c.GroupID)
}

// chatIsInAsSteward reports whether the agent has the Steward's seat and the Steward is in
// the channel. It can be in it as itself too.
func chatIsInAsSteward(id string, c *db.ChatChannel) (bool, error) {
	if id == db.ChatOperator || c.Kind == db.ChatDirect {
		return false, nil
	}
	steward, err := db.ChatStewardIn(c.ID)
	return steward == id && err == nil, err
}

// chatHolds reports whether the caller holds slug in the channel, a deny of
// it aside: itself, or by a link.
func chatHolds(r *http.Request, by chatseam.Caller, slug string, c *db.ChatChannel) (bool, error) {
	if !by.Here() {
		if slug != core.PermChatRead && slug != core.PermChatPost {
			return false, nil // a link gives those two and nothing else
		}
		link, err := chatLinkFromMachine(by, c)
		return link != nil, err
	}
	if ok, err := chatHoldsItself(r, by, slug, c); err != nil || ok {
		return ok, err
	}
	via, err := chatLinkVia(by, c)
	return via != nil, err
}

// chatLinkVia is the group of the agent's from which a link lets it use the channel, nil for
// none. A link that opens channels covers the open channels of an active group on this machine and nothing else.
// It is looked up each time, so that what it gave ends with it.
func chatLinkVia(by chatseam.Caller, c *db.ChatChannel) (*db.AgentGroup, error) {
	if !by.Agent() || c.ID == "" || c.Private || c.Kind == db.ChatDirect || c.GroupID == 0 || c.GroupArchived || c.GroupDeleted() {
		return nil, nil
	}
	return db.GroupLinkedInto(by.Conv, c.GroupID)
}

// chatOnlyByLink is chatLinkVia for an agent that can read the channel in no other way: it is
// not in it, and so is told only of what is for it.
func chatOnlyByLink(r *http.Request, by chatseam.Caller, c *db.ChatChannel) (*db.AgentGroup, error) {
	via, err := chatLinkVia(by, c)
	if err != nil || via == nil {
		return nil, err
	}
	for _, slug := range []string{core.PermChatRead, core.PermChatPost} {
		if itself, err := chatHoldsItself(r, by, slug, c); err != nil || itself {
			return nil, err
		}
	}
	return via, nil
}

// chatNotOnlyByLink leaves out the channels that the agent reads only by a link.
func chatNotOnlyByLink(r *http.Request, by chatseam.Caller, channels []*db.ChatChannel) (out []*db.ChatChannel, err error) {
	for _, c := range channels {
		if via, err := chatOnlyByLink(r, by, c); err != nil {
			return nil, err
		} else if via == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

// chatLinksInto lists, for the operator, the names of the groups whose agents use the group's
// open channels by a link.
func chatLinksInto(by chatseam.Caller, g *db.AgentGroup) ([]string, error) {
	if !by.Operator() || g.IsArchived() {
		return nil, nil
	}
	links, err := db.ListAgentGroupLinks(g.ID, db.LinkIn)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range links {
		if !l.Channels {
			continue
		}
		if from, err := db.GetAgentGroupByID(l.FromGroupID); err != nil {
			return nil, err
		} else if from != nil && !from.IsArchived() && !slices.Contains(out, from.Name) {
			out = append(out, from.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// chatHoldsItself is chatHolds, but not by a link.
func chatHoldsItself(r *http.Request, by chatseam.Caller, slug string, c *db.ChatChannel) (bool, error) {
	if c.GroupDeleted() || !by.Here() {
		return false, nil
	}
	if c.ID == "" {
		// A direct channel that is made with this post.
		return true, nil
	}
	if is, err := chatIsIn(by, c); err != nil || is || c.Kind == db.ChatDirect {
		return is, err
	}
	if c.Private {
		return need.Rights.GrantNames(r, by, slug, c), nil
	}
	return need.Rights.Allows(r, by.Conv, slug, chatseam.In(c)), nil
}

// chatReads reports whether the caller may read the channel.
func chatReads(r *http.Request, by chatseam.Caller, c *db.ChatChannel) (bool, error) {
	if by.Operator() {
		return true, nil
	}
	if !by.Here() {
		return chatHolds(r, by, core.PermChatRead, c)
	}
	if need.Rights.Denied(r, by, core.PermChatRead, chatseam.In(c)) {
		return false, nil
	}
	if c.GroupArchived && !c.Private {
		if in, err := chatInGroup(by, c.GroupID); err != nil || in {
			return in, err
		}
	}
	for _, slug := range []string{core.PermChatRead, core.PermChatPost} {
		if need.Rights.Denied(r, by, slug, chatseam.In(c)) {
			continue
		}
		if ok, err := chatHolds(r, by, slug, c); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// requireChatPost gates a post in a channel that the caller can read.
func requireChatPost(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel) bool {
	if !by.Here() {
		ok, err := chatHolds(r, by, core.PermChatPost, c)
		if err != nil {
			writeChatError(w, err)
		} else if !ok {
			refuseChatCaller(w, r, by, core.PermChatPost)
		}
		return err == nil && ok
	}
	if c.Kind == db.ChatDirect {
		// Between those two, by the rule for messages (requireChatDirect).
		if c.ID == "" {
			return true
		}
		is, err := db.IsChatMember(c.ID, by.ID)
		if err != nil {
			writeChatError(w, err)
		} else if !is {
			core.WriteError(w, http.StatusForbidden, "auth", "a direct message between two agents can be read here, not written in")
		}
		return is
	}
	if by.Operator() {
		return true
	}
	need.Rights.Forget(r)
	if !need.Rights.Denied(r, by, core.PermChatPost, chatseam.In(c)) {
		if ok, err := chatHolds(r, by, core.PermChatPost, c); err != nil {
			core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
			return false
		} else if ok {
			return true
		}
	}
	if c.Private {
		// The shared gate would let a grant for the whole group in.
		core.WriteError(w, http.StatusForbidden, "auth", "posting in a private channel takes membership of it, or a "+core.PermChatPost+" grant with channel="+c.ID)
		return false
	}
	_, ok := need.Rights.Require(w, r, core.PermChatPost, chatseam.In(c))
	return ok
}

// requireChatManage gates a change of a channel that the caller can read.
// Its admins may, for as long as they are in it and can post in it.
func requireChatManage(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel) bool {
	if !by.Here() {
		refuseChatCaller(w, r, by, core.PermChatChannelsManage)
		return false
	}
	if by.Operator() {
		return true
	}
	need.Rights.Forget(r)
	if is, err := chatIsAdmin(r, by, c); err != nil {
		writeChatError(w, err)
		return false
	} else if is {
		return true
	}
	if c.Private && !need.Rights.GrantNames(r, by, core.PermChatChannelsManage, c) {
		if is, err := chatIsIn(by, c); err != nil || !is {
			core.WriteError(w, http.StatusForbidden, "auth", "only its members can change a private channel")
			return false
		}
	}
	_, ok := need.Rights.Require(w, r, core.PermChatChannelsManage, chatseam.In(c))
	return ok
}

// chatRefError is a channel address that names no one channel.
type chatRefError struct {
	status  int
	code    string
	message string
	// Matches are the full addresses an ambiguous one could mean.
	Matches []string
	// crossed goes with chatCrossedCode.
	crossed *chatCrossedJSON
	// crossedThere is the same as a linked machine sent it. It is never shown: only
	// chatMachineView.held makes a crossed of it.
	crossedThere *chatCrossedJSON
}

func (e *chatRefError) Error() string { return e.message }

func chatNoChannel(ref string) error {
	return &chatRefError{status: http.StatusNotFound, code: "not_found",
		message: "no channel " + ref + " that you can read; `tclaude agent chat channels` lists them"}
}

// chatFold is the form in which channel and group names are compared.
func chatFold(name string) string { return agentwire.ChatFold(name) }

// chatAddress is the address that means this channel and no other: its id once
// it is archived or its group deleted, as another can have the name by now.
func chatAddress(c *db.ChatChannel) string {
	if !c.ArchivedAt.IsZero() || c.GroupDeleted() || c.Kind == db.ChatDirect {
		return c.ID
	}
	if c.Kind == db.ChatMain {
		return "ch:" + c.GroupName + "/" + db.ChatMainName
	}
	// In no group it is "ch:/name": no group has an empty name.
	return "ch:" + c.GroupName + "/" + c.Name
}

// chatOwnGroups lists the groups that a short address looks in: the agent's
// own, or every group for the operator.
func chatOwnGroups(by chatseam.Caller) ([]*db.AgentGroup, error) {
	if !by.Here() {
		return nil, nil
	}
	all, err := db.ListAgentGroups()
	if err != nil || by.Operator() {
		return all, err
	}
	// Archived groups count too: their channels can still be read.
	in := map[int64]bool{}
	members, err := db.ListGroupsForConv(by.Conv)
	if err != nil {
		return nil, err
	}
	for _, g := range members {
		in[g.ID] = true
	}
	owned, err := db.ListGroupsOwnedBy(by.Conv)
	if err != nil {
		return nil, err
	}
	for _, id := range owned {
		in[id] = true
	}
	return slices.DeleteFunc(all, func(g *db.AgentGroup) bool { return !in[g.ID] }), nil
}

// chatReachGroups adds the groups that have a channel which the agent is a
// guest in.
func chatReachGroups(by chatseam.Caller) ([]*db.AgentGroup, error) {
	own, err := chatOwnGroups(by)
	if err != nil || by.Operator() {
		return own, err
	}
	invited, err := db.ListChatChannelsOf(by.ID, false)
	if err != nil {
		return nil, err
	}
	for _, c := range invited {
		if c.GroupID == 0 || slices.ContainsFunc(own, func(g *db.AgentGroup) bool { return g.ID == c.GroupID }) {
			continue
		}
		g, err := db.GetAgentGroupByID(c.GroupID)
		if err != nil {
			return nil, err
		}
		if g != nil {
			own = append(own, g)
		}
	}
	return own, nil
}

// chatListedGroups lists the groups in which the agent may be able to read
// something: its own and those that a link leads to, or all when it holds a grant that can reach
// further.
func chatListedGroups(r *http.Request, by chatseam.Caller) ([]*db.AgentGroup, error) {
	if !by.Here() {
		return nil, nil
	}
	if by.Agent() {
		for _, slug := range []string{core.PermChatRead, core.PermChatPost} {
			if need.Rights.Verdict(r, by.Conv, slug) == core.PermAllow {
				return db.ListAgentGroups()
			}
		}
	}
	groups, err := chatReachGroups(by)
	if err != nil || by.Operator() {
		return groups, err
	}
	linked, err := db.LinkReachableTargetsFor(by.Conv)
	if err != nil {
		return nil, err
	}
	for _, l := range linked {
		if l.Link.Channels && !slices.ContainsFunc(groups, func(g *db.AgentGroup) bool { return g.ID == l.Target.ID }) {
			groups = append(groups, l.Target)
		}
	}
	return groups, nil
}

// chatGroupChannels lists a group's channels. The main one is made if the
// group has none yet, and is missing only in an archived group.
func chatGroupChannels(groupID int64, archived bool) ([]*db.ChatChannel, error) {
	if _, err := db.ChatMainChannel(groupID); err != nil && !errors.Is(err, db.ErrChatChannelNotFound) {
		return nil, err
	}
	return db.ListChatGroupChannels(groupID, archived)
}

// resolveChatChannel finds the one channel an address means, among those the
// caller can read: an id, ch:name (or #name) in a group of theirs or in none,
// ch:group/name, or ch:/name in no group. A name that fits several is refused, never guessed. An
// active channel goes before archived ones of its name, or with
// archivedFirst, to open one again, the other way around.
func resolveChatChannel(r *http.Request, by chatseam.Caller, ref string, archivedFirst bool) (*db.ChatChannel, error) {
	ref = strings.TrimSpace(ref)
	name := strings.TrimPrefix(strings.TrimPrefix(ref, "ch:"), "#")
	if name == "" {
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "which channel? For example ch:name or ch:group/name"}
	}
	if strings.HasPrefix(ref, "dm:") {
		c, err := resolveChatDirect(by, ref)
		if err != nil {
			return nil, err
		}
		if c.ID == "" {
			return nil, &chatRefError{status: http.StatusNotFound, code: "not_found",
				message: "no direct messages between you and " + core.ChatParticipantName(c.Name) + " yet"}
		}
		if ok, err := chatReads(r, by, c); err != nil {
			return nil, err
		} else if !ok {
			return nil, chatNoChannel(ref)
		}
		return c, nil
	}
	if err := chatOnlyThere(ref); err != nil && by.Here() {
		return nil, err
	}
	if db.IsChatChannelID(name) {
		c, err := db.GetChatChannel(name)
		if errors.Is(err, db.ErrChatChannelNotFound) {
			return nil, chatNoChannel(ref)
		} else if err != nil {
			return nil, err
		}
		if ok, err := chatReads(r, by, c); err != nil {
			return nil, err
		} else if !ok {
			return nil, chatNoChannel(ref)
		}
		return c, nil
	}
	var groups []*db.AgentGroup
	var err error
	groupName, inGroup, full := strings.Cut(name, "/")
	ungrouped := !full || groupName == ""
	if full && ungrouped {
		name = inGroup
	} else if full {
		g, err := db.GetAgentGroupByName(groupName)
		if err != nil {
			return nil, err
		}
		if g == nil {
			return nil, chatNoChannel(ref)
		}
		groups, name = []*db.AgentGroup{g}, inGroup
	} else if groups, err = chatReachGroups(by); err != nil {
		return nil, err
	}
	want := chatFold(name)
	var first, second []*db.ChatChannel
	var lists [][]*db.ChatChannel
	if ungrouped {
		channels, err := db.ListChatUngroupedChannels(true)
		if err != nil {
			return nil, err
		}
		lists = append(lists, channels)
	}
	for _, g := range groups {
		channels, err := chatGroupChannels(g.ID, true)
		if err != nil {
			return nil, err
		}
		lists = append(lists, channels)
	}
	for _, channels := range lists {
		for _, c := range channels {
			fits := chatFold(c.Name) == want
			if c.Kind == db.ChatMain {
				// With its group in front, a main channel is only ever "main".
				fits = want == db.ChatMainName || fits && !full
			}
			if !fits {
				continue
			}
			if ok, err := chatReads(r, by, c); err != nil {
				return nil, err
			} else if !ok {
				continue
			}
			later := c.ReadOnly()
			if archivedFirst {
				later = c.ArchivedAt.IsZero()
			}
			if later {
				second = append(second, c)
			} else {
				first = append(first, c)
			}
		}
	}
	found := first
	if len(found) == 0 {
		found = second
	}
	switch len(found) {
	case 0:
		return nil, chatNoChannel(ref)
	case 1:
		return found[0], nil
	}
	e := &chatRefError{status: http.StatusConflict, code: "ambiguous"}
	for _, c := range found {
		e.Matches = append(e.Matches, chatAddress(c))
	}
	e.message = ref + " fits several channels; use one of: " + strings.Join(e.Matches, ", ")
	return nil, e
}
