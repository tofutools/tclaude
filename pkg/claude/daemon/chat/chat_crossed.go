package chat

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Answers that cross. An agent answers in a thread in which others have written since it
// last read it: its command asks for the post to be held then, and shows those posts. It is
// held once; the next try goes through, whatever has come since, so that nobody is kept out
// of a busy thread. A direct message is never held, only shown what is new.

const (
	chatCrossedHold = "hold"
	chatCrossedShow = "show"
	// chatHeldFor is how long after it was held an agent's next try goes through.
	chatHeldFor = 10 * time.Minute
	// chatCrossedChars is how much of one of the posts is shown.
	chatCrossedChars = 2000
)

// chatHeld is when an agent was last held in a thread.
var chatHeld = chatHolds{at: map[chatHold]time.Time{}}

type chatHold struct{ agent, thread string }

type chatHolds struct {
	mu sync.Mutex
	at map[chatHold]time.Time
}

func (h *chatHolds) set(agent, thread string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := core.NoticeNow()
	maps.DeleteFunc(h.at, func(_ chatHold, at time.Time) bool { return now.Sub(at) >= chatHeldFor })
	h.at[chatHold{agent, thread}] = now
}

func (h *chatHolds) has(agent, thread string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	at, ok := h.at[chatHold{agent, thread}]
	return ok && core.NoticeNow().Sub(at) < chatHeldFor
}

// done: the answer is sent, and the next one can be held again.
func (h *chatHolds) done(agent, thread string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.at, chatHold{agent, thread})
}

// crossing is what to look for as the post is stored, nil for nothing.
func (b chatPostBody) crossing(by chatseam.Caller, c *db.ChatChannel, root string) (*db.ChatCrossed, error) {
	switch b.Crossed {
	case "":
		return nil, nil
	case chatCrossedHold, chatCrossedShow:
	default:
		return nil, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: "crossed is hold or show"}
	}
	if !by.Agent() || !by.Here() || root == "" && c.Kind != db.ChatDirect {
		return nil, nil
	}
	words := strings.TrimSpace(b.Body) != ""
	return &db.ChatCrossed{Hold: b.Crossed == chatCrossedHold && words && c.Kind != db.ChatDirect && !chatHeld.has(by.ID, root)}, nil
}

// chatCrossedJSON is what others wrote that the sender had not read.
type chatCrossedJSON struct {
	Count int            `json:"count"`
	Posts []chatPostJSON `json:"posts"`
	// Thread is "" in a direct conversation.
	Thread string `json:"thread,omitempty"`
}

// chatCrossedView is it for the sender, who has read then what it shows in full.
func chatCrossedView(by chatseam.Caller, c *db.ChatChannel, root string, crossed *db.ChatCrossed) (*chatCrossedJSON, error) {
	if crossed == nil || crossed.Count == 0 {
		return nil, nil
	}
	views, err := chatPostViews(by, crossed.Posts)
	if err != nil {
		return nil, err
	}
	shown := []string{}
	for i, p := range views {
		views[i] = chatShorten(p, chatCrossedChars)
		if views[i].LeftOut == 0 && !p.Cut {
			shown = append(shown, p.ID)
		}
	}
	if err := db.SeenChatPosts(by.ID, shown); err != nil {
		return nil, err
	}
	if len(shown) == crossed.Count {
		// Without a gap, so the mark can go up to the last.
		if err := db.SetChatRead(by.ID, db.ChatReading{ChannelID: c.ID, Thread: root, Seq: crossed.Posts[len(crossed.Posts)-1].Seq}); err != nil {
			return nil, err
		}
	}
	return &chatCrossedJSON{Count: crossed.Count, Posts: views, Thread: root}, nil
}

// writeChatHeld answers that the post was not sent.
func writeChatHeld(w http.ResponseWriter, by chatseam.Caller, c *db.ChatChannel, root string, crossed *db.ChatCrossed) {
	view, err := chatCrossedView(by, c, root, crossed)
	if err != nil {
		writeChatError(w, err)
		return
	}
	chatHeld.set(by.ID, root)
	core.WriteJSON(w, http.StatusConflict, map[string]any{"code": "crossed", "crossed": view,
		"error": fmt.Sprintf("not sent: %d new %s in the thread since you last read it. Read it (tclaude agent chat thread %s) and send again if your answer still holds",
			crossed.Count, map[bool]string{true: "post", false: "posts"}[crossed.Count == 1], cmp.Or(root, c.ID))})
}
