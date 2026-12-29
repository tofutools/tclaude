package chat

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// An answer to one post of a thread, the first one or an answer (docs/chat-reference.md). It keeps
// which post it was, and can tell its author alone.

// chatReplyLineMax is how much of the other post an agent is told.
const chatReplyLineMax = 120

// chatInReplyToJSON is the post that another one answers, as it is now.
type chatInReplyToJSON struct {
	ID         string `json:"id"`
	Seq        int64  `json:"seq,omitempty"`
	Author     string `json:"author,omitempty"`
	AuthorName string `json:"author_name,omitempty"`
	// Line is its first line with words, "" when it has none.
	Line    string `json:"line,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

func chatInReplyToView(by chatseam.Caller, replied map[string]db.ChatReplied, id string) *chatInReplyToJSON {
	to, ok := replied[id]
	if !ok {
		return nil
	}
	name, _ := chatAuthorFor(by, to.ChatPost)
	return &chatInReplyToJSON{ID: to.ID, Seq: to.Seq, Author: to.Author, AuthorName: name, Line: to.Line, Deleted: !to.DeletedAt.IsZero()}
}

// inThread makes a post that only says which other one it answers an answer in its thread.
func (b *chatPostBody) inThread() { b.Thread = cmp.Or(b.Thread, b.ReplyTo) }

// answered is the post that it answers, nil for none in particular. It is in the thread that starts at root.
func (b *chatPostBody) answered(r *http.Request, by chatseam.Caller, root string) (*db.ChatPost, error) {
	if b.ReplyTo == "" {
		return nil, nil
	}
	p, _, err := chatPostToAnswer(r, by, b.ReplyTo)
	if err == nil && p.Thread() != root {
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "the post " + b.ReplyTo + " is not in the thread " + b.Thread}
	}
	return p, err
}

// tells is whom an answer to one post tells when its text does not say it: the author of that
// post, and whoever waits for this very answer. word is the one in the text (agentwire.ChatWaking),
// which goes first, as "@channel" does. Where that author is nobody to tell, because the sender
// wrote it too, or it is gone, or its machine takes no notices, or the post is a notice, the whole
// thread is told.
func (b *chatPostBody) tells(by chatseam.Caller, c *db.ChatChannel, root string, to *db.ChatPost, named []chatParticipant, word string) (waking string, also []string, err error) {
	if !b.Only || to == nil || word != "" || c.Kind == db.ChatDirect || to.Author == by.ID || to.Source != "" && to.Source != db.ChatSourceCopy ||
		slices.ContainsFunc(named, func(p chatParticipant) bool { return p.ID == db.ChatEveryone }) {
		return word, nil, nil
	}
	if there, elsewhere := db.ParseChatElsewhere(to.Author); elsewhere {
		if !chatMachineTakesNotices(there.Machine) {
			return word, nil, nil
		}
		reaches, err := chatReachesThere(to.Author, c, root)
		if err != nil || !reaches {
			return word, nil, err
		}
	} else if to.Author != db.ChatOperator {
		conv, err := db.CurrentConvForAgent(to.Author)
		if err != nil || conv == "" || !chatCanRead(to.Author, c) {
			return word, nil, err
		}
		if a, err := db.GetAgent(to.Author); err != nil || !a.Active() {
			return word, nil, err
		}
	}
	waiting, err := db.ChatWhoWaitsFor(root, by.ID)
	return agentwire.ChatOnly, append([]string{to.Author}, waiting...), err
}

// chatReplyWords says to an agent which post another one answers. It can stand in the brackets of
// what is pasted, in which no post can write.
func chatReplyWords(agentID string, to db.ChatReplied) string {
	from := chatPasteAuthor(to.ChatPost)
	if to.Author == agentID {
		from = "you"
	}
	return chatReplyLine(to.Seq, from, to.Line, !to.DeletedAt.IsZero())
}

// chatReplyThere is chatReplyWords for a post on another machine, where the agent is called us.
func chatReplyThere(to *chatInReplyToJSON, us string) string {
	from := cmp.Or(to.AuthorName, to.Author)
	if to.Author == us {
		from = "you"
	} else if !core.PasteSafeLine(from) || strings.ContainsAny(from, "];") {
		from = "somebody"
	}
	return chatReplyLine(to.Seq, from, to.Line, to.Deleted)
}

func chatReplyLine(seq int64, from, line string, deleted bool) string {
	out := fmt.Sprintf("in reply to #%d from %s", seq, from)
	if deleted {
		return out + ", which is deleted"
	}
	line = agentwire.ChatLine(strings.Map(func(r rune) rune {
		switch r {
		case '[', ']', ';', '“', '”':
			return ' '
		}
		return r
	}, line))
	if utf8.RuneCountInString(line) > chatReplyLineMax {
		line = strings.TrimSpace(string([]rune(line)[:chatReplyLineMax])) + "…"
	}
	if line == "" || !core.PasteSafeLine(line) {
		return out
	}
	return out + ": “" + line + "”"
}

// replies are chatReplyWords of each of the message's posts, "" for one that answers none.
func (m *chatWakeMessage) replies() ([]string, error) {
	var all []*db.ChatPost
	for _, p := range m.posts {
		all = append(all, p.Post)
	}
	replied, err := db.ChatRepliedOf(all)
	out := make([]string, len(all))
	for i, p := range all {
		if to, ok := replied[p.InReplyTo]; ok && p.DeletedAt.IsZero() && !m.closed {
			out[i] = chatReplyWords(m.agent, to)
		}
	}
	return out, err
}
