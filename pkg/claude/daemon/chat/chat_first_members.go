package chat

import (
	"errors"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Who is let into a channel as it is made (docs/chat-reference.md "Who is in it from the start"). The
// channel is there whatever comes of it.

// chatFirstMembers are agents, by name or id, or "steward", and whole groups: those who are in
// them now.
type chatFirstMembers struct {
	Members []string `json:"members"`
	Groups  []string `json:"groups"`
}

func (f chatFirstMembers) any() bool { return len(f.Members)+len(f.Groups) > 0 }

type chatFirstResult struct {
	Added    []chatParticipant `json:"added,omitempty"`
	NotAdded []chatNotAdded    `json:"not_added,omitempty"`
}

// chatNotAdded is somebody who was asked for and is not in the channel. Agent is what the
// request called them or their id, Group is a group that could not be looked up.
type chatNotAdded struct {
	Agent  string `json:"agent,omitempty"`
	Name   string `json:"name,omitempty"`
	Group  string `json:"group,omitempty"`
	Reason string `json:"reason"`
}

// chatAddFirst adds them at once and tells them so. It asks nobody for a permission and uses
// up none: who cannot be added like that is in NotAdded, for the caller to add afterwards.
func chatAddFirst(by chatseam.Caller, c *db.ChatChannel, first chatFirstMembers) (out chatFirstResult) {
	may, err := chatMayManage(by.ID, c)
	seen := map[string]bool{by.ID: true}
	// asked is what the request called them: an agent learns no more of whom it may not add.
	add := func(id, asked string) {
		if seen[id] {
			return
		}
		seen[id] = true
		reason := "you may not add anybody here"
		var added bool
		if err == nil && may {
			added, reason = chatAddOneFirst(by, c, id)
		}
		switch {
		case added:
			out.Added = append(out.Added, chatWho(id))
		case reason != "":
			not := chatNotAdded{Agent: asked, Reason: reason}
			if by.Operator() {
				not.Agent, not.Name = id, core.ChatParticipantName(id)
			}
			out.NotAdded = append(out.NotAdded, not)
		}
	}
	for _, who := range first.Members {
		who = strings.TrimPrefix(strings.TrimSpace(who), "@")
		if fold := chatFold(who); fold == "me" || fold == db.ChatOperator && by.Operator() {
			continue
		} else if fold == db.ChatOperator {
			add(db.ChatOperator, who)
			continue
		} else if fold == db.ChatSteward {
			add(db.ChatSteward, who)
			continue
		}
		id, reason := "", "no one agent is called that; its agent id works too"
		if found, _, err := agentwire.ResolveSelectorCached(who); err == nil {
			id, _ = db.AgentIDForConv(found.ConvID)
		}
		if id == "" {
			out.NotAdded = append(out.NotAdded, chatNotAdded{Agent: who, Reason: reason})
			continue
		}
		add(id, who)
	}
	for _, name := range first.Groups {
		convs, err := chatFirstGroup(by, name)
		if err != nil {
			out.NotAdded = append(out.NotAdded, chatNotAdded{Group: name, Reason: err.Error()})
			continue
		}
		for _, conv := range convs {
			if id, err := db.AgentIDForConv(conv); err == nil && id != "" {
				add(id, id)
			}
		}
	}
	return out
}

// chatFirstGroup lists who is in a group now. An agent names only groups that it is in.
func chatFirstGroup(by chatseam.Caller, name string) ([]string, error) {
	no := errors.New("no such group")
	if !by.Operator() {
		no = errors.New("you are in no such group")
	}
	g, err := db.GetAgentGroupByName(strings.TrimSpace(name))
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, no
	}
	if !by.Operator() {
		if in, err := chatInGroup(by, g.ID); err != nil {
			return nil, err
		} else if !in {
			return nil, no
		}
	}
	return chatGroupConvs(g.ID)
}

// chatAddOneFirst lets one in, by the rules of handleChatAddMember. Neither added nor a
// reason: they are in the channel anyway.
func chatAddOneFirst(by chatseam.Caller, c *db.ChatChannel, id string) (added bool, reason string) {
	failed := func(err error) (bool, string) { return false, err.Error() }
	if id == db.ChatOperator {
		if !c.Private {
			return false, ""
		}
		added, err := db.SetChatOperatorIn(c.ID, by.ID, true)
		if err != nil {
			return failed(err)
		}
		return added, ""
	}
	if id == db.ChatSteward {
		if !by.Operator() {
			// As in chatMayLetStewardIn.
			seated, err := db.ActiveStewardAgent()
			if err != nil {
				return failed(err)
			}
			conv, err := db.CurrentConvForAgent(seated)
			if err != nil {
				return failed(err)
			}
			if seated == "" || conv == "" {
				return false, chatNoSteward
			}
			if may, err := chatMayAsk(by.ID, conv, false, c); err != nil {
				return failed(err)
			} else if !may && seated != by.ID {
				return false, "you may not message the Steward"
			}
		}
		added, err := chatStewardInOut(by, c, true)
		if err != nil {
			return failed(err)
		}
		return added, ""
	}
	conv, err := db.CurrentConvForAgent(id)
	if err != nil {
		return failed(err)
	}
	if conv == "" {
		return false, "the agent is gone"
	}
	if in, err := chatParticipantIsInItself(id, c); err != nil {
		return failed(err)
	} else if in {
		return false, ""
	}
	who := chatseam.AgentHere(conv, id)
	if need.Rights.Denied(need.Who.AskAs(conv), who, core.PermChatRead, chatseam.In(c)) {
		return false, "a deny of " + core.PermChatRead + " covers the channel"
	}
	inGroup, err := chatInGroup(who, c.GroupID)
	if err != nil {
		return failed(err)
	}
	if may, err := chatMayAsk(by.ID, conv, inGroup, c); err != nil {
		return failed(err)
	} else if !may {
		return false, "you may not message the agent"
	}
	if added, err = db.SetChatMember(c.ID, id, by.ID, true, !inGroup); err != nil {
		return failed(err)
	}
	if added {
		chatTellIn(by, id, c)
	}
	return added, ""
}
