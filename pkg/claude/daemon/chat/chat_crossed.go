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

// chatShownFor is how long it is remembered what an agent was shown.
const chatShownFor = 24 * time.Hour

// chatCrossings has for each agent and thread what it was shown and when it was held.
var chatCrossings = chatCrossingMemory{of: map[chatCrossingKey]chatCrossing{}}

// chatCrossingKey has the channel for a direct conversation, else the thread.
type chatCrossingKey struct{ agent, place string }

type chatCrossing struct {
	// shown is the seq up to which it was shown the posts, though a long one or the older
	// ones of many may still count as unread. It is not held or shown them again.
	shown int64
	at    time.Time
	// held is zero once its answer is sent.
	held time.Time
}

type chatCrossingMemory struct {
	mu sync.Mutex
	of map[chatCrossingKey]chatCrossing
}

func (m *chatCrossingMemory) get(agent, place string) (shown int64, held bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.of[chatCrossingKey{agent, place}]
	return c.shown, !c.held.IsZero() && core.NoticeNow().Sub(c.held) < chatHeldFor
}

// set notes that the agent was shown the posts, and whether its answer was held for them.
func (m *chatCrossingMemory) set(agent, place string, crossed *db.ChatCrossed, held bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := core.NoticeNow()
	maps.DeleteFunc(m.of, func(_ chatCrossingKey, c chatCrossing) bool { return now.Sub(c.at) >= chatShownFor })
	c := chatCrossing{shown: crossed.After, at: now}
	if n := len(crossed.Posts); n > 0 {
		c.shown = crossed.Posts[n-1].Seq
	}
	if held {
		c.held = now
	}
	m.of[chatCrossingKey{agent, place}] = c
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
	shown, held := chatCrossings.get(by.ID, cmp.Or(root, c.ID))
	return &db.ChatCrossed{After: shown, Hold: b.Crossed == chatCrossedHold && words && c.Kind != db.ChatDirect && !held}, nil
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
	shown, unread := []string{}, 0
	for i, p := range views {
		views[i] = chatShorten(p, chatCrossedChars)
		if views[i].LeftOut == 0 && !p.Cut {
			shown = append(shown, p.ID)
			if crossed.Unread[p.ID] {
				unread++
			}
		}
	}
	last := crossed.Posts[len(crossed.Posts)-1].Seq
	unseen, err := db.ChatUnseenIn(by.ID, c.ID, root, last+1)
	if err != nil {
		return nil, err
	}
	if err := db.SeenChatPosts(by.ID, shown); err != nil {
		return nil, err
	}
	if unseen.Posts == unread {
		// Nothing else is unread up to the last: no long post, no older one, no file without words.
		if err := db.SetChatRead(by.ID, db.ChatReading{ChannelID: c.ID, Thread: root, Seq: last}); err != nil {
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
	chatCrossings.set(by.ID, cmp.Or(root, c.ID), crossed, true)
	core.WriteJSON(w, http.StatusConflict, map[string]any{"code": "crossed", "crossed": view,
		"error": fmt.Sprintf("not sent: %d new %s in the thread since you last read it. Read it (tclaude agent chat thread %s) and send again if your answer still holds",
			crossed.Count, map[bool]string{true: "post", false: "posts"}[crossed.Count == 1], cmp.Or(root, c.ID))})
}
