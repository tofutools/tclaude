package chat

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// How much waits for the agents, so that the operator sees who is overloaded
// (docs/chat-reference.md).

type chatMailboxJSON struct {
	ID string `json:"id"`
	// Waiting is all that the agent has still to work on.
	Waiting int `json:"waiting"`
	// Undelivered are those of them that it did not get yet.
	Undelivered int `json:"undelivered"`
	// Unprocessed are those that count towards the limit. Full: a message to the
	// agent is refused.
	Unprocessed int    `json:"unprocessed"`
	Full        bool   `json:"full"`
	OldestAt    string `json:"oldest_at,omitempty"`
	// Away: the agent is on another machine, and its mail with it. The numbers
	// say nothing then.
	Away bool `json:"away,omitempty"`
	// Received, Read and Last are there when one agent is asked for.
	Received *int          `json:"received,omitempty"`
	Read     *int          `json:"read,omitempty"`
	Last     *chatLastJSON `json:"last,omitempty"`
}

// chatLastJSON is how far the operator's newest direct message came: waiting,
// delivered or read.
type chatLastJSON struct {
	Post  string `json:"post"`
	State string `json:"state"`
}

func chatMailboxView(m db.WaitingMailbox) chatMailboxJSON {
	return chatMailboxJSON{ID: m.AgentID, Waiting: m.Waiting, Undelivered: m.Undelivered, Unprocessed: m.Unprocessed,
		Full: m.Unprocessed >= core.RegularAgentMessageQueueLimit, OldestAt: core.Rfc3339(m.Oldest)}
}

// handleChatMailboxes serves the agents that have something waiting, or with
// ?agent= that one in detail.
func handleChatMailboxes(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if !by.Operator() {
		core.WriteError(w, http.StatusForbidden, "auth", "only the operator sees what waits for the agents")
		return
	}
	id := r.URL.Query().Get("agent")
	if id != "" {
		if a, err := db.GetAgent(id); err != nil {
			writeChatError(w, err)
			return
		} else if a == nil {
			core.WriteError(w, http.StatusNotFound, "not_found", "no agent "+id)
			return
		}
	}
	found, err := db.WaitingMailboxes(id)
	if err != nil {
		writeChatError(w, err)
		return
	}
	out := []chatMailboxJSON{}
	for _, m := range found {
		out = append(out, chatMailboxView(m))
	}
	if id != "" {
		if len(out) == 0 {
			out = append(out, chatMailboxJSON{ID: id})
		}
		if p, err := db.GetAgentFederationPresence(id); err != nil {
			writeChatError(w, err)
			return
		} else if p != nil && p.State == "away" {
			core.WriteJSON(w, http.StatusOK, map[string]any{"limit": core.RegularAgentMessageQueueLimit, "mailboxes": []chatMailboxJSON{{ID: id, Away: true}}})
			return
		}
		received, read, err := db.MailboxTotals(id)
		if err != nil {
			writeChatError(w, err)
			return
		}
		out[0].Received, out[0].Read = &received, &read
		last, post, err := db.LastChatMessage(id)
		if err != nil {
			writeChatError(w, err)
			return
		}
		if last != nil {
			out[0].Last = &chatLastJSON{Post: post, State: chatDelivery(last)}
		}
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"limit": core.RegularAgentMessageQueueLimit, "mailboxes": out})
}

func chatDelivery(m *db.AgentMessage) string {
	switch {
	case !m.ReadAt.IsZero():
		return "read"
	case m.DeliveredAt.IsZero() || !m.NudgeDiscardedAt.IsZero():
		return "waiting"
	}
	return "delivered"
}
