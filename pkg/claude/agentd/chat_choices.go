package agentd

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// chatChoicesJSON is on a question that gives options.
type chatChoicesJSON struct {
	Options   []db.ChatOption `json:"options"`
	Multi     bool            `json:"multi"`
	Recommend int             `json:"recommend,omitempty"`
	// Asked is the participant who can pick, and CanPick whether that is the reader and
	// a pick is taken now: the thread is not done, and nothing was asked in it since.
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

func chatChoicesView(by chatCaller, p *db.ChatPost) (*chatChoicesJSON, error) {
	if p.Choices == nil {
		return nil, nil
	}
	answer, open, err := db.ChatChoiceState(p)
	if err != nil {
		return nil, err
	}
	out := &chatChoicesJSON{Options: p.Choices.Options, Multi: p.Choices.Multi, Recommend: p.Choices.Recommend,
		Asked: p.Asks}
	if answer != nil {
		out.Picked, out.PickedBy, out.Answer = answer.Pick.Options, answer.Author, answer.ID
	}
	if open && by.ID == p.Asks {
		out.CanPick, err = chatTakesPick(by, p.ChannelID)
	}
	return out, err
}

// chatTakesPick: the channel can be written in, and the operator does not only read it
// along. An open channel that they left is theirs when it asks them.
func chatTakesPick(by chatCaller, channelID string) (bool, error) {
	c, err := db.GetChatChannel(channelID)
	if err != nil || c.ReadOnly() {
		return false, err
	}
	if !by.operator() || c.Kind != db.ChatDirect && !c.Private {
		return true, nil
	}
	in, err := db.ChatPlacesOf(by.ID)
	return err == nil && chatAlong(c, in) == "", err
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
func (b *chatPostBody) pick(by chatCaller, root string, retry bool) (*db.ChatPick, error) {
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

// chatOptionLines are the options of a question as an agent reads them, with the
// command that picks when it is the one asked; "" for a post without. target is what the
// command takes for the channel.
func chatOptionLines(p *db.ChatPost, reader, target string) string {
	if p.Choices == nil {
		return ""
	}
	var b strings.Builder
	for i, o := range p.Choices.Options {
		fmt.Fprintf(&b, "\n%d. %s", i+1, o.Label)
		if o.Descr != "" {
			b.WriteString(": " + o.Descr)
		}
		if p.Choices.Recommend == i+1 {
			b.WriteString(" (recommended)")
		}
	}
	if reader == "" || p.Asks != reader {
		return b.String()
	}
	several := ""
	if p.Choices.Multi {
		several = ", or several: --pick 1,2"
	}
	fmt.Fprintf(&b, "\nPick with: tclaude agent message %s --thread %s --pick 1%s. Or answer in words.", target, p.Thread(), several)
	return b.String()
}

// mailOptionLines are the options of a direct message that asks.
func mailOptionLines(m *db.AgentMessage) string {
	if m.Body == "" || m.ToAgent == "" || !chatEnabled() {
		return ""
	}
	p, err := db.ChatPostOfMessage(m.ID)
	if err != nil || p == nil {
		return ""
	}
	return chatOptionLines(p, m.ToAgent, "dm:"+p.Author)
}
