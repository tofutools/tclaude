package chat

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// chatAsk is which posts of a channel or thread a request asks for.
type chatAsk struct {
	db.ChatPostPage
	since, until time.Time
	// around is a post's number, to have what is before and after it.
	around    int64
	hasAround bool
	unread    bool
	// changes: what changed after the version changedAfter.
	changes      bool
	changedAfter int64
	// maxChars ends the page before its texts get longer together, 0 for no limit.
	maxChars int
	// filter has only the posts that fit it, nil for all.
	filter *chatFiltered
}

// chatAskOf reads the request. rootID is the thread, "" for the channel's own posts.
func chatAskOf(r *http.Request, c *db.ChatChannel, rootID string) (ask chatAsk, err error) {
	q := r.URL.Query()
	bad := func(message string) error {
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: message}
	}
	number := func(name, what string, into *int64) {
		if err != nil || !q.Has(name) {
			return
		}
		n, bads := strconv.ParseInt(q.Get(name), 10, 64)
		if bads != nil || n < 0 {
			err = bad(name + " is " + what)
			return
		}
		*into = n
	}
	at := func(name string, into *time.Time) {
		if err != nil || !q.Has(name) {
			return
		}
		t, bads := time.Parse(time.RFC3339Nano, q.Get(name))
		if bads != nil || t.Unix() <= 0 {
			err = bad(name + " is a time as in 2026-12-26T09:00:00Z")
			return
		}
		*into = t
	}
	limit, most := int64(chatPageDefault), int64(0)
	number("limit", "a number of posts", &limit)
	number("max_chars", "a number of characters", &most)
	number("before", "a post's number", &ask.Before)
	number("after", "a post's number", &ask.After)
	number("changed_after", "a channel's version", &ask.changedAfter)
	at("since", &ask.since)
	at("until", &ask.until)
	if err != nil {
		return ask, err
	}
	ask.Limit, ask.maxChars = int(min(max(limit, 1), chatPageMax)), int(min(most, 1<<30))
	ask.Notices = db.ChatNotices(q.Get("notices"))
	ask.changes, ask.unread, ask.hasAround = q.Has("changed_after"), q.Has("unread"), q.Has("around")
	ranged := q.Has("before") || q.Has("after") || q.Has("since") || q.Has("until")
	switch {
	case ask.changes && (ranged || ask.unread || ask.hasAround || q.Has("notices")):
		return ask, bad("changed_after goes with no other choice of posts")
	case ask.hasAround && (ranged || ask.unread), ask.unread && (ranged || q.Has("notices")):
		return ask, bad("around and unread go with no other choice of posts")
	}
	if ask.hasAround {
		if ask.around, err = chatAroundOf(q.Get("around"), c, rootID); err != nil {
			return ask, err
		}
	}
	// From the oldest on, unless the end is given or nothing is.
	ask.Forward = q.Has("after") || q.Has("since") && !q.Has("before") && !q.Has("until")
	if !ask.since.IsZero() {
		seq, err := db.ChatSeqBefore(c.ID, ask.since)
		if err != nil {
			return ask, err
		}
		ask.After = max(ask.After, seq)
	}
	if !ask.until.IsZero() {
		seq, err := db.ChatSeqBefore(c.ID, ask.until)
		if err != nil {
			return ask, err
		}
		if ask.Before == 0 || ask.Before > seq+1 {
			ask.Before = seq + 1
		}
	}
	return ask, nil
}

// chatAroundOf returns the number of the post that around= names. A channel shows an
// answer at the start of its thread.
func chatAroundOf(value string, c *db.ChatChannel, rootID string) (int64, error) {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
		return n, nil
	}
	p, in, err := findChatPost(value)
	if err != nil {
		return 0, err
	}
	if rootID == "" && p.RootID != "" {
		if p, err = db.GetChatPost(p.RootID); err != nil {
			return 0, err
		}
	}
	if in.ID != c.ID || rootID != "" && p.Thread() != rootID {
		return 0, chatNoPost(value)
	}
	return p.Seq, nil
}

// chatPageFound is a page. Older and Newer say whether there are more on that side, More
// whether there are in the direction and the range that was asked for.
type chatPageFound struct {
	posts              []chatPostJSON
	more, older, newer bool
}

// chatFind reads the page that ask describes.
func chatFind(by chatseam.Caller, ask chatAsk, c *db.ChatChannel, rootID string) (out chatPageFound, err error) {
	list := func(p db.ChatPostPage) ([]*db.ChatPost, error) {
		if ask.filter != nil {
			return ask.filter.fit.Posts(p)
		}
		p.Notices = ask.Notices
		if rootID != "" {
			return db.ListChatReplies(rootID, p)
		}
		return db.ListChatPosts(c.ID, p)
	}
	var posts []*db.ChatPost
	centre := 0
	if ask.hasAround {
		half := ask.Limit / 2
		if half > 0 {
			if posts, err = list(db.ChatPostPage{Before: ask.around, Limit: half}); err != nil {
				return out, err
			}
		}
		centre = len(posts)
		after, err := list(db.ChatPostPage{Forward: true, After: ask.around - 1, Limit: ask.Limit - half})
		if err != nil {
			return out, err
		}
		posts = append(posts, after...)
		centre = min(centre, max(0, len(posts)-1))
	} else {
		// One more than asked for tells whether there is another page.
		page := ask.ChatPostPage
		page.Limit++
		if posts, err = list(page); err != nil {
			return out, err
		}
		if out.more = len(posts) > ask.Limit; out.more && ask.Forward {
			posts = posts[:ask.Limit]
		} else if out.more {
			posts = posts[1:]
		}
		if !ask.Forward {
			centre = max(0, len(posts)-1)
		}
	}
	if out.posts, err = chatPostViews(by, posts); err != nil {
		return out, err
	}
	n := len(out.posts)
	out.posts = chatFit(out.posts, centre, ask.maxChars)
	out.more = out.more || len(out.posts) < n
	// Without a post the page is between After and Before.
	first, last := ask.After+1, ask.Before-1
	if ask.Before == 0 {
		last = c.LastSeq
	}
	if len(out.posts) > 0 {
		first, last = out.posts[0].Seq, out.posts[len(out.posts)-1].Seq
	}
	if first > 1 {
		older, err := list(db.ChatPostPage{Before: first, Limit: 1})
		if err != nil {
			return out, err
		}
		out.older = len(older) > 0
	}
	newer, err := list(db.ChatPostPage{Forward: true, After: last, Limit: 1})
	out.newer = len(newer) > 0
	return out, err
}

// chatFit leaves out posts until the texts have at most most characters together: those
// furthest from the one at keep, which is shortened when it alone is too long.
func chatFit(posts []chatPostJSON, keep, most int) []chatPostJSON {
	if most <= 0 || len(posts) == 0 {
		return posts
	}
	size := func(i int) int { return len([]rune(posts[i].Body)) + len([]rune(posts[i].Title)) }
	total := size(keep)
	if total > most {
		posts[keep] = chatShorten(posts[keep], most)
		return posts[keep : keep+1]
	}
	from, to := keep, keep+1
	for older, newer := true, true; older || newer; {
		if newer = newer && to < len(posts) && total+size(to) <= most; newer {
			total += size(to)
			to++
		}
		if older = older && from > 0 && total+size(from-1) <= most; older {
			from--
			total += size(from)
		}
	}
	return posts[from:to]
}

// chatShort is a post in a list of others, for its beginning. What it covers is left out, but not
// for an agent, which reads what was written.
func chatShort(by chatseam.Caller, p chatPostJSON, most int) chatPostJSON {
	if !by.Agent() {
		if agentwire.ChatCoversFiles(p.Body) {
			p.Files = nil
		}
		if body := agentwire.ChatWithoutSpoilers(p.Body); body != p.Body {
			// The links have their places in the text as it was.
			p.Body, p.FileLinks = body, nil
		}
	}
	return chatShorten(p, most)
}

func chatShorten(p chatPostJSON, most int) chatPostJSON {
	if body := []rune(p.Body); most > 0 && len(body) > most {
		// Covered words that are cut in two would be open.
		for _, s := range agentwire.ChatSpoilers(p.Body) {
			if from := utf8.RuneCountInString(p.Body[:s.From]); !s.Block && from < most && most < utf8.RuneCountInString(p.Body[:s.To]) {
				most = max(1, from)
			}
		}
		p.Body, p.LeftOut = string(body[:most]), len(body)-most
		units := len(utf16.Encode(body[:most]))
		p.FileLinks = slices.DeleteFunc(slices.Clone(p.FileLinks), func(l core.DashboardFileLink) bool { return l.End > units })
	}
	return p
}

// chatPageAnswer answers with a page of the channel's own posts, or with rootID of that
// thread's replies, under name: with changed_after= what changed after that version.
func chatPageAnswer(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel, rootID, name string, out map[string]any) {
	if !by.Here() {
		out["files"] = chatFilesCan
	}
	ask, err := chatAskOf(r, c, rootID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if ask.filter, err = chatFilterOf(r, by, c, rootID); err != nil {
		writeChatError(w, err)
		return
	}
	var found chatPageFound
	if ask.changes {
		posts, next, more, err := db.ListChatChanges(c, rootID, ask.changedAfter, ask.Limit, ask.filter != nil)
		if err != nil {
			writeChatError(w, err)
			return
		}
		out["next_changed_after"], found.more = next, more
		if ask.filter != nil {
			posts, out["gone"] = ask.filter.changes(posts)
		}
		if found.posts, err = chatPostViews(by, posts); err != nil {
			writeChatError(w, err)
			return
		}
	} else {
		if ask.unread {
			// Only a thread comes here, a channel has chatUnreadAnswer.
			unseen, err := db.ChatUnseenIn(by.ID, c.ID, rootID, 0)
			if err != nil {
				writeChatError(w, err)
				return
			}
			if ask.Forward, ask.After = true, unseen.After; unseen.Posts == 0 {
				ask.After = c.LastSeq
			}
			out["whole"] = unseen.Whole
		}
		if first, ok := out["first"].(chatPostJSON); ok && ask.maxChars > 0 {
			// Half is for the answers.
			first = chatShorten(first, max(1, ask.maxChars/2))
			ask.maxChars = max(1, ask.maxChars-len([]rune(first.Body)))
			out["first"] = first
		}
		if found, err = chatFind(by, ask, c, rootID); err != nil {
			writeChatError(w, err)
			return
		}
		first, last, err := db.ChatSeqRange(c.ID, rootID)
		if err != nil {
			writeChatError(w, err)
			return
		}
		out["older"], out["newer"], out["first_seq"], out["last_seq"] = found.older, found.newer, first, last
	}
	if err := markChatPageRead(by, c, rootID, ask, found); err != nil {
		writeChatError(w, err)
		return
	}
	if n := len(found.posts); by.Agent() && rootID != "" && n > 0 {
		// Whoever answers from this page can't say then that they have read up to its end.
		unseen, err := db.ChatUnseenIn(by.ID, c.ID, rootID, found.posts[n-1].Seq)
		if err != nil {
			writeChatError(w, err)
			return
		}
		// A page without a filter leaves nothing out between its first and last post.
		out["unseen_before"] = unseen.Whole > 0 || unseen.Posts > 0 && (ask.filter != nil || unseen.After+1 < found.posts[0].Seq)
	}
	view, err := chatChannelWithUnread(c, by)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if ask.filter != nil {
		if err := ask.filter.addFound(r.Context(), by, found.posts); err != nil {
			writeChatError(w, err)
			return
		}
		if out["filter"], err = ask.filter.view(by, c, view.ReadSeq); err != nil {
			writeChatError(w, err)
			return
		}
	}
	out["channel"], out[name] = view, found.posts
	if !ask.hasAround {
		out["more"] = found.more
	}
	core.WriteJSON(w, http.StatusOK, out)
}

// chatUnreadPage is what is new for a reader, and marks for an agent what it shows.
type chatUnreadPage struct {
	Places []chatUnreadPlaceJSON `json:"places"`
	// Left is how many posts are not shown.
	Left int `json:"left"`
}

type chatUnreadPlaceJSON struct {
	Channel chatChannelJSON `json:"channel"`
	// Posts are the channel's own and answers, the oldest first.
	Posts []chatPostJSON `json:"posts"`
	Left  int            `json:"left,omitempty"`
	// Elsewhere is how many new answers are in threads that the reader is not in. It is
	// told when nothing is left.
	Elsewhere int `json:"elsewhere,omitempty"`
	// Threads has those with an answer in Posts that the reader was never in, with how
	// many posts they have.
	Threads map[string]int `json:"threads,omitempty"`
}

// chatUnreadOf reads what is new in the channels, which the caller can read, or for the
// operator in all with nil.
func chatUnreadOf(ctx context.Context, by chatseam.Caller, only []string, limit, maxChars int) (out chatUnreadPage, err error) {
	out.Places = []chatUnreadPlaceJSON{}
	places, err := db.ChatUnreadPlaces(ctx, by.ID, only)
	if err != nil || len(places) == 0 {
		return out, err
	}
	channels := map[string]*db.ChatChannel{}
	ids := []string{}
	for _, p := range places {
		c, err := db.GetChatChannel(p.ChannelID)
		if err != nil {
			return out, err
		}
		channels[c.ID], ids = c, append(ids, c.ID)
	}
	posts, left, err := db.ListChatUnread(ctx, by.ID, ids, limit)
	if err != nil {
		return out, err
	}
	views, err := chatPostViews(by, posts)
	if err != nil {
		return out, err
	}
	fit := chatFit(views, 0, maxChars)
	for _, p := range views[len(fit):] {
		left[p.ChannelID]++
	}
	byChannel := map[string][]chatPostJSON{}
	order := []string{}
	for _, p := range fit {
		if byChannel[p.ChannelID] == nil {
			order = append(order, p.ChannelID)
		}
		byChannel[p.ChannelID] = append(byChannel[p.ChannelID], p)
	}
	for _, n := range left {
		out.Left += n
	}
	for _, id := range ids {
		if byChannel[id] == nil && left[id] == 0 {
			order = append(order, id) // only answers elsewhere
		}
	}
	for _, id := range order {
		place := places[slices.IndexFunc(places, func(p db.ChatUnreadPlace) bool { return p.ChannelID == id })]
		row := chatUnreadPlaceJSON{Posts: byChannel[id], Left: left[id], Threads: map[string]int{}}
		if row.Left == 0 {
			row.Elsewhere = place.Elsewhere // once, with the channel's last page
		}
		if row.Posts == nil {
			row.Posts = []chatPostJSON{}
		}
		if !by.Operator() {
			for _, p := range row.Posts {
				if _, known := row.Threads[p.Thread]; p.Thread == "" || known {
					continue
				}
				unseen, err := db.ChatUnseenIn(by.ID, id, p.Thread, 0)
				if err != nil {
					return out, err
				}
				if unseen.Whole > 0 {
					row.Threads[p.Thread] = unseen.Whole
				}
			}
			if err := markChatUnreadShown(by.ID, row, place, id); err != nil {
				return out, err
			}
		}
		if row.Channel, err = chatChannelWithUnread(channels[id], by); err != nil {
			return out, err
		}
		out.Places = append(out.Places, row)
	}
	return out, nil
}

// markChatUnreadShown marks what an agent was shown of a channel. They were the oldest,
// so nothing before the last of them is left out.
func markChatUnreadShown(agentID string, row chatUnreadPlaceJSON, place db.ChatUnreadPlace, channelID string) error {
	shown := []string{}
	upTo := int64(0)
	threads := map[string]int64{}
	for _, p := range row.Posts {
		shown = append(shown, p.ID)
		if p.LeftOut > 0 {
			shown = shown[:len(shown)-1] // its mail has the rest
		}
		upTo = max(upTo, p.Seq)
		if p.Thread != "" {
			threads[p.Thread] = max(threads[p.Thread], p.Seq)
		}
	}
	if row.Left == 0 {
		upTo = max(upTo, place.LastSeq)
	}
	if err := db.SeenChatPosts(agentID, shown); err != nil {
		return err
	}
	for root, seq := range threads {
		if err := db.SetChatRead(agentID, db.ChatReading{ChannelID: channelID, Thread: root, Seq: seq}); err != nil {
			return err
		}
	}
	return db.SetChatRead(agentID, db.ChatReading{ChannelID: channelID, Seq: upTo})
}

// handleChatCatchUp serves what is new for the caller in all channels and direct
// messages together.
func handleChatCatchUp(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	limit, most, err := chatUnreadSize(r)
	if err != nil {
		writeChatError(w, err)
		return
	}
	readable, err := chatReadableIDs(by.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	page, err := chatUnreadOf(r.Context(), by, readable, limit, most)
	if err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, page)
}

// chatUnreadAnswer serves the same for one channel.
func chatUnreadAnswer(w http.ResponseWriter, r *http.Request, by chatseam.Caller, c *db.ChatChannel) {
	ask, err := chatAskOf(r, c, "")
	if err != nil {
		writeChatError(w, err)
		return
	}
	page, err := chatUnreadOf(r.Context(), by, []string{c.ID}, ask.Limit, ask.maxChars)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if len(page.Places) == 0 {
		view, err := chatChannelWithUnread(c, by)
		if err != nil {
			writeChatError(w, err)
			return
		}
		page.Places = append(page.Places, chatUnreadPlaceJSON{Channel: view, Posts: []chatPostJSON{}})
	}
	core.WriteJSON(w, http.StatusOK, page)
}

func chatUnreadSize(r *http.Request) (limit, maxChars int, err error) {
	ask, err := chatAskOf(r, &db.ChatChannel{}, "")
	return ask.Limit, ask.maxChars, err
}
