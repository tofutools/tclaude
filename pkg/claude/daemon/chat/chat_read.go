package chat

import (
	"cmp"
	"maps"
	"net/http"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// What is new in the chat for the reader (db.ChatUnread). The operator's page says
// what it showed (handleChatRead); an agent has read what its command printed.

// markChatPageRead marks what an agent got: the newest page is the channel as it
// is when opened, one that goes on from a post is read to its end, and one from the
// middle marks only its posts. What it was not shown is still sent to it.
func markChatPageRead(by chatseam.Caller, c *db.ChatChannel, rootID string, ask chatAsk, found chatPageFound) error {
	posts := found.posts
	if by.Operator() || !by.Here() {
		return nil
	}
	shown := []string{}
	if rootID != "" {
		shown = append(shown, rootID)
	}
	for _, p := range posts {
		if p.LeftOut == 0 {
			shown = append(shown, p.ID)
		}
	}
	middle := ask.filter != nil || ask.changes || ask.hasAround || ask.Before > 0 || !ask.since.IsZero()
	if !middle && ask.Forward && ask.After > 0 {
		// It goes on behind posts that were not seen.
		before, err := db.ChatUnseenIn(by.ID, c.ID, rootID, ask.After+1)
		if err != nil {
			return err
		}
		middle = before.Posts > 0
	}
	if err := db.SeenChatPosts(by.ID, shown); err != nil || middle || ask.unread && len(posts) == 0 {
		return err
	}
	in := db.ChatReading{ChannelID: c.ID, Thread: rootID}
	if len(posts) > 0 {
		in.Seq = posts[len(posts)-1].Seq
	} else if rootID != "" {
		// A thread that nobody has answered in shows its first post.
		first, err := db.GetChatPost(rootID)
		if err != nil {
			return err
		}
		in.Seq = first.Seq
	}
	if rootID == "" && !ask.Forward {
		in.Seq = c.LastSeq
	}
	return db.SetChatRead(by.ID, in)
}

// chatUnreadThreadsMax is how many threads a channel's row lists, the newest
// first. Named counts all.
const chatUnreadThreadsMax = 50

type chatUnreadJSON struct {
	// Posts is what is new since the channel was last open.
	Posts int `json:"posts"`
	// Named name or ask the reader, or answer in the operator's thread, and were not seen yet.
	Named int `json:"named"`
	// Threads are where those are that came as an answer.
	Threads map[string]chatUnreadThreadJSON `json:"threads,omitempty"`
	// Quiet are the operator's done threads with something that they have not seen: no
	// number counts it.
	Quiet map[string]chatUnreadThreadJSON `json:"quiet,omitempty"`
}

type chatUnreadThreadJSON struct {
	Named   int   `json:"named"`
	ReadSeq int64 `json:"read_seq"`
	// LastSeq is the newest of them.
	LastSeq int64 `json:"last_seq"`
	// Seq is the thread's first post, for a page that hasn't loaded it.
	Seq int64 `json:"seq"`
}

// addChatUnread adds to the channels' rows how many threads are open and what is new, or that
// the operator is not in them.
func addChatUnread(by chatseam.Caller, rows []chatChannelJSON) error {
	only := []string{}
	for _, c := range rows {
		only = append(only, c.ID)
	}
	var unread map[string]*db.ChatUnread
	var err error
	if by.Operator() {
		unread, err = chatNews.channels()
	} else if by.Here() {
		unread, err = db.ChatUnreadOf(by.ID, only)
	}
	if err != nil {
		return err
	}
	threads, err := db.ChatOpenThreads(only)
	if err != nil {
		return err
	}
	var in db.ChatPlaces
	var muted map[string]db.ChatMute
	var direct map[string]db.ChatDirectRow
	if by.Operator() {
		if in, err = db.ChatPlacesOf(by.ID); err != nil {
			return err
		}
		if muted, err = db.ChatMutedChannels(); err != nil {
			return err
		}
		if direct, err = db.ChatDirectRows(by.ID, only); err != nil {
			return err
		}
	}
	for i := range rows {
		rows[i].OpenThreads = threads[rows[i].ID]
		// An agent's list has only what it can read.
		if by.Operator() {
			rows[i].Along = chatAlongRow(rows[i], in)
			if m, ok := muted[rows[i].ID]; ok {
				rows[i].Mute = new(chatMuteView(m))
			}
			if d, ok := direct[rows[i].ID]; ok {
				rows[i].Closed, rows[i].RecentAt, rows[i].Waits = d.Closed, core.Rfc3339(d.RecentAt), d.Waits
			}
		}
		if rows[i].Along != "" || !by.Here() {
			continue
		}
		u := unread[rows[i].ID]
		if u == nil {
			u = &db.ChatUnread{}
		}
		rows[i].ReadSeq = &u.ReadSeq
		if u.Named == 0 && (u.Posts == 0 && len(u.Quiet) == 0 || rows[i].ByLink != "") {
			continue
		}
		if rows[i].ByLink != "" {
			// Of the rest it is not told.
			u.Posts, u.Quiet = u.Named, nil
			maps.DeleteFunc(u.Threads, func(_ string, t db.ChatUnreadThread) bool { return t.Named == 0 })
		}
		rows[i].Unread = &chatUnreadJSON{Posts: u.Posts, Named: u.Named, Threads: chatUnreadThreads(u.Threads), Quiet: chatUnreadThreads(u.Quiet)}
	}
	return nil
}

func chatUnreadThreads(threads map[string]db.ChatUnreadThread) map[string]chatUnreadThreadJSON {
	out := map[string]chatUnreadThreadJSON{}
	newest := slices.SortedFunc(maps.Keys(threads), func(a, b string) int { return cmp.Compare(threads[b].LastSeq, threads[a].LastSeq) })
	for _, id := range newest[:min(len(newest), chatUnreadThreadsMax)] {
		t := threads[id]
		out[id] = chatUnreadThreadJSON{Named: t.Named, ReadSeq: t.ReadSeq, LastSeq: t.LastSeq, Seq: t.Seq}
	}
	return out
}

// chatAlong is chatChannelJSON.Along: how the operator, who is in those places,
// reads the channel along, or "" when they are in it.
func chatAlong(c *db.ChatChannel, in db.ChatPlaces) string {
	return chatAlongRow(chatChannelJSON{ID: c.ID, Kind: c.Kind, Private: c.Private}, in)
}

func chatAlongRow(c chatChannelJSON, in db.ChatPlaces) string {
	switch {
	case in.Left[c.ID]:
		return "left"
	case in.Stored[c.ID] || !c.Private:
		return ""
	case c.Kind == db.ChatDirect:
		return "direct"
	}
	return "private"
}

// chatReadableIDs lists the open channels and direct messages that the agent can read and
// that have posts, without those that it reads only by a link: all that is new there is not
// for it. The operator's are nil, for all.
func chatReadableIDs(id string) ([]string, error) {
	if id == db.ChatOperator {
		return nil, nil
	}
	out := []string{}
	by, err := chatseam.AgentHereByID(id)
	if err != nil || !by.Agent() {
		return out, err
	}
	r := need.Who.AskAs(by.Conv)
	groups, err := chatListedGroups(r, by)
	if err != nil {
		return nil, err
	}
	channels, err := db.ListChatChannelsOf(id, true)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if g.IsArchived() {
			continue
		}
		in, err := chatGroupChannels(g.ID, false)
		if err != nil {
			return nil, err
		}
		channels = append(channels, in...)
	}
	ungrouped, err := db.ListChatUngroupedChannels(false)
	if err != nil {
		return nil, err
	}
	channels = slices.DeleteFunc(append(channels, ungrouped...), func(c *db.ChatChannel) bool { return c.LastSeq == 0 })
	if channels, err = chatReadable(r, by, channels); err == nil {
		channels, err = chatNotOnlyByLink(r, by, channels)
	}
	if err != nil {
		return nil, err
	}
	for _, c := range channels {
		out = append(out, c.ID)
	}
	return out, nil
}

func chatChannelWithUnread(c *db.ChatChannel, by chatseam.Caller) (chatChannelJSON, error) {
	rows := []chatChannelJSON{chatChannelView(c, by)}
	err := addChatUnread(by, rows)
	return rows[0], err
}

// handleChatRead marks how far the operator has read.
func handleChatRead(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		// Channel was open, and showed the posts up to Seq, or all there are.
		Channel string `json:"channel"`
		Seq     *int64 `json:"seq"`
		// All: every thread of the channel is read too.
		All bool `json:"all"`
		// Post was seen: in its thread for an answer, else in the channel. With
		// Unread, it and what follows it was not.
		Post   string `json:"post"`
		Unread bool   `json:"unread"`
		// Thread is any post of a thread that is read to its end.
		Thread string `json:"thread"`
		// Everything: all channels and threads, but for what names the caller and was
		// not seen.
		Everything bool `json:"everything"`
		// Posts on other machines were shown to the operator.
		Posts []string `json:"posts"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if len(body.Posts) > 0 {
		if body.Channel != "" || body.Post != "" || body.Thread != "" || body.Seq != nil || body.All || body.Unread || body.Everything {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send posts alone")
			return
		}
		if n, ok := dropChatPostsThere(w, by, body.Posts, false); ok {
			core.WriteJSON(w, http.StatusOK, map[string]any{"changed": n > 0})
		}
		return
	}
	if body.Everything || body.Thread != "" || !by.Operator() {
		one := 0
		for _, given := range []bool{body.Everything, body.Thread != "", body.Channel != ""} {
			if given {
				one++
			}
		}
		if one != 1 || body.Post != "" || body.Seq != nil || body.Unread {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send a channel, a thread or everything")
			return
		}
		markChatRead(w, r, by, body.Channel, body.Thread)
		return
	}
	if (body.Post != "") == (body.Channel != "") || body.Post != "" && (body.All || body.Seq != nil) || body.Channel != "" && body.Unread {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send a post, with unread or without, or a channel, with seq and all or without")
		return
	}
	var c *db.ChatChannel
	var err error
	var in db.ChatReading
	if body.Post != "" {
		var p *db.ChatPost
		if p, c, err = resolveChatPost(r, by, body.Post); err == nil {
			in = db.ChatReading{Thread: p.RootID, Seq: p.Seq, Back: body.Unread}
			if body.Unread {
				in.Seq--
			}
		}
	} else if c, err = resolveChatChannel(r, by, body.Channel, false); err == nil {
		in = db.ChatReading{Seq: c.LastSeq, Threads: body.All}
		if body.Seq != nil {
			in.Seq = *body.Seq
		}
	}
	if err == nil {
		in.ChannelID = c.ID
		err = db.SetChatRead(by.ID, in)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	view, err := chatChannelWithUnread(c, by)
	if err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"channel": view})
}
