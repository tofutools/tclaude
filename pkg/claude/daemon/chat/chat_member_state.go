package chat

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
)

// chatMemberState is what a member of a channel does, and how much waits for it.
type chatMemberState struct {
	Status        string `json:"status,omitempty"`
	SubagentCount int    `json:"subagent_count,omitempty"`
	// Waiting is how many messages it has still to work on. Full: another one is refused.
	Waiting int  `json:"waiting"`
	Full    bool `json:"full,omitempty"`
}

// addChatMemberStates adds these to the members that `agent ls` shows to the caller. Of
// others, such as a guest from a group that is not the caller's, they learn no more than
// that they are there.
func addChatMemberStates(w http.ResponseWriter, r *http.Request, by chatseam.Caller, members []chatMemberJSON) (bool, error) {
	shown, err := peersShownTo(r, by)
	if err != nil {
		return true, err
	}
	now, ok := need.Boards.Now(w, r)
	if !ok {
		return false, nil
	}
	mailboxes, err := db.WaitingMailboxes("")
	if err != nil {
		return true, err
	}
	waits := map[string]db.WaitingMailbox{}
	for _, m := range mailboxes {
		waits[m.AgentID] = m
	}
	for i, m := range members {
		if m.ID == db.ChatOperator {
			continue
		}
		conv, err := db.CurrentConvForAgent(m.ID)
		if err != nil {
			return true, err
		}
		if conv == "" || m.ID != by.ID && !shown(conv) {
			continue
		}
		state := now(conv)
		out := &chatMemberState{Status: state.Status, SubagentCount: state.SubagentCount}
		if p, err := db.ProjectedAgentFederationPresence(m.ID); err == nil && p != nil && p.State == "away" {
			// Its mail is there with it.
			out.Status, members[i].Online = "away", false
		} else if box := chatMailboxView(waits[m.ID]); box.Waiting > 0 {
			out.Waiting, out.Full = box.Waiting, box.Full
		}
		members[i].State = out
	}
	return true, nil
}

// peersShownTo says which conversations handlePeers shows to the caller: those of
// their groups, or of all when they may see the whole fleet, and agents without a group.
func peersShownTo(r *http.Request, by chatseam.Caller) (func(conv string) bool, error) {
	groups, err := need.Boards.PeerGroups(r, by.Conv, by.Operator())
	if err != nil {
		return nil, err
	}
	visible := map[int64]bool{}
	for _, g := range groups {
		visible[g.ID] = true
	}
	return func(conv string) bool {
		if id, err := db.AgentIDForConv(conv); err != nil {
			return false
		} else if a, err := db.GetAgent(id); err != nil || !a.Active() {
			return false
		}
		in, err := db.ListGroupsForConv(conv)
		if err != nil {
			return false
		}
		for _, g := range in {
			if visible[g.ID] {
				return true
			}
		}
		return len(in) == 0
	}, nil
}
