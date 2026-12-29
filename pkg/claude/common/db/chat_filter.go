package db

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// The filter of a channel (docs/chat-reference.md "Filter"). It finds the channel's own posts, those
// that begin a thread, by what stands in them or in an answer.

// ChatFilter says which of a channel's own posts to show. All that is set must fit.
type ChatFilter struct {
	// Text, Authors (nil for anybody), Since, Until and Files are about one post: the
	// first one or an answer. Text is as in ChatSearch.
	Text         string
	Authors      []string
	Since, Until time.Time
	Files        bool
	// Open leaves out threads that are done.
	Open bool
	// DoneSince leaves out those that were marked as done before it. An answer afterwards does
	// not change when that was.
	DoneSince time.Time
	// NotLater leaves out those that the operator muted until a time.
	NotLater bool
	// ForMe: a post names Reader, or the thread waits for them to answer or to confirm.
	// HasNew: somebody else wrote after NewAfter. With both, one is enough.
	ForMe    bool
	HasNew   bool
	NewAfter int64
	Reader   string
}

func (f ChatFilter) onPost() bool {
	return chatFTSQuery(f.Text) != "" || f.Authors != nil || !f.Since.IsZero() || !f.Until.IsZero() || f.Files
}

// ChatMatch is a post of the channel that fits. Found is the newest answer that does, when the
// post itself does not, else "".
type ChatMatch struct {
	ID    string
	Seq   int64
	Found string
}

// ChatMatches are the posts that fit, by their number.
type ChatMatches []ChatMatch

// FilterChatChannel returns the channel's own posts that fit, and how many it has at all.
// Automatic notices are none of them, nor deleted posts without an answer.
func FilterChatChannel(ctx context.Context, channelID string, f ChatFilter) (fit ChatMatches, total int, err error) {
	d, err := Open()
	if err != nil {
		return nil, 0, err
	}
	const own = ` p.channel_id = ? AND p.root_id IS NULL AND p.source = '' AND (p.deleted_at IS NULL OR COALESCE(t.replies, 0) > 0)`
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM chat_posts p LEFT JOIN chat_threads t ON t.root_id = p.id WHERE`+own, channelID).Scan(&total); err != nil {
		return nil, 0, err
	}
	query, args := ``, []any{}
	add := func(sql string, values ...any) { query, args = query+sql, append(args, values...) }
	if f.onPost() {
		// hits: the threads with a post that fits. Of its first post, own is 1 and the
		// newest answer does not matter.
		const hits = `hits AS (SELECT COALESCE(h.root_id, h.id) AS root, MAX(h.root_id IS NULL) AS own, MAX(h.seq) AS last FROM `
		if words := chatFTSQuery(f.Text); words != "" {
			// The words can also be in the thread's name, which counts as its first post.
			named, _, err := chatThreadsNamed(ctx, d, f.Text, channelID)
			if err != nil {
				return nil, 0, err
			}
			// Without reading the posts of other channels, as in SearchChatPosts.
			add(`WITH found AS (SELECT w.rowid AS n FROM chat_posts_fts w WHERE chat_posts_fts MATCH ? AND +w.rowid IN (SELECT n FROM chat_posts WHERE channel_id = ?)
				UNION SELECT n FROM chat_posts WHERE id IN (SELECT value FROM json_each(?))), `+hits+`found CROSS JOIN chat_posts h ON h.n = found.n WHERE 1`, words, channelID, named)
		} else {
			add(`WITH `+hits+`chat_posts h WHERE h.channel_id = ?`, channelID)
		}
		add(` AND h.deleted_at IS NULL AND h.source IN ('', '` + ChatSourceCopy + `')`)
		if f.Authors != nil {
			list, err := json.Marshal(f.Authors)
			if err != nil {
				return nil, 0, err
			}
			add(` AND h.author IN (SELECT value FROM json_each(?))`, string(list))
		}
		if !f.Since.IsZero() {
			add(` AND h.created_at >= ?`, dbTime(f.Since))
		}
		if !f.Until.IsZero() {
			add(` AND h.created_at < ?`, dbTime(f.Until))
		}
		if f.Files {
			add(` AND EXISTS (SELECT 1 FROM chat_post_files x WHERE x.post_id = h.id)`)
		}
		add(` GROUP BY 1)
			SELECT p.id, p.seq, CASE WHEN hits.own THEN '' ELSE (SELECT a.id FROM chat_posts a WHERE a.channel_id = p.channel_id AND a.seq = hits.last) END
			FROM hits CROSS JOIN chat_posts p ON p.id = hits.root`)
	} else {
		add(`SELECT p.id, p.seq, '' FROM chat_posts p`)
	}
	add(` LEFT JOIN chat_threads t ON t.root_id = p.id WHERE`+own, channelID)
	if f.Open {
		add(` AND COALESCE(t.state, 'open') = 'open'`)
	}
	if !f.DoneSince.IsZero() {
		add(` AND (COALESCE(t.state, 'open') = 'open' OR t.updated_at >= ?)`, dbTime(f.DoneSince))
	}
	if f.NotLater {
		add(` AND NOT EXISTS (SELECT 1 FROM chat_mutes q WHERE q.channel_id = p.channel_id AND q.root_id = p.id AND q.ends_at IS NOT NULL)`)
	}
	var either []string
	var values []any
	if f.ForMe {
		either = append(either, `t.waits_for = ? OR t.proposed_to = ? OR p.id IN (SELECT COALESCE(x.root_id, x.id) FROM chat_mentions m
			JOIN chat_posts x ON x.id = m.post_id WHERE m.channel_id = ? AND m.participant = ? AND x.deleted_at IS NULL AND x.author <> ?)`)
		values = append(values, f.Reader, f.Reader, channelID, f.Reader, f.Reader)
	}
	if f.HasNew {
		either = append(either, `p.id IN (SELECT COALESCE(x.root_id, x.id) FROM chat_posts x WHERE x.channel_id = ? AND x.seq > ? AND x.author <> ?
			AND x.deleted_at IS NULL AND x.source = '')`)
		values = append(values, channelID, f.NewAfter, f.Reader)
	}
	if len(either) > 0 {
		add(` AND (`+strings.Join(either, ` OR `)+`)`, values...)
	}
	rows, err := d.QueryContext(ctx, query+` ORDER BY p.seq`, args...)
	if err != nil {
		return nil, 0, err
	}
	fit, err = collectRows(rows, func(s rowScanner) (m ChatMatch, err error) { return m, s.Scan(&m.ID, &m.Seq, &m.Found) })
	return fit, total, err
}

// Posts reads the page of those that fit. It takes no notice of page.Notices.
func (m ChatMatches) Posts(page ChatPostPage) ([]*ChatPost, error) {
	if page.Limit <= 0 {
		return nil, chatInvalid("a page needs a limit")
	}
	at := func(seq int64) int {
		i, _ := slices.BinarySearchFunc(m, seq, func(x ChatMatch, seq int64) int { return int(x.Seq - seq) })
		return i
	}
	from, to := at(page.After+1), len(m)
	if page.Before > 0 {
		to = at(page.Before)
	}
	if from >= to {
		return nil, nil
	}
	if page.Forward {
		to = min(to, from+page.Limit)
	} else {
		from = max(from, to-page.Limit)
	}
	ids := make([]string, 0, to-from)
	for _, x := range m[from:to] {
		ids = append(ids, x.ID)
	}
	posts, err := chatPostsByID(ids)
	slices.SortFunc(posts, func(a, b *ChatPost) int { return int(a.Seq - b.Seq) })
	return posts, err
}

func chatPostsByID(ids []string) ([]*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatPost, chatPostSelect+` WHERE p.id IN (SELECT value FROM json_each(?))`, string(list))
}

// ChatFoundIn returns those posts, each with the part of its text around the words. It stops when ctx
// ends.
func ChatFoundIn(ctx context.Context, ids []string, text string) ([]ChatHit, error) {
	posts, err := chatPostsByID(ids)
	if err != nil || len(posts) == 0 {
		return nil, err
	}
	pieces := map[int64]string{}
	if words := chatFTSQuery(text); words != "" {
		d, err := Open()
		if err != nil {
			return nil, err
		}
		list, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		type piece struct {
			seq  int64
			text string
		}
		found, err := queryRows(untilDone{ctx, d}, func(s rowScanner) (p piece, err error) { return p, s.Scan(&p.seq, &p.text) },
			`SELECT p.seq, `+chatPieceSQL+` FROM chat_posts_fts CROSS JOIN chat_posts p ON p.n = chat_posts_fts.rowid WHERE chat_posts_fts MATCH ?
			AND +chat_posts_fts.rowid IN (SELECT n FROM chat_posts WHERE id IN (SELECT value FROM json_each(?)))`, words, string(list))
		if err != nil {
			return nil, err
		}
		for _, p := range found {
			pieces[p.seq] = p.text
		}
	}
	out := make([]ChatHit, 0, len(posts))
	for _, p := range posts {
		out = append(out, ChatHit{Post: p, Piece: chatPieces(pieces[p.Seq], p.Body)})
	}
	return out, nil
}

// ChatHiddenNew counts the posts and answers after readSeq that others wrote in threads that
// are not among those that fit, and returns the number of the first, 0 for none. What was read
// in its thread is not new, nor is what comes in a thread that is muted or not followed, or for
// the operator in one that is done.
func ChatHiddenNew(channelID, reader string, readSeq int64, fit ChatMatches) (n int, first int64, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	type post struct {
		root string
		seq  int64
	}
	fresh, err := queryRows(d, func(s rowScanner) (p post, err error) { return p, s.Scan(&p.root, &p.seq) },
		`SELECT COALESCE(p.root_id, p.id), p.seq FROM chat_posts p
		LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = p.channel_id AND r.root_id = `+chatThreadMarked+`
			AND (p.root_id IS NOT NULL OR r.read_at > 0)
		WHERE p.channel_id = ?2 AND p.seq > ?3 AND p.author <> ?1 AND p.deleted_at IS NULL AND p.source = ''
		AND p.seq > COALESCE(r.seq, 0) AND COALESCE(r.follows, 0) <> -1 AND NOT `+chatThreadIsDone+`
		AND (p.root_id IS NULL OR NOT EXISTS (SELECT 1 FROM chat_mutes m WHERE m.channel_id = p.channel_id AND m.root_id = p.root_id))
		ORDER BY p.seq`, reader, channelID, readSeq)
	if err != nil || len(fresh) == 0 {
		return 0, 0, err
	}
	shown := make(map[string]bool, len(fit))
	for _, m := range fit {
		shown[m.ID] = true
	}
	for _, p := range fresh {
		if shown[p.root] {
			continue
		}
		if n++; first == 0 {
			first = p.seq
		}
	}
	return n, first, nil
}
