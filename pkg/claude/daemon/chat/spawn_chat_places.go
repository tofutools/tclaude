package chat

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// handleChatPlaces lists where the task of an agent that the caller starts in the group can go,
// and where it goes when they do not say. It has only channels that the caller may post in, and
// the private ones only if they may let the agent in.
func handleChatPlaces(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if out, ok := chatPlacesAsked(w, r, by); ok {
		core.WriteJSON(w, http.StatusOK, out)
	}
}

// chatPlaceThreads is how many threads one answer has: few, the rest is for searching.
const chatPlaceThreads = 10

type chatPlaceThreadJSON struct {
	ID string `json:"id"`
	// Title is the thread's name, or the first line of its first post.
	Title   string `json:"title"`
	Channel string `json:"channel"`
}

// handleChatPlaceThreads lists the open threads that the task of a new agent in the group can go
// in, the newest first: those in the channels of handleChatPlaces whose title has all words of
// ?q=, or the one that has it as its id, also a done one.
func handleChatPlaceThreads(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	places, ok := chatPlacesAsked(w, r, by)
	if !ok {
		return
	}
	q := r.URL.Query().Get("q")
	if len(q) > chatSearchText {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "search for less: "+strconv.Itoa(chatSearchText)+" bytes at most")
		return
	}
	words, channels := strings.Fields(chatFold(q)), []string{}
	for _, p := range places.Places {
		// Posting alone does not let them read what the threads are called.
		c, err := db.GetChatChannel(p.ID)
		if err == nil && c != nil {
			ok, err = chatReads(r, by, c)
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		if c != nil && ok {
			channels = append(channels, p.ID)
		}
	}
	id := strings.TrimSpace(q)
	found, more, err := db.ChatThreadLines(channels, id, chatPlaceThreads, func(t db.ChatThreadLine) bool {
		line := chatFold(t.Line)
		return t.RootID == id || !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(line, word) })
	})
	if err != nil {
		writeChatError(w, err)
		return
	}
	threads := []chatPlaceThreadJSON{}
	for _, t := range found {
		threads = append(threads, chatPlaceThreadJSON{ID: t.RootID, Title: t.Line, Channel: t.ChannelID})
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"threads": threads, "more": more})
}

// chatPlacesAsked are the places of the group in the request. Without any it has answered.
func chatPlacesAsked(w http.ResponseWriter, r *http.Request, by chatseam.Caller) (out core.ChatPlacesJSON, ok bool) {
	name := r.URL.Query().Get("group")
	g, err := db.GetAgentGroupByName(name)
	if err != nil {
		writeChatError(w, err)
		return out, false
	}
	if g != nil {
		if out, err = chatPlacesOf(r, by, g, chatStartMay); err != nil {
			writeChatError(w, err)
			return out, false
		}
	}
	if g == nil || len(out.Places) == 0 && !by.Operator() {
		core.WriteError(w, http.StatusNotFound, "not_found", "no channel of group "+name+" that you can start a thread in")
		return out, false
	}
	return out, true
}

// chatPlacesOf are the places of the group for by. may is what decides on each.
func chatPlacesOf(r *http.Request, by chatseam.Caller, g *db.AgentGroup, may func(*http.Request, chatseam.Caller, core.ChatStartPlace) (bool, error)) (core.ChatPlacesJSON, error) {
	out := core.ChatPlacesJSON{Group: g.Name, Default: db.ChatStartNone, Places: []core.ChatPlaceJSON{}}
	groups := []*db.AgentGroup{g}
	links, err := db.ListAgentGroupLinks(g.ID, db.LinkOut)
	if err != nil {
		return out, err
	}
	for _, l := range links {
		to, err := db.GetAgentGroupByID(l.ToGroupID)
		if err != nil {
			return out, err
		}
		if to != nil && !to.IsArchived() && l.Channels {
			groups = append(groups, to)
		}
	}
	for i, of := range groups {
		channels, err := chatGroupChannels(of.ID, false)
		if err != nil {
			return out, err
		}
		for _, c := range channels {
			// What cannot be had is left out: the request would be refused.
			at, err := chatStartPlaceOf(r, by, g, &agentwire.SpawnRequest{ChatChannel: c.ID}, false)
			if err != nil {
				continue
			}
			if can, err := may(r, by, at); err != nil || !can {
				continue
			}
			out.Places = append(out.Places, core.ChatPlaceJSON{ID: c.ID, Address: chatAddress(c), Name: c.Name, Group: c.GroupName, Kind: c.Kind, Private: c.Private, Linked: i > 0})
		}
	}
	if at, err := chatStartPlaceOf(r, by, g, &agentwire.SpawnRequest{}, false); err != nil {
		out.Default = ""
	} else if at.Channel != nil {
		out.Default = ""
		for _, p := range out.Places {
			if p.ID == at.Channel.ID {
				out.Default = p.ID
			}
		}
	}
	return out, nil
}

// chatPlacesFor are the places for the operator of a linked machine, for its form: the channels
// that a link opens to them. It is nil where there are none.
func chatPlacesFor(by chatseam.Caller, g *db.AgentGroup) *core.ChatPlacesJSON {
	if !core.ChatEnabled() {
		return nil
	}
	out, err := chatPlacesOf(need.Who.StartAs(by), by, g, func(r *http.Request, by chatseam.Caller, at core.ChatStartPlace) (bool, error) {
		return chatStartMayThere(r, by, at, nil)
	})
	if err != nil || len(out.Places) == 0 {
		return nil
	}
	if out.Default == "" {
		// They cannot post in the group's own. Without a choice the agent gets the task itself.
		out.Default = db.ChatStartNone
	}
	return &out
}
