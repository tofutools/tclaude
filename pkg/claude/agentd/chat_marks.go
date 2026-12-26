package agentd

import (
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The chat's marks outside its own tab: on the groups and the agents' rows, and
// the line in Messages. The dashboard gets them with its snapshot, because the
// Chat tab asks for nothing while it is hidden.

type chatCountJSON struct {
	Posts int `json:"posts"`
	Named int `json:"named"`
}

// chatAgentNewsJSON is what is new from one agent, with their newest such post
// for a click; Thread is the one it is an answer in.
type chatAgentNewsJSON struct {
	chatCountJSON
	Channel string `json:"channel"`
	Thread  string `json:"thread,omitempty"`
	Post    string `json:"post"`
}

type chatNewsJSON struct {
	// ForYou is the number on the Chat tab: what names the operator and is new, and the
	// threads that wait for them, each once.
	ForYou int `json:"for_you"`
	// Unread is everything, direct messages included.
	Unread chatCountJSON `json:"unread"`
	// Groups are by name, without direct messages.
	Groups map[string]chatCountJSON `json:"groups,omitempty"`
	// Agents are by agent id.
	Agents map[string]chatAgentNewsJSON `json:"agents,omitempty"`
}

// chatNewsCache keeps the counts until something in the chat or a read mark
// changes: every open dashboard asks for them every other second.
type chatNewsCache struct {
	sync.Mutex
	known    bool
	marks    int64
	waiting  int
	versions map[string]int64
	news     chatNewsJSON
}

var chatNews chatNewsCache

// read gives the counts. waiting is how many threads wait for the operator: that
// changes without a version when a group is archived.
func (c *chatNewsCache) read(waiting int) chatNewsJSON {
	c.Lock()
	defer c.Unlock()
	// Both before the counts, and the marks before the versions: what changes
	// meanwhile is counted the next time.
	marks := db.ChatReadChanges()
	versions, err := db.ChatOperatorVersions()
	if err == nil && c.known && c.marks == marks && c.waiting == waiting && maps.Equal(c.versions, versions) {
		return c.news
	}
	var news db.ChatNews
	if err == nil {
		news, err = db.ChatNewsOf(db.ChatOperator)
	}
	if err != nil {
		// What cannot be read shows no mark, but what waits still counts.
		slog.Debug("snapshot: counting what is new in the chat failed", "error", err)
		c.known = false
		return chatNewsJSON{ForYou: waiting}
	}
	out := chatNewsJSON{ForYou: news.Total.Named + news.WaitsSeen, Unread: chatCountJSON(news.Total), Groups: map[string]chatCountJSON{}, Agents: map[string]chatAgentNewsJSON{}}
	for name, count := range news.Groups {
		out.Groups[name] = chatCountJSON(count)
	}
	for id, n := range news.Authors {
		out.Agents[id] = chatAgentNewsJSON{chatCountJSON: chatCountJSON(n.ChatCount), Channel: n.ChannelID, Thread: n.RootID, Post: n.Newest}
	}
	c.known, c.marks, c.waiting, c.versions, c.news = true, marks, waiting, versions, out
	return out
}

const (
	chatUnreadRowsDefault = 3
	chatUnreadRowsMax     = 20
	// chatUnreadBodyMax is how much of a post a row carries, in characters.
	chatUnreadBodyMax = 300
)

// chatUnreadRowJSON is a conversation with something new in it.
type chatUnreadRowJSON struct {
	Channel     string `json:"channel"`
	ChannelName string `json:"channel_name"`
	Private     bool   `json:"private,omitempty"`
	// Thread is the thread's id when Post is an answer in one.
	Thread string `json:"thread,omitempty"`
	// Post is the newest new one, one that names the operator before any other,
	// with the start of its text.
	Post chatPostJSON `json:"post"`
	// New is how many are new in the conversation.
	New   int  `json:"new"`
	Named bool `json:"named"`
	// Waits: the conversation waits for the operator to answer.
	Waits bool `json:"waits"`
}

type chatReadToJSON struct {
	Channel string `json:"channel"`
	Seq     int64  `json:"seq"`
}

// handleChatUnread lists what is new in a group's channels, for the small window
// on the group's mark: ?limit= conversations, and in `channels` every channel
// with something new and the number to mark it read up to; `main` is the
// group's main channel.
func handleChatUnread(w http.ResponseWriter, r *http.Request, by chatCaller) {
	if !by.operator() {
		writeError(w, http.StatusForbidden, "auth", "only the operator has read marks, for now")
		return
	}
	limit := chatUnreadRowsDefault
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > chatUnreadRowsMax {
			writeError(w, http.StatusBadRequest, "invalid_arg", "limit must be between 1 and "+strconv.Itoa(chatUnreadRowsMax))
			return
		}
		limit = n
	}
	name := r.URL.Query().Get("group")
	g, err := db.GetAgentGroupByName(name)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if g == nil {
		writeError(w, http.StatusNotFound, "not_found", "no such group")
		return
	}
	// The numbers before the posts: one that comes meanwhile stays new.
	marks, err := db.ChatNewChannels(by.ID, g.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	channels := []chatReadToJSON{}
	for _, m := range marks {
		channels = append(channels, chatReadToJSON{Channel: m.ID, Seq: m.LastSeq})
	}
	threads, err := db.ChatNewInGroup(by.ID, g.ID, limit)
	if err != nil {
		writeChatError(w, err)
		return
	}
	mainID := "" // an archived group may never have got one
	if main, err := db.ChatMainChannel(g.ID); err == nil {
		mainID = main.ID
	} else if !errors.Is(err, db.ErrChatChannelNotFound) {
		writeChatError(w, err)
		return
	}
	rows := []chatUnreadRowJSON{}
	for _, t := range threads {
		p, err := db.GetChatPost(t.PostID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		c, err := db.GetChatChannel(p.ChannelID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		views, err := chatPostViews(by, []*db.ChatPost{p})
		if err != nil {
			writeChatError(w, err)
			return
		}
		if text := []rune(views[0].Body); len(text) > chatUnreadBodyMax {
			views[0].Body = string(text[:chatUnreadBodyMax]) + "…"
		}
		rows = append(rows, chatUnreadRowJSON{Channel: c.ID, ChannelName: c.Name, Private: c.Private, Thread: p.RootID,
			Post: views[0], New: t.New, Named: t.Named, Waits: t.Waits})
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows, "channels": channels, "main": mainID})
}
