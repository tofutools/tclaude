package chat

import (
	"errors"
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Posts that went on in a new thread can be one line in the old one, for everybody. Every answer
// still has them whole, with "folded" on each: whoever shows them makes the line of those that
// follow each other and are folded for the same thread.

// chatFoldedJSON is on a post that is folded.
type chatFoldedJSON struct {
	// Fold is the same for all that were copied into the thread at once.
	Fold int64 `json:"fold"`
	// Thread is where the posts went on, Channel its channel.
	Thread  string `json:"thread"`
	Name    string `json:"name,omitempty"`
	Channel string `json:"channel_id"`
	Address string `json:"address"`
	By      string `json:"by"`
	ByName  string `json:"by_name,omitempty"`
	At      string `json:"at"`
	// New: the caller has not read the post.
	New bool `json:"new,omitempty"`
}

// chatReadableByID finds channels that the caller can read, nil for any other. It asks once for each.
func chatReadableByID(by chatseam.Caller) func(id string) (*db.ChatChannel, error) {
	reads, channels := chatReader(by), map[string]*db.ChatChannel{}
	return func(id string) (*db.ChatChannel, error) {
		if c, asked := channels[id]; asked {
			return c, nil
		}
		c, err := db.GetChatChannel(id)
		if errors.Is(err, db.ErrChatChannelNotFound) {
			c, err = nil, nil
		}
		if err == nil && c != nil {
			var can bool
			if can, err = reads(c); !can {
				c = nil
			}
		}
		if err == nil {
			channels[id] = c
		}
		return c, err
	}
}

// chatFoldViews says which of the posts are folded for the caller: not those that went on where
// they can't read, nor what names them and is new to them.
func chatFoldViews(by chatseam.Caller, posts []*db.ChatPost, mentions map[string][]db.ChatMention) (map[string]*chatFoldedJSON, error) {
	if !by.Here() {
		return nil, nil
	}
	folds, err := db.ChatFoldsOf(posts)
	if err != nil || len(folds) == 0 {
		return nil, err
	}
	readable, readTo := chatReadableByID(by), map[string]int64{}
	out := map[string]*chatFoldedJSON{}
	for _, p := range posts {
		for _, fold := range folds[p.ID] { // the last that they can read counts
			c, err := readable(fold.Channel)
			if err != nil {
				return nil, err
			}
			if c != nil {
				out[p.ID] = &chatFoldedJSON{Fold: fold.Copy, Thread: fold.Thread, Name: fold.Name, Channel: c.ID, Address: chatAddress(c), By: fold.By,
					ByName: core.ChatShownAuthor(&db.ChatPost{Author: fold.By, AuthorName: fold.ByName}), At: core.Rfc3339(fold.At)}
			}
		}
		view := out[p.ID]
		if view == nil || p.Author == by.ID {
			continue
		}
		to, asked := readTo[p.RootID]
		if !asked {
			if to, err = chatReadUpTo(by, p.ChannelID, p.RootID); err != nil {
				return nil, err
			}
			readTo[p.RootID] = to
		}
		if view.New = p.Seq > to; !view.New {
			continue
		}
		for _, m := range mentions[p.ID] {
			if m.Participant == by.ID || m.Participant == db.ChatEveryone {
				delete(out, p.ID)
			}
		}
	}
	return out, nil
}

// chatReadUpTo is the number up to which nothing in the thread is new for the caller.
func chatReadUpTo(by chatseam.Caller, channelID, root string) (int64, error) {
	const all = 1<<63 - 1
	if by.Operator() {
		// Without a mark the operator was never in it, and the page says nothing of new posts.
		seq, err := db.ChatThreadReadSeq(by.ID, channelID, root)
		if seq == 0 {
			seq = all
		}
		return seq, err
	}
	unseen, err := db.ChatUnseenIn(by.ID, channelID, root, 0)
	if unseen.Posts == 0 {
		return all, err
	}
	return unseen.After, err
}

// chatStillAsks: the post is a question that waits for its answer.
func chatStillAsks(p chatPostJSON) bool {
	if p.Asked == nil || p.Asked.Ended != nil {
		return false
	}
	if p.Choices != nil {
		return p.Choices.Answer == ""
	}
	return !p.Asked.Words
}

// chatMayFold answers the request if the caller can't fold in the channel.
func chatMayFold(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel) bool {
	if c.ReadOnly() {
		writeChatError(w, db.ErrChatReadOnly)
		return false
	}
	return requireChatPost(w, r, by, c)
}

// handleChatFold folds the posts that a thread was made with in the thread that they came from, or
// unfolds them, for everybody.
func handleChatFold(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		// Thread is the new one, by any of its posts.
		Thread string `json:"thread"`
		Folded *bool  `json:"folded"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if body.Folded == nil {
		writeChatError(w, chatCopyRefused(http.StatusBadRequest, "invalid_arg", "folded is true or false"))
		return
	}
	p, _, err := resolveChatPost(r, by, body.Thread)
	if err != nil {
		writeChatError(w, err)
		return
	}
	root := p.Thread()
	from, err := db.ChatCopiedFrom(root)
	if err != nil {
		writeChatError(w, err)
		return
	}
	c, err := db.GetChatChannel(from)
	if err == nil {
		var can bool
		if can, err = chatReads(r, by, c); err == nil && !can {
			err = db.ErrChatChannelNotFound
		}
	}
	if errors.Is(err, db.ErrChatChannelNotFound) {
		err = chatCopyRefused(http.StatusNotFound, "not_found", "the posts of this thread were copied from a channel that is gone or that you can't read")
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if !chatMayFold(w, r, by, c) {
		return
	}
	changed, err := db.SetChatFold(root, by.ID, chatWriterName(by), *body.Folded)
	if err != nil {
		writeChatError(w, err)
		return
	}
	need.Audit.Detail(r, map[bool]string{true: "folded", false: "unfolded"}[*body.Folded])
	core.WriteJSON(w, http.StatusOK, map[string]any{"thread": root, "folded": *body.Folded, "changed": changed})
}
