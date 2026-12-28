package chat

import (
	"fmt"
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// The chat in a group's export, and deleting it with the group. A group's file takes
// its open channels as far as the caller can read them, and none of its private
// channels, direct messages or files.

// groupChatForExport returns what the export takes of the group's chat, nil for nothing,
// and what to say about it. Without the chat, and for another machine, it says nothing.
func groupChatForExport(r *http.Request, g *db.AgentGroup) (*groupexport.Chat, string, error) {
	if !core.ChatEnabled() || need.Who.FromPeerNode(r) {
		return nil, "", nil
	}
	if core.QueryFalse(r.URL.Query().Get("chat")) {
		return nil, "left out", nil
	}
	by, err := need.Who.CallerOf(r)
	if err != nil || !by.Here() {
		return nil, "", err
	}
	all, err := db.ListChatGroupChannels(g.ID, true)
	if err != nil {
		return nil, "", err
	}
	var open []*db.ChatChannel
	private := 0
	for _, c := range all {
		if c.Private {
			private++
			continue
		}
		reads, err := chatReads(r, by, c)
		if err != nil {
			return nil, "", err
		}
		if reads {
			open = append(open, c)
		}
	}
	chat, err := db.CollectGroupChat(g.ID, open)
	if err != nil {
		return nil, "", err
	}
	if by.Operator() {
		chat.LeftOut.PrivateChannels = private
	} else {
		chat.LeftOut.Unreadable = true
	}
	said := chat.Summary()
	if len(chat.Channels) == 0 {
		return nil, said, nil
	}
	return chat, said, nil
}

// settleImportChat checks the chat that a file brings, or takes it out and says why.
func settleImportChat(exp *groupexport.Export, without, fromPeer bool) (warnings []string, err error) {
	if exp.Chat == nil {
		return nil, nil
	}
	why := ""
	switch {
	case without:
		exp.Chat = nil
		return nil, nil
	case fromPeer:
		why = "the chat cannot be reached from another machine"
	case !core.ChatEnabled():
		why = "the chat is off here (features.chat)"
	default:
		if err := db.CheckGroupChat(exp.Chat); err != nil {
			return nil, fmt.Errorf("the file's chat: %w", err)
		}
		dropOperatorNames(exp.Chat)
		return nil, nil
	}
	warnings = []string{fmt.Sprintf("the file's chat (%s) is left out: %s", exp.Chat.Holds(), why)}
	exp.Chat = nil
	return warnings, nil
}

// dropOperatorNames takes a name out that passes for the operator's, where the file gives it
// to somebody else. They are shown by their id.
func dropOperatorNames(chat *groupexport.Chat) {
	drop := func(id string, name *string) {
		if id != db.ChatOperator && id != db.ChatImportedOperator && agentwire.PassesForOperator(*name) {
			*name = ""
		}
	}
	for _, c := range chat.Channels {
		for i := range c.Posts {
			p := &c.Posts[i]
			drop(p.Author, &p.AuthorName)
			if p.Copied != nil {
				drop(p.Copied.Author, &p.Copied.AuthorName)
			}
			if p.StartedFor != nil {
				drop(p.StartedFor.ID, &p.StartedFor.Name)
			}
			for j := range p.Mentions {
				drop(p.Mentions[j].ID, &p.Mentions[j].Name)
			}
			for j := range p.Reactions {
				drop(p.Reactions[j].ID, &p.Reactions[j].Name)
			}
		}
	}
}

// requireChatDelete lets only this machine's operator delete a group's chat: it has
// posts of the operator and of agents outside the group.
func requireChatDelete(w http.ResponseWriter, r *http.Request) bool {
	if need.Who.FromPeerNode(r) {
		core.WriteError(w, http.StatusForbidden, "chat_local", "the chat cannot be reached from another machine")
		return false
	}
	return need.Rights.RequireHuman(w, r, "delete a group's chat")
}

// handleGroupChatCounts serves how much deleting the group's chat would delete.
func handleGroupChatCounts(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) {
	if !requireChatDelete(w, r) {
		return
	}
	n, err := db.CountGroupChat(g.ID)
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	core.WriteJSON(w, http.StatusOK, n)
}
