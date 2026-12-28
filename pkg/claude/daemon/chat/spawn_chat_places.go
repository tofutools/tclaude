package chat

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// handleChatPlaces lists where the task of an agent that the caller starts in the group can go,
// and where it goes when they do not say. It has only channels that the caller may post in, and
// the private ones only if they may let the agent in.
func handleChatPlaces(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	name := r.URL.Query().Get("group")
	g, err := db.GetAgentGroupByName(name)
	if err != nil {
		writeChatError(w, err)
		return
	}
	var out core.ChatPlacesJSON
	if g != nil {
		if out, err = chatPlacesOf(r, by, g, chatStartMay); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if g == nil || len(out.Places) == 0 && !by.Operator() {
		core.WriteError(w, http.StatusNotFound, "not_found", "no channel of group "+name+" that you can start a thread in")
		return
	}
	core.WriteJSON(w, http.StatusOK, out)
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
