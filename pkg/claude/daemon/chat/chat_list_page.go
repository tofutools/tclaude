package chat

import (
	"cmp"
	"math"
	"net/http"
	"slices"
	"strconv"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// What only grows in the list of channels: the operator's own direct messages, those between
// agents ("pairs", for the operator who reads along), and archived channels. The dashboard asks for
// as many as it shows, and is told in `totals` how many there are. Without a number all are there,
// as the CLI shows them.

const chatListAll = -1

type chatListAsked struct {
	// ?direct= the operator's own, the most recent first: also what is new, waits or is open, and
	// never fewer than chat.direct_shown.
	own int
	// ?pairs= those between agents, the newest post first. ?pairs_after= a channel's id asks for
	// the page after that one, and for nothing else.
	pairs      int
	pairsAfter string
	// ?archived_max= what can only be read, what was archived last first. ?archived_after= is as for pairs.
	archived      int
	archivedAfter string
	// ?open= is what is open: it is there wherever it stands. An id, or "dm:agt_…".
	open string
}

func chatListAskedFor(r *http.Request) (chatListAsked, error) {
	q := r.URL.Query()
	out := chatListAsked{pairsAfter: q.Get("pairs_after"), archivedAfter: q.Get("archived_after"), open: q.Get("open")}
	for name, to := range map[string]*int{"direct": &out.own, "pairs": &out.pairs, "archived_max": &out.archived} {
		*to = chatListAll
		if raw := q.Get(name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return out, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: name + " is a number, 0 or more"}
			}
			*to = n
		}
	}
	if out.own != chatListAll {
		cfg, _ := config.Load()
		if shown := cfg.ChatDirectShown(); shown == 0 {
			out.own = math.MaxInt
		} else {
			out.own = max(out.own, shown)
		}
	}
	return out, nil
}

func chatIsPair(members []db.ChatMember) bool {
	return !slices.ContainsFunc(members, func(m db.ChatMember) bool { return m.Participant == db.ChatOperator })
}

// direct leaves out the direct channels that weren't asked for.
func (a chatListAsked) direct(all []*db.ChatChannel, members map[string][]db.ChatMember, totals map[string]any) ([]*db.ChatChannel, error) {
	own := map[string]bool{} // which of the operator's are there
	if a.own != chatListAll {
		rows, err := db.ChatDirectRows(db.ChatOperator, nil)
		if err != nil {
			return nil, err
		}
		unread, err := chatNews.channels()
		if err != nil {
			return nil, err
		}
		recent := []db.ChatDirectRow{}
		listed := map[string]bool{}
		for _, c := range all {
			listed[c.ID] = true
		}
		for id, row := range rows {
			u := unread[id]
			own[id] = row.Waits || u != nil && (u.Named > 0 || u.Posts > 0)
			if listed[id] && !row.Closed {
				recent = append(recent, row)
			}
		}
		slices.SortFunc(recent, func(x, y db.ChatDirectRow) int {
			return cmp.Or(y.RecentAt.Compare(x.RecentAt), cmp.Compare(x.ChannelID, y.ChannelID))
		})
		for _, row := range recent[:min(a.own, len(recent))] {
			own[row.ChannelID] = true
		}
		totals["direct"] = len(recent)
	}
	pairs := 0
	out := []*db.ChatChannel{}
	for _, c := range all {
		is := members[c.ID]
		open := a.open != "" && (c.ID == a.open || "dm:"+chatOther(is, db.ChatOperator) == a.open)
		if chatIsPair(is) {
			if pairs++; a.pairs != chatListAll && pairs > a.pairs && !open {
				continue
			}
		} else if a.own != chatListAll && !own[c.ID] && !open {
			continue
		}
		out = append(out, c)
	}
	if a.pairs != chatListAll {
		totals["pairs"] = pairs
	}
	return out, nil
}

// archivedPage leaves out the archived channels that weren't asked for. withGroup is when the
// group of some was archived.
func (a chatListAsked) archivedPage(rows []chatChannelJSON, withGroup map[string]string, totals map[string]any) []chatChannelJSON {
	if a.archived == chatListAll {
		return rows
	}
	out, archived := []chatChannelJSON{}, []chatChannelJSON{}
	for _, c := range rows {
		if c.ReadOnly && c.Kind != db.ChatDirect {
			archived = append(archived, c)
		} else {
			out = append(out, c)
		}
	}
	at := func(c chatChannelJSON) string { return cmp.Or(c.ArchivedAt, withGroup[c.ID], c.CreatedAt) }
	slices.SortFunc(archived, func(x, y chatChannelJSON) int { return cmp.Or(cmp.Compare(at(y), at(x)), cmp.Compare(x.ID, y.ID)) })
	totals["archived"] = len(archived)
	archived = archived[slices.IndexFunc(archived, func(c chatChannelJSON) bool { return c.ID == a.archivedAfter })+1:]
	return append(out, archived[:min(a.archived, len(archived))]...)
}

// moreChatPairs answers with the page of pairs after one, and nothing else.
func moreChatPairs(w http.ResponseWriter, by chatseam.Caller, asked chatListAsked) {
	direct, err := db.ListChatDirectChannels()
	var members map[string][]db.ChatMember
	if err == nil {
		members, err = db.ListChatDirectMembers("")
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	pairs := slices.DeleteFunc(direct, func(c *db.ChatChannel) bool { return !chatIsPair(members[c.ID]) })
	there := len(pairs)
	// One that is gone since is before all of them: whoever asks has the first ones already.
	pairs = pairs[slices.IndexFunc(pairs, func(c *db.ChatChannel) bool { return c.ID == asked.pairsAfter })+1:]
	if asked.pairs != chatListAll {
		pairs = pairs[:min(asked.pairs, len(pairs))]
	}
	out := []chatChannelJSON{}
	for _, c := range pairs {
		out = append(out, chatChannelViewWith(c, by, members[c.ID], core.ChatParticipantName))
	}
	if err := addChatUnread(by, out); err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"channels": out, "totals": map[string]any{"pairs": there}})
}
