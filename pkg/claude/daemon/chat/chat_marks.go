package chat

import (
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"sync"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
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
	// There is how many of these are on other machines, by the channel's id with its machine.
	There map[string]int `json:"there,omitempty"`
	// Unread is everything, direct messages included.
	Unread chatCountJSON `json:"unread"`
	// Groups are by name, without direct messages.
	Groups map[string]chatCountJSON `json:"groups,omitempty"`
	// Agents are by agent id.
	Agents map[string]chatAgentNewsJSON `json:"agents,omitempty"`
}

// chatNewsCache keeps what is new for the operator until something in the chat or a read mark
// changes: every open dashboard asks for the counts every other second, and each of its tabs for
// the channels after each change. Working it out costs by the length of the history.
type chatNewsCache struct {
	sync.Mutex
	marks    int64
	versions map[string]int64
	// unread is by channel, nil when it is not known. Those who get it change nothing in it.
	unread map[string]*db.ChatUnread
	// news is what the snapshot shows of unread, nil until it asks.
	news *chatNewsJSON
}

var chatNews chatNewsCache

// channels gives what is new by channel, in all of the operator's.
func (c *chatNewsCache) channels() (map[string]*db.ChatUnread, error) {
	c.Lock()
	defer c.Unlock()
	return c.current()
}

// current is channels for who holds the lock.
func (c *chatNewsCache) current() (map[string]*db.ChatUnread, error) {
	// Both before the counts, and the marks before the versions: what changes
	// meanwhile is counted the next time.
	marks := db.ChatReadChanges()
	versions, err := db.ChatOperatorVersions()
	if err == nil && c.unread != nil && c.marks == marks && maps.Equal(c.versions, versions) {
		return c.unread, nil
	}
	c.unread, c.news = nil, nil
	if err != nil {
		return nil, err
	}
	unread, err := chatUnreadOfOperator()
	if err != nil {
		return nil, err
	}
	c.marks, c.versions, c.unread = marks, versions, unread
	return unread, nil
}

// chatUnreadOfOperator works it out; a test counts how often.
var chatUnreadOfOperator = func() (map[string]*db.ChatUnread, error) { return db.ChatUnreadOf(db.ChatOperator, nil) }

// read gives the counts. When they cannot be read, the threads that wait for the
// operator (waiting) are all that is for them.
func (c *chatNewsCache) read(waiting int) chatNewsJSON {
	c.Lock()
	defer c.Unlock()
	unread, err := c.current()
	if err == nil && c.news != nil {
		return *c.news
	}
	var news db.ChatNews
	if err == nil {
		news, err = db.ChatNewsOf(db.ChatOperator, unread)
	}
	if err != nil {
		// What cannot be read shows no mark.
		slog.Debug("snapshot: counting what is new in the chat failed", "error", err)
		return chatNewsJSON{ForYou: waiting}
	}
	out := chatNewsJSON{ForYou: news.Total.Named + news.WaitsSeen, Unread: chatCountJSON(news.Total), Groups: map[string]chatCountJSON{}, Agents: map[string]chatAgentNewsJSON{}}
	for name, count := range news.Groups {
		out.Groups[name] = chatCountJSON(count)
	}
	for id, n := range news.Authors {
		out.Agents[id] = chatAgentNewsJSON{chatCountJSON: chatCountJSON(n.ChatCount), Channel: n.ChannelID, Thread: n.RootID, Post: n.Newest}
	}
	c.news = &out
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
func handleChatUnread(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if !by.Operator() {
		core.WriteError(w, http.StatusForbidden, "auth", "only the operator has read marks, for now")
		return
	}
	limit := chatUnreadRowsDefault
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > chatUnreadRowsMax {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", "limit must be between 1 and "+strconv.Itoa(chatUnreadRowsMax))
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
		core.WriteError(w, http.StatusNotFound, "not_found", "no such group")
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
			views[0] = chatShorten(views[0], chatUnreadBodyMax)
			views[0].Body, views[0].LeftOut = views[0].Body+"…", 0
		}
		rows = append(rows, chatUnreadRowJSON{Channel: c.ID, ChannelName: c.Name, Private: c.Private, Thread: p.RootID,
			Post: views[0], New: t.New, Named: t.Named, Waits: t.Waits})
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"rows": rows, "channels": channels, "main": mainID})
}
