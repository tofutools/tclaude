package chat

import (
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// An agent that a post names and that is not in the channel (docs/chat-reference.md): the author is
// told, and chooses to add it, to invite it or to write to it.

const (
	chatMayAdd    = "add"
	chatMayInvite = "invite"
	chatMayDirect = "dm"
)

// chatAbsentJSON is such an agent, with what the author may do about it.
type chatAbsentJSON struct {
	chatParticipant
	May []string `json:"may"`
}

// chatOutside resolves names of agents outside the channel in a text, which is folded: of
// those only that the author sees in `agent ls` and may message, so that nobody learns of
// an agent by naming it.
func chatOutside(r *http.Request, by chatseam.Caller, c *db.ChatChannel, text string) (*chatNames, error) {
	n := &chatNames{channel: c, reads: map[string]bool{}}
	agents, err := db.ListActiveAgents()
	if err != nil {
		return nil, err
	}
	aliases, err := chatStewardAliases(text)
	if err != nil {
		return nil, err
	}
	var shown func(conv string) bool
	for _, a := range agents {
		id, conv := a.AgentID, a.CurrentConvID
		if id == by.ID || conv == "" {
			continue
		}
		name := core.ChatAgentName(conv)
		folded := chatFold(name)
		if (name == "" || !strings.Contains(text, "@"+folded)) && !strings.Contains(text, "@"+id) && aliases[id].ID == "" {
			continue
		}
		if shown == nil {
			if shown, err = peersShownTo(r, by); err != nil {
				return nil, err
			}
		}
		if !shown(conv) {
			continue
		}
		if may, err := chatMayAsk(by.ID, conv, false, c); err != nil {
			return nil, err
		} else if !may {
			continue
		}
		n.reads[id] = true
		if name != "" {
			n.roster = append(n.roster, chatRosterName{chatParticipant{ID: id, Name: name}, folded})
		}
	}
	n.addAliases(aliases)
	// Anybody else is not to be found by id either.
	n.only = true
	return n, nil
}

// chatAbsentViews says what the author may do about each. It uses up nothing.
func chatAbsentViews(by chatseam.Caller, c *db.ChatChannel, absent []chatParticipant) ([]chatAbsentJSON, error) {
	if len(absent) == 0 {
		return nil, nil
	}
	manages := false
	if c.Kind != db.ChatDirect && !c.ReadOnly() {
		var err error
		if manages, err = chatMayManage(by.ID, c); err != nil {
			return nil, err
		}
	}
	out := []chatAbsentJSON{}
	for _, p := range absent {
		conv, err := db.CurrentConvForAgent(p.ID)
		if err != nil {
			return nil, err
		}
		who := chatseam.AgentHere(conv, p.ID)
		view := chatAbsentJSON{chatParticipant: p, May: []string{}}
		if manages && !need.Rights.Denied(need.Who.AskAs(conv), who, core.PermChatRead, chatseam.In(c)) {
			if in, err := chatParticipantIsIn(p.ID, c); err != nil {
				return nil, err
			} else if !in {
				view.May = append(view.May, chatMayAdd, chatMayInvite)
			}
		}
		if presence, err := db.GetAgentFederationPresence(p.ID); err != nil {
			return nil, err
		} else if presence == nil || presence.State != "away" {
			view.May = append(view.May, chatMayDirect)
		}
		out = append(out, view)
	}
	return out, nil
}

// chatNamesIt finds the agent that the post names, whether it is in the channel by now or not.
func chatNamesIt(p *db.ChatPost, c *db.ChatChannel, id string) (who chatParticipant, names bool, err error) {
	mentions, err := db.ChatMentionsOf([]*db.ChatPost{p})
	if err != nil {
		return who, false, err
	}
	in, err := resolveChatMentions(p.Body, c, mentions[p.ID], nil, nil, func() bool { return false }, func(text string) (*chatNames, error) {
		n := &chatNames{channel: c, reads: map[string]bool{id: true}, only: true}
		if name := core.ChatParticipantName(id); name != id {
			n.roster = []chatRosterName{{chatParticipant{ID: id, Name: name}, chatFold(name)}}
		}
		aliases, err := chatStewardAliases(text)
		if err != nil {
			return nil, err
		}
		n.addAliases(aliases)
		return n, nil
	})
	is := func(n chatParticipant) bool { return n.ID == id }
	for _, some := range [][]chatParticipant{in.named, in.absent} {
		if i := slices.IndexFunc(some, is); err == nil && i >= 0 {
			return some[i], true, nil
		}
	}
	return who, false, err
}

// chatNamingPost finds the post for which an agent is let in or invited, nil for none. It must
// name the agent, so that nobody looks named in a post that does not.
func chatNamingPost(ref string, c *db.ChatChannel, id string) (*db.ChatPost, error) {
	if ref == "" {
		return nil, nil
	}
	p, in, err := findChatPost(ref)
	if err != nil {
		return nil, err
	}
	invalid := func(why string) error {
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "the post " + ref + " " + why}
	}
	if in.ID != c.ID || !p.DeletedAt.IsZero() {
		return nil, invalid("is not in this channel")
	}
	if _, names, err := chatNamesIt(p, c, id); err != nil {
		return nil, err
	} else if !names {
		return nil, invalid("does not name that agent")
	}
	return p, nil
}

// chatNameNow lets posts, by their ids with spaces between, count for an agent that came into
// the channel since, if they still name it. It is in by then, so that a failure is only logged.
func chatNameNow(posts, id string) {
	for _, post := range strings.Fields(posts) {
		if err := chatNameIn(post, id); err != nil {
			slog.Warn("chat: could not tell an agent of the post that named it", "agent", id, "post", post, "error", err)
		}
	}
}

func chatNameIn(postID, id string) error {
	p, c, err := findChatPost(postID)
	if err != nil || !p.DeletedAt.IsZero() || !chatCanRead(id, c) {
		return err
	}
	who, names, err := chatNamesIt(p, c, id)
	if err != nil || !names {
		return err
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil || conv == "" {
		return err
	}
	why := db.ChatWakeNamed
	if waking, _ := agentwire.ChatWaking(p.Body); waking == agentwire.ChatSilent && p.Waking == waking {
		why = ""
	}
	added, err := db.NameInChatPost(p.ID, who.Name, db.ChatWake{AgentID: id, Conv: conv, Why: why})
	if err == nil && added && why != "" {
		need.Mail.Deliver(conv)
	}
	return err
}
