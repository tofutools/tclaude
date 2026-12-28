package chat

import (
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
)

// chatChoicesJSON is on a question that gives options.
type chatChoicesJSON struct {
	Options   []db.ChatOption `json:"options"`
	Multi     bool            `json:"multi"`
	Recommend int             `json:"recommend,omitempty"`
	// Asked is the participant who can pick. CanPick: that is the reader, the thread is
	// not done, and nothing was asked in it since. The post's version rises with these
	// and not with the channel's state, so whether one can write there is not in it.
	Asked   string `json:"asked"`
	CanPick bool   `json:"can_pick"`
	// Picked are the numbers that count, from 1, PickedBy is who picked them, and Answer
	// the post that did.
	Picked   []int  `json:"picked,omitempty"`
	PickedBy string `json:"picked_by,omitempty"`
	Answer   string `json:"answer,omitempty"`
}

// chatPickJSON is on an answer that picks.
type chatPickJSON struct {
	db.ChatPick
	// Words are the post's text without the line that says what was picked.
	Words string `json:"words"`
}

// choices returns the options that the sender gives, nil for none.
func (b *chatPostBody) choices() (*db.ChatChoices, error) {
	if len(b.Options) == 0 {
		if b.Multi || b.Recommend != 0 {
			return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "multi and recommend go with options"}
		}
		return nil, nil
	}
	return &db.ChatChoices{Options: b.Options, Multi: b.Multi, Recommend: b.Recommend}, nil
}

// pick returns what the sender picks in the thread that starts at root, nil for
// nothing. A retry gets what tells it from another post.
func (b *chatPostBody) pick(by chatseam.Caller, root string, retry bool) (*db.ChatPick, error) {
	refuse := ""
	switch {
	case len(b.Pick) == 0 && b.Question == "":
		return nil, nil
	case len(b.Pick) == 0:
		refuse = "question goes with pick"
	case root == "":
		refuse = "pick goes with the thread of the question"
	}
	if refuse != "" {
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: refuse}
	}
	words := strings.TrimSpace(b.Body)
	if retry {
		return &db.ChatPick{Options: b.Pick, Words: words}, nil
	}
	return db.ChatPickFor(root, by.ID, b.Question, b.Pick, words)
}
