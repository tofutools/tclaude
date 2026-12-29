package chat

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// The filter at the top of a channel (docs/chat-reference.md "Filter", db/chat_filter.go).

var chatFilterParams = []string{"q", "by", "from_time", "to_time", "open", "done_since", "files", "for_me", "new_after", "not_muted_until"}

// chatFilterJSON is what a filtered page says of the whole channel.
type chatFilterJSON struct {
	// Matched and Total are the channel's own posts, without notices.
	Matched int `json:"matched"`
	Total   int `json:"total"`
	// HiddenNew are the posts and answers that the operator has not read, in threads that do
	// not fit. HiddenNewFrom is the number of the first: the channel is not read from there on.
	HiddenNew     int   `json:"hidden_new"`
	HiddenNewFrom int64 `json:"hidden_new_from,omitempty"`
	// Whole: the last word was too short to stand for longer ones.
	Whole bool `json:"whole,omitempty"`
}

// chatFoundJSON is an answer for which a post is shown that does not fit itself.
type chatFoundJSON struct {
	Post       string `json:"post"`
	Seq        int64  `json:"seq"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	// IsCopy: it is a copy of somebody else's post, as AuthorName says.
	IsCopy      bool           `json:"is_copy,omitempty"`
	FromMachine string         `json:"from_machine,omitempty"`
	Outside     bool           `json:"outside,omitempty"`
	CreatedAt   string         `json:"created_at"`
	Piece       []db.ChatPiece `json:"piece"`
}

// chatFiltered are the posts of a channel that fit a request's filter.
type chatFiltered struct {
	db.ChatFilter
	fit   db.ChatMatches
	total int
	// until is when the search is stopped.
	until time.Time
}

func chatFiltering(q url.Values) bool {
	return slices.ContainsFunc(chatFilterParams, func(name string) bool { return q.Get(name) != "" })
}

// chatFilterOf applies the filter of the request, nil without one.
func chatFilterOf(r *http.Request, by chatseam.Caller, c *db.ChatChannel, rootID string) (*chatFiltered, error) {
	q := r.URL.Query()
	if !chatFiltering(q) {
		return nil, nil
	}
	bad := func(message string) error {
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: message}
	}
	switch {
	case rootID != "":
		return nil, bad("a thread is not filtered, only a channel")
	case q.Has("notices") || q.Has("unread"):
		return nil, bad("a filter leaves notices out, and goes with neither notices nor unread")
	case len(q.Get("q")) > chatSearchText:
		return nil, bad("search for less: " + strconv.Itoa(chatSearchText) + " bytes at most")
	}
	out := &chatFiltered{}
	f := &out.ChatFilter
	f.Text, f.Reader = q.Get("q"), by.ID
	var err error
	if f.Since, err = chatFilterTime(q, "from_time"); err != nil {
		return nil, err
	}
	if f.Until, err = chatFilterTime(q, "to_time"); err != nil {
		return nil, err
	}
	if f.DoneSince, err = chatFilterTime(q, "done_since"); err != nil {
		return nil, err
	}
	for name, into := range map[string]*bool{"open": &f.Open, "files": &f.Files, "for_me": &f.ForMe, "not_muted_until": &f.NotLater} {
		if s := q.Get(name); s != "" {
			if *into, err = strconv.ParseBool(s); err != nil {
				return nil, bad(name + " is 1 or left out")
			}
		}
	}
	if f.NotLater && !by.Operator() {
		return nil, bad("not_muted_until is the operator's: it goes by what they muted")
	}
	if s := q.Get("new_after"); s != "" {
		if f.NewAfter, err = strconv.ParseInt(s, 10, 64); err != nil || f.NewAfter < 0 {
			return nil, bad("new_after is a post's number")
		}
		f.HasNew = true
	}
	out.until = time.Now().Add(chatSearchTime(by))
	ctx, cancel := context.WithDeadline(r.Context(), out.until)
	defer cancel()
	if q.Get("by") != "" {
		if f.Authors, err = chatSearchAuthors(ctx, by, q.Get("by"), c.ID); errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, chatSearchStopped("")
		} else if err != nil {
			return nil, err
		}
	}
	out.fit, out.total, err = db.FilterChatChannel(ctx, c.ID, *f)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, chatSearchStopped("")
	}
	return out, err
}

func chatFilterTime(q url.Values, name string) (time.Time, error) {
	if q.Get(name) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, q.Get(name))
	if err != nil || t.Unix() <= 0 {
		return t, &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: name + " is a time as in 2026-12-26T09:00:00Z"}
	}
	return t, nil
}

func (f *chatFiltered) of(id string) (db.ChatMatch, bool) {
	i := slices.IndexFunc(f.fit, func(m db.ChatMatch) bool { return m.ID == id })
	if i < 0 {
		return db.ChatMatch{}, false
	}
	return f.fit[i], true
}

// view is what the page says of the filter. readSeq is up to where the operator read the
// channel, nil for an agent.
func (f *chatFiltered) view(by chatseam.Caller, c *db.ChatChannel, readSeq *int64) (chatFilterJSON, error) {
	out := chatFilterJSON{Matched: len(f.fit), Total: f.total}
	_, out.Whole = db.ChatSearchable(f.Text)
	if readSeq == nil {
		return out, nil
	}
	var err error
	out.HiddenNew, out.HiddenNewFrom, err = db.ChatHiddenNew(c.ID, by.ID, *readSeq, f.fit)
	return out, err
}

// addFound says of each post for which answer it is shown.
func (f *chatFiltered) addFound(parent context.Context, by chatseam.Caller, posts []chatPostJSON) error {
	var ids []string
	at := map[string]int{}
	for i, p := range posts {
		if m, _ := f.of(p.ID); m.Found != "" {
			ids, at[m.Found] = append(ids, m.Found), i
		}
	}
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := context.WithDeadline(parent, f.until)
	defer cancel()
	found, err := db.ChatFoundIn(ctx, ids, f.Text)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return chatSearchStopped("")
	}
	for _, hit := range found {
		p := hit.Post
		name, machine := chatAuthorFor(by, p)
		posts[at[p.ID]].Found = &chatFoundJSON{Post: p.ID, Seq: p.Seq, Author: p.Author, AuthorName: name, IsCopy: p.Copied != nil, FromMachine: machine, Outside: core.ChatFromOutside(p),
			CreatedAt: core.Rfc3339(p.CreatedAt), Piece: chatCopyPiece(by, p, hit.Piece)}
	}
	return err
}

// changes splits what changed into the posts that fit and the ids of those that do not.
func (f *chatFiltered) changes(posts []*db.ChatPost) (fit []*db.ChatPost, gone []string) {
	gone = []string{}
	for _, p := range posts {
		if _, ok := f.of(p.ID); ok {
			fit = append(fit, p)
		} else {
			gone = append(gone, p.ID)
		}
	}
	return fit, gone
}
