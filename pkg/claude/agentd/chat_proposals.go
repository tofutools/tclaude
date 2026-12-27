package agentd

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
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
		if _, there := db.ParseChatElsewhere(ask.ID); there {
			if can, err := chatConfirmsThere(ask.ID, c, root); err != nil {
				return chatParticipant{}, err
			} else if !can {
				return refuse(proto.StripControls(ask.Name) + " can't confirm it: the channel is not open to them, or their machine's tclaude is too old for it; say who else confirms")
			}
		}
		return ask, nil
	}
	who, err := chatNextConfirmer(by.ID, c, root, named, "")
	if err == nil && who.ID == "" {
		return refuse("nobody else is in this thread: say who confirms with ask")
	}
	return who, err
}

// chatConfirmsThere reports whether somebody on another machine can confirm that the thread is done:
// they can read it, and their machine says that it can tell them. An older one would take it for a
// question.
func chatConfirmsThere(id string, c *db.ChatChannel, root string) (bool, error) {
	e, _ := db.ParseChatElsewhere(id)
	if cat, _, err := fedCatalogFor(e.Machine); err != nil || cat == nil || !cat.ChatConfirms || !cat.ChatNotices {
		return false, err
	}
	return chatReachesThere(id, c, root)
}

// chatNextConfirmer is who confirms what by proposes when nobody was asked to, with no id for nobody.
// passed is the post of a proposal that others were told of who can't confirm it any more.
func chatNextConfirmer(by string, c *db.ChatChannel, root string, named []chatParticipant, passed string) (chatParticipant, error) {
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
		if id == by || id == db.ChatEveryone {
			continue
		}
		if _, there := db.ParseChatElsewhere(id); there {
			can, err := chatConfirmsThere(id, c, root)
			if err == nil && can && passed != "" {
				var told bool
				told, err = db.ChatToldThere(passed, id)
				can = !told
			}
			if err != nil {
				return chatParticipant{}, err
			} else if !can {
				continue
			}
		} else if id != db.ChatOperator {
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
	return chatParticipant{}, nil
}

// passChatProposals finds the proposals that somebody on another machine was to confirm and will not:
// their machine did not take it, or the channel is not open to them any more. The next in line
// confirms then, and in the end the operator, so that no thread waits for ever.
func passChatProposals(now time.Time) {
	if !chatMachinesOn() {
		return
	}
	open, err := db.ListChatProposedThere(now.Add(-fedMailTTL))
	if err != nil {
		slog.Warn("chat: the proposals to linked machines could not be read", "error", err)
		return
	}
	for _, p := range open {
		if err := passChatProposal(p); err != nil {
			slog.Warn("chat: a proposal could not be passed on", "thread", p.Thread, "from", p.To, "error", err)
		}
	}
}

func passChatProposal(p db.ChatProposedThere) error {
	c, err := db.GetChatChannel(p.Channel)
	if err != nil {
		return err
	}
	if !p.Refused {
		if reaches, err := chatReachesThere(p.To, c, p.Thread); err != nil || reaches {
			return err
		}
	}
	mentions, err := db.ChatMentionsOf([]*db.ChatPost{{ID: p.Post}})
	if err != nil {
		return err
	}
	var named []chatParticipant
	for _, m := range mentions[p.Post] {
		named = append(named, chatParticipant{ID: m.Participant, Name: m.Name})
	}
	next, err := chatNextConfirmer(p.By, c, p.Thread, slices.DeleteFunc(named, func(n chatParticipant) bool { return n.ID == p.To }), p.Post)
	if err != nil {
		return err
	}
	if next.ID == "" || next.ID == p.To {
		next = chatParticipant{ID: db.ChatOperator}
	}
	changed, err := db.PassChatProposal(p, next.ID)
	if err != nil || !changed {
		return err
	}
	if strings.HasPrefix(next.ID, db.AgentIDPrefix) {
		chatTell(next.ID, "You confirm that a thread is done", "Post "+p.Post+" in "+chatAddress(c)+" proposes the thread "+p.Thread+" as done. "+
			noticeName(chatParticipantName(p.To), 2*noticeNameMax)+" was to confirm it and can't, so it falls to you.\n\n"+
			"Read it: `tclaude agent chat thread "+p.Thread+"`, then confirm "+chatConfirmWith(p.Thread))
	}
	return nil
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
		if via, err := chatThreadChangeRefused(r, by, sent.channel, sent.post); err == nil && via == "" {
			view.Hint = chatUnlinkedPRHint(by, view)
		}
	}
	c := chatChannelView(sent.channel, by)
	writeChatThreadPosted(w, view, &chatThreadPosted{ID: sent.post.ID, Seq: sent.post.Seq, Address: c.Address, Channel: c.Name, Kind: c.Kind})
}
