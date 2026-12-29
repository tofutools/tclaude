package chat

import (
	"net/http"
	"strconv"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

const (
	chatThreadListDefault = 50
	chatThreadListMax     = 100
	// What a row shows of the first post and of the last answer, in characters.
	chatThreadListFirst = 500
	chatThreadListLast  = 200
)

// chatListedThreadJSON is a thread in the list of open or done ones.
type chatListedThreadJSON struct {
	chatThreadJSON
	// UpdatedByName is, in a done thread, who marked it.
	UpdatedByName string `json:"updated_by_name,omitempty"`
	// At is what the list is ordered by: the last answer, or the question without one,
	// and in a done thread when it was marked.
	At      string              `json:"at"`
	Channel chatChannelJSON     `json:"channel"`
	First   chatPostJSON        `json:"first"`
	Last    *chatLastAnswerJSON `json:"last,omitempty"`
	// Proposal is the answer that proposes the thread as done.
	Proposal *chatPostJSON `json:"proposal,omitempty"`
	// Mute is the operator's of the thread itself, only for them.
	Mute *chatMuteJSON `json:"mute,omitempty"`
}

type chatLastAnswerJSON struct {
	ID         string `json:"id"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	// IsCopy: it is a copy of somebody else's post, as AuthorName says.
	IsCopy      bool     `json:"is_copy,omitempty"`
	FromMachine string   `json:"from_machine,omitempty"`
	Outside     bool     `json:"outside,omitempty"`
	Body        string   `json:"body"`
	CreatedAt   string   `json:"created_at"`
	DeletedAt   string   `json:"deleted_at,omitempty"`
	Files       []string `json:"files,omitempty"`
}

// handleChatThreadList lists the open threads, with ?state=proposed those of them that are
// proposed as done, or with ?state=done the done ones, the
// newest first: those in ?channel=, or in all channels that the caller can read not only by a
// link. For the
// operator these are the ones they are in, and with ?along=1 the others too. ?before= is
// next of the page before. Read-only channels are among them. Open threads that the operator muted
// until a time are left out for them, unless ?muted_until=1; those muted for good are there, unless
// ?muted_for_good=0. muted has the numbers of both.
func handleChatThreadList(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	out, err := chatThreadList(r, by)
	if err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, out)
}

func chatThreadList(r *http.Request, by chatseam.Caller) (map[string]any, error) {
	q := r.URL.Query()
	invalid := func(message string) error {
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: message}
	}
	page := db.ChatThreadPage{Limit: chatThreadListDefault, Before: q.Get("before")}
	switch q.Get("state") {
	case "", "open":
	case "proposed":
		page.Proposed = true
	case "done":
		page.Done = true
	default:
		return nil, invalid("state is open, proposed or done")
	}
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > chatThreadListMax {
			return nil, invalid("limit is a number from 1 to " + strconv.Itoa(chatThreadListMax))
		}
		page.Limit = n
	}
	var err error
	if page.Channels, err = chatThreadListChannels(r, by, q.Get("channel"), q.Get("along") == "1"); err != nil {
		return nil, err
	}
	mine := by.Operator() && !page.Done
	if mine {
		page.NotLater, page.NotMuted = q.Get("muted_until") != "1", q.Get("muted_for_good") == "0"
	}
	threads, more, err := db.ListChatThreads(page)
	if err != nil {
		return nil, err
	}
	rows, err := chatListedThreads(by, threads)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"threads": rows, "more": more}
	if mine {
		later, forGood, err := db.ChatMutedThreads(page)
		if err != nil {
			return nil, err
		}
		out["muted"] = map[string]int{"until": later, "for_good": forGood}
	}
	if more {
		out["next"] = threads[len(threads)-1].Mark()
	}
	return out, nil
}

func chatThreadListChannels(r *http.Request, by chatseam.Caller, one string, along bool) ([]string, error) {
	if one != "" {
		c, err := resolveChatChannel(r, by, one, false)
		if err != nil {
			return nil, err
		}
		return []string{c.ID}, nil
	}
	if by.Operator() {
		return db.ListChatOperatorChannels(along)
	}
	readable, err := chatSearchChannels(r, by)
	if err == nil {
		readable, err = chatNotOnlyByLink(r, by, readable)
	}
	ids := []string{}
	for _, c := range readable {
		ids = append(ids, c.ID)
	}
	return ids, err
}

// chatProposalViews are the answers that propose one of the threads as done, by their ids.
func chatProposalViews(by chatseam.Caller, threads []db.ListedThread) (map[string]*chatPostJSON, error) {
	var posts []*db.ChatPost
	for _, t := range threads {
		if t.ProposedPost == "" || t.ProposedPost == t.RootID {
			continue
		}
		p, err := db.GetChatPost(t.ProposedPost)
		if err != nil {
			return nil, err
		}
		posts = append(posts, p)
	}
	views, err := chatPostViews(by, posts)
	out := map[string]*chatPostJSON{}
	for i := range views {
		short := chatShort(by, views[i], chatThreadListLast)
		out[views[i].ID] = &short
	}
	return out, err
}

func chatListedThreads(by chatseam.Caller, threads []db.ListedThread) ([]chatListedThreadJSON, error) {
	rows := []chatListedThreadJSON{}
	var firsts, lasts []*db.ChatPost
	for _, t := range threads {
		firsts = append(firsts, t.First)
		if t.Last != nil {
			lasts = append(lasts, t.Last)
		}
	}
	views, err := chatPostViews(by, firsts)
	if err != nil {
		return nil, err
	}
	proposals, err := chatProposalViews(by, threads)
	if err != nil {
		return nil, err
	}
	files, err := db.ChatFilesOf(lasts)
	if err != nil {
		return nil, err
	}
	var in db.ChatPlaces
	var mutes db.ChatLater
	if by.Operator() {
		if in, err = db.ChatPlacesOf(by.ID); err == nil {
			mutes, err = db.ReadChatLater()
		}
		if err != nil {
			return nil, err
		}
	}
	channels, names := map[string]chatChannelJSON{}, map[string]string{}
	for i, t := range threads {
		channel, ok := channels[t.ChannelID]
		if !ok {
			c, err := db.GetChatChannel(t.ChannelID)
			if err != nil {
				return nil, err
			}
			if channel = chatChannelView(c, by); by.Operator() {
				channel.Along = chatAlong(c, in)
			}
			channels[t.ChannelID] = channel
		}
		row := chatListedThreadJSON{chatThreadJSON: chatThreadView(t.ChatThread), At: core.Rfc3339(t.ListedAt), Channel: channel,
			First: chatShort(by, views[i], chatThreadListFirst), Proposal: proposals[t.ProposedPost]}
		if m := mutes.Thread(t.RootID); m != nil {
			row.Mute = new(chatMuteView(*m))
		}
		if t.Done {
			if _, ok := names[t.UpdatedBy]; !ok {
				names[t.UpdatedBy] = core.ChatParticipantName(t.UpdatedBy)
			}
			row.UpdatedByName = names[t.UpdatedBy]
		}
		if p := t.Last; p != nil {
			row.Last = &chatLastAnswerJSON{ID: p.ID, Author: p.Author, AuthorName: core.ChatShownAuthor(p), IsCopy: p.Copied != nil, FromMachine: core.ChatOperatorMachine(p), Outside: core.ChatFromOutside(p), Body: p.Body,
				CreatedAt: core.Rfc3339(p.CreatedAt), DeletedAt: core.Rfc3339(p.DeletedAt)}
			covers := false
			if !by.Agent() {
				row.Last.Body, covers = agentwire.ChatWithoutSpoilers(p.Body), agentwire.ChatCoversFiles(p.Body)
			}
			if text := []rune(row.Last.Body); len(text) > chatThreadListLast {
				row.Last.Body = string(text[:chatThreadListLast]) + "…"
			}
			for _, f := range files[p.ID] {
				if !covers {
					row.Last.Files = append(row.Last.Files, f.Filename)
				}
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}
