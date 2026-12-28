package chat

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// chatKeptJSON is what stays unread when all is marked: posts that name the caller.
type chatKeptJSON struct {
	Channel string `json:"channel"`
	Thread  string `json:"thread,omitempty"`
	Posts   int    `json:"posts"`
	// Read is the command that shows them.
	Read string `json:"read"`
}

// markChatRead marks a channel with the threads that the caller is in, one thread, or with
// neither all there is. It changes nothing in the mailbox, and no thread stops waiting
// for the caller, so that nobody misses a question by tidying up.
func markChatRead(w http.ResponseWriter, r *http.Request, by chatseam.Caller, channel, thread string) {
	if thread != "" {
		p, c, err := resolveChatPost(r, by, thread)
		if err == nil {
			err = db.SetChatRead(by.ID, db.ChatReading{ChannelID: c.ID, Thread: p.Thread(), Seq: c.LastSeq})
		}
		var unread []*db.ChatPost
		if err == nil {
			unread, _, err = db.ListChatUnread(r.Context(), by.ID, []string{c.ID}, 1000)
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		// The post that it starts at is one of the channel's, and read with those.
		left := []chatKeptJSON{}
		if slices.ContainsFunc(unread, func(u *db.ChatPost) bool { return u.ID == p.Thread() }) {
			address := chatChannelView(c, by).Address
			left = append(left, chatKeptJSON{Channel: address, Posts: 1, Read: fmt.Sprintf("tclaude agent chat history %s --unread", core.ChatShellArg(address))})
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{"thread": p.Thread(), "left": left})
		return
	}
	channels, err := chatChannelsToMark(r, by, channel)
	var kept []db.ChatKept
	if err == nil {
		kept, err = db.MarkChatRead(by.ID, channels, channel == "")
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	left := []chatKeptJSON{}
	for _, k := range kept {
		c, err := db.GetChatChannel(k.ChannelID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		address := chatChannelView(c, by).Address
		row := chatKeptJSON{Channel: address, Thread: k.RootID, Posts: k.Posts, Read: fmt.Sprintf("tclaude agent chat history %s --unread", core.ChatShellArg(address))}
		if k.RootID != "" {
			row.Read = fmt.Sprintf("tclaude agent chat thread %s --unread", k.RootID)
		}
		left = append(left, row)
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"left": left})
}

func chatChannelsToMark(r *http.Request, by chatseam.Caller, one string) ([]*db.ChatChannel, error) {
	if one != "" {
		c, err := resolveChatChannel(r, by, one, false)
		return []*db.ChatChannel{c}, err
	}
	ids, err := chatReadableIDs(by.ID)
	if err == nil && by.Operator() {
		ids, err = db.ListChatOperatorChannels(false)
	}
	var muted map[string]db.ChatMute
	var direct map[string]db.ChatDirectRow
	if err == nil && by.Operator() {
		// What came in a muted one is to be new after it, and in a closed one when it is back.
		if muted, err = db.ChatMutedChannels(); err == nil {
			direct, err = db.ChatDirectRows(by.ID, nil)
		}
	}
	var out []*db.ChatChannel
	for _, id := range ids {
		if _, ok := muted[id]; ok || direct[id].Closed {
			continue
		}
		c, err := db.GetChatChannel(id)
		if err != nil {
			return nil, err
		}
		if !c.ReadOnly() {
			out = append(out, c)
		}
	}
	return out, err
}
