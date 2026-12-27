package agentd

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// chatPlaceJSON is a channel in which the task of a group's new agent can be a thread.
type chatPlaceJSON struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	Name    string `json:"name"`
	Group   string `json:"group,omitempty"`
	Kind    string `json:"kind"`
	Private bool   `json:"private,omitempty"`
	// Linked: it is another group's, which a link opens to this one.
	Linked bool `json:"linked,omitempty"`
}

// chatPlacesJSON are the channels of a group for the task of its new agent. Default is where it goes
// when nobody says: a channel's id, "none", or "" for a channel that is not among them.
type chatPlacesJSON struct {
	Group   string          `json:"group"`
	Default string          `json:"default"`
	Places  []chatPlaceJSON `json:"places"`
}

// handleChatPlaces lists where the task of an agent that the caller starts in the group can go,
// and where it goes when they do not say. It has only channels that the caller may post in, and
// the private ones only if they may let the agent in.
func handleChatPlaces(w http.ResponseWriter, r *http.Request, by chatCaller) {
	name := r.URL.Query().Get("group")
	g, err := db.GetAgentGroupByName(name)
	if err != nil {
		writeChatError(w, err)
		return
	}
	var out chatPlacesJSON
	if g != nil {
		if out, err = chatPlacesOf(r, by, g, chatStartMay); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if g == nil || len(out.Places) == 0 && !by.operator() {
		writeError(w, http.StatusNotFound, "not_found", "no channel of group "+name+" that you can start a thread in")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// chatPlacesOf are the places of the group for by. may is what decides on each.
func chatPlacesOf(r *http.Request, by chatCaller, g *db.AgentGroup, may func(*http.Request, chatCaller, chatStartPlace) (bool, error)) (chatPlacesJSON, error) {
	out := chatPlacesJSON{Group: g.Name, Default: db.ChatStartNone, Places: []chatPlaceJSON{}}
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
			at, err := chatStartPlaceOf(r, by, g, &agent.SpawnRequest{ChatChannel: c.ID}, false)
			if err != nil {
				continue
			}
			if can, err := may(r, by, at); err != nil || !can {
				continue
			}
			out.Places = append(out.Places, chatPlaceJSON{ID: c.ID, Address: chatAddress(c), Name: c.Name, Group: c.GroupName, Kind: c.Kind, Private: c.Private, Linked: i > 0})
		}
	}
	if at, err := chatStartPlaceOf(r, by, g, &agent.SpawnRequest{}, false); err != nil {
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
func chatPlacesFor(machine string, g *db.AgentGroup) *chatPlacesJSON {
	if !chatEnabled() || !chatMachinesOn() {
		return nil
	}
	by := operatorElsewhere(machine)
	out, err := chatPlacesOf(chatStartRequest(by), by, g, func(r *http.Request, by chatCaller, at chatStartPlace) (bool, error) {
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
