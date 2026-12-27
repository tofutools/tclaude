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
	places := []chatPlaceJSON{}
	groups := []*db.AgentGroup{g}
	if g != nil {
		links, err := db.ListAgentGroupLinks(g.ID, db.LinkOut)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, l := range links {
			to, err := db.GetAgentGroupByID(l.ToGroupID)
			if err != nil {
				writeChatError(w, err)
				return
			}
			if to != nil && !to.IsArchived() && l.Channels {
				groups = append(groups, to)
			}
		}
		for i, of := range groups {
			channels, err := chatGroupChannels(of.ID, false)
			if err != nil {
				writeChatError(w, err)
				return
			}
			for _, c := range channels {
				// What cannot be had is left out: the request would be refused.
				at, err := chatStartPlaceOf(r, by, g, &agent.SpawnRequest{ChatChannel: c.ID}, false)
				if err != nil {
					continue
				}
				if may, err := chatStartMay(r, by, at); err != nil || !may {
					continue
				}
				places = append(places, chatPlaceJSON{ID: c.ID, Address: chatAddress(c), Name: c.Name, Group: c.GroupName, Kind: c.Kind, Private: c.Private, Linked: i > 0})
			}
		}
	}
	if g == nil || len(places) == 0 && !by.operator() {
		writeError(w, http.StatusNotFound, "not_found", "no channel of group "+name+" that you can start a thread in")
		return
	}
	// The default is its id, "none", or "" for a channel that is not among them.
	standard := db.ChatStartNone
	if at, err := chatStartPlaceOf(r, by, g, &agent.SpawnRequest{}, false); err != nil {
		standard = ""
	} else if at.Channel != nil {
		standard = ""
		for _, p := range places {
			if p.ID == at.Channel.ID {
				standard = p.ID
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": g.Name, "default": standard, "places": places})
}
