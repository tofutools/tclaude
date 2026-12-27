package agentd

import (
	"fmt"
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Proposing a thread as done, for somebody else to confirm (db/chat_proposals.go).

// chatProposalText is the post of a proposal without a text of its own: what is proposed
// shows in the thread, and wakes and counts as any answer does.
const chatProposalText = "I think this is done."

// chatConfirmWith are the commands for the agent that is to confirm.
func chatConfirmWith(thread string) string {
	return fmt.Sprintf("with: tclaude agent chat confirm %s, or say what is missing: tclaude agent chat reopen %s \"…\"", thread, thread)
}

// chatProposalJSON says who proposes a thread as done, and to whom.
type chatProposalJSON struct {
	By   chatParticipant `json:"by"`
	To   chatParticipant `json:"to"`
	Post string          `json:"post"`
	At   string          `json:"at"`
}

func chatProposalOf(t db.ChatThread) *chatProposalJSON {
	if t.ProposedTo == "" {
		return nil
	}
	return &chatProposalJSON{By: chatParticipant{ID: t.ProposedBy, Name: chatParticipantName(t.ProposedBy)},
		To: chatParticipant{ID: t.ProposedTo, Name: chatParticipantName(t.ProposedTo)}, Post: t.ProposedPost, At: rfc3339(t.ProposedAt)}
}

// chatConfirmer decides who confirms what the caller proposes in the thread that starts at
// root: ask, or else who began the thread; for the caller's own thread whom the text
// names, or else the last other one who wrote there. Only who can read the channel can.
func chatConfirmer(by chatCaller, c *db.ChatChannel, root string, named []chatParticipant, ask chatParticipant) (chatParticipant, error) {
	refuse := func(message string) (chatParticipant, error) {
		return chatParticipant{}, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: message}
	}
	if ask.ID == by.ID {
		return refuse("somebody else confirms what you propose; what is settled for you, mark it done: tclaude agent chat done")
	} else if ask.ID != "" {
		return ask, nil
	}
	p, err := db.GetChatPost(root)
	if err != nil {
		return chatParticipant{}, err
	}
	var ids []string
	if p.Source == "" {
		ids = append(ids, p.Author)
	}
	for _, n := range named {
		ids = append(ids, n.ID)
	}
	wrote, err := db.ChatThreadAuthors(root)
	if err != nil {
		return chatParticipant{}, err
	}
	for _, id := range append(ids, wrote...) {
		if id == by.ID || id == db.ChatEveryone {
			continue
		}
		if id != db.ChatOperator {
			conv, err := db.CurrentConvForAgent(id)
			if err != nil {
				return chatParticipant{}, err
			}
			if conv == "" || !chatCanRead(id, c) {
				continue
			}
		}
		return chatParticipant{ID: id, Name: chatParticipantName(id)}, nil
	}
	return refuse("nobody else is in this thread: say who confirms with ask")
}

// chatThreadChanged answers with the thread's state after a post of the caller's changed it, and
// with that post.
func chatThreadChanged(w http.ResponseWriter, r *http.Request, by chatCaller, post chatPostBody) {
	sent, ok := sendChatPost(w, r, by, post, &chatPostFiles{})
	if !ok {
		return
	}
	view, err := chatThreadState(by, sent.post.Thread())
	if err != nil {
		writeChatError(w, err)
		return
	}
	if post.propose {
		if via, err := chatThreadChangeRefused(r, by, sent.channel, sent.post); err == nil && via == nil {
			view.Hint = chatUnlinkedPRHint(by, view)
		}
	}
	c := chatChannelView(sent.channel, by)
	writeChatThreadPosted(w, view, &chatThreadPosted{ID: sent.post.ID, Seq: sent.post.Seq, Address: c.Address, Channel: c.Name, Kind: c.Kind})
}
