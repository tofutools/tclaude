package db

import "context"

// ChatUnreadPlace is a channel with something new.
type ChatUnreadPlace struct {
	ChannelID string
	// LastSeq is the newest of what is new in it.
	LastSeq int64
	// Elsewhere is how many are answers in threads that the participant is not in.
	Elsewhere int
}

// chatUnreadList is, as wanted, what is new for the participant to read: the posts of
// the channels themselves, what names them, and the answers in threads that they have
// opened or wrote in, or that name them. With an answer come those before it in the
// thread that were not seen, also when the channel was read past them (behind).
// threads is MATERIALIZED, or SQLite works it out again for each post.
var chatUnreadList = chatUnreadRows + `, threads AS MATERIALIZED (
		SELECT h.channel, h.root_id, ` + chatThreadStart(`h.channel`, `h.root_id`, `m.base`) + ` AS start
		FROM (SELECT channel, root_id FROM fresh WHERE root_id IS NOT NULL UNION SELECT channel, root_id FROM named WHERE root_id IS NOT NULL) h
		CROSS JOIN marks m ON m.id = h.channel
	), behind AS (
		SELECT m.id AS channel, p.n, p.root_id
		FROM threads h CROSS JOIN marks m ON m.id = h.channel CROSS JOIN chat_posts p ON p.root_id = h.root_id AND p.seq > h.start
		WHERE p.author <> ?1 AND p.deleted_at IS NULL AND p.source = '' AND ` + chatNotReadAsMail + `
	), both AS (
		SELECT channel, n, root_id, 0 AS named FROM fresh UNION ALL SELECT channel, n, root_id, 1 FROM named
		UNION ALL SELECT channel, n, root_id, 0 FROM behind
	), one AS (
		SELECT channel, n, root_id, MAX(named) AS named FROM both GROUP BY n
	), sorted AS (
		SELECT channel, n, named OR root_id IS NULL OR EXISTS (SELECT 1 FROM threads h WHERE h.root_id = one.root_id AND h.start IS NOT NULL) AS wanted
		FROM one
	) `

// ChatUnreadPlaces lists the channels with something new: those of channels, or all for nil.
func ChatUnreadPlaces(ctx context.Context, participant string, channels []string) ([]ChatUnreadPlace, error) {
	only, err := chatOnly(channels)
	if err != nil {
		return nil, err
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(untilDone{ctx, d}, func(s rowScanner) (p ChatUnreadPlace, err error) {
		return p, s.Scan(&p.ChannelID, &p.LastSeq, &p.Elsewhere)
	},
		chatUnreadList+`SELECT s.channel, MAX(p.seq), SUM(NOT s.wanted) FROM sorted s JOIN chat_posts p ON p.n = s.n GROUP BY s.channel`, participant, only, 0)
}

// ListChatUnread lists what is new in the channels, at most limit posts: the channel
// with the oldest first, and in each the oldest first. left is how many more there are,
// by channel.
func ListChatUnread(ctx context.Context, participant string, channels []string, limit int) (posts []*ChatPost, left map[string]int, err error) {
	d, err := Open()
	if err != nil {
		return nil, nil, err
	}
	only, err := chatOnly(channels)
	if err != nil {
		return nil, nil, err
	}
	type row struct {
		channel string
		n       int64
	}
	rows, err := queryRows(untilDone{ctx, d}, func(s rowScanner) (r row, err error) { return r, s.Scan(&r.channel, &r.n) },
		chatUnreadList+`SELECT channel, n FROM (SELECT channel, n, MIN(n) OVER (PARTITION BY channel) AS oldest FROM sorted
			WHERE wanted) ORDER BY oldest, n`, participant, only, 0)
	if err != nil {
		return nil, nil, err
	}
	left = map[string]int{}
	for i, r := range rows {
		if i >= limit {
			left[r.channel]++
			continue
		}
		p, err := queryRows(d, scanChatPost, chatPostSelect+` WHERE p.n = ?`, r.n)
		if err != nil {
			return nil, nil, err
		}
		posts = append(posts, p...)
	}
	return posts, left, nil
}

// ChatFreshThread is a thread, or a post without an answer, with something that
// ChatUnread.Posts counts.
type ChatFreshThread struct {
	ChannelID, RootID string
	// Name is the thread's own, and Body its first post's text, by Author.
	Name, Body, Author string
	Posts              int
	// FirstNew: the first post is among them, which only reading the channel marks as read.
	FirstNew bool
	// Wrote: the participant wrote in it. Task is an open board task of theirs that is linked
	// to it, "" for none.
	Wrote bool
	Task  string
	// Threads is how many the channel has like this one, and Yours how many of them the
	// participant wrote in or has a task of.
	Threads, Yours int
}

// chatFreshThreads goes through a thread's posts for the participant's (+author), not through
// all that they ever wrote.
var chatFreshThreads = chatUnreadRows + `, news AS (
		SELECT channel, COALESCE(root_id, id) AS root, COUNT(*) AS posts, MAX(root_id IS NULL) AS first_new, MAX(n) AS newest FROM fresh GROUP BY 1, 2
	), told AS (
		SELECT w.*,
			EXISTS (SELECT 1 FROM chat_posts x WHERE x.root_id = w.root AND +x.author = ?1) OR EXISTS (SELECT 1 FROM chat_posts x WHERE x.id = w.root AND +x.author = ?1) AS wrote,
			COALESCE((SELECT g.id FROM chat_thread_tasks l CROSS JOIN group_tasks g ON g.id = l.task_id
				WHERE l.root_id = w.root AND g.assignee_id = ?1 AND g.status IN ('open', 'blocked') AND g.archived_at IS NULL ORDER BY l.n LIMIT 1), '') AS task
		FROM news w
	), placed AS (
		SELECT *, COUNT(*) OVER (PARTITION BY channel) AS threads, SUM(wrote OR task <> '') OVER (PARTITION BY channel) AS yours,
			ROW_NUMBER() OVER (PARTITION BY channel ORDER BY (wrote OR task <> '') DESC, newest DESC) AS place
		FROM told
	) SELECT o.channel, o.root, COALESCE(t.title, ''), f.body, f.author, o.posts, o.first_new, o.wrote, o.task, o.threads, o.yours
	FROM placed o CROSS JOIN chat_posts f ON f.id = o.root LEFT JOIN chat_threads t ON t.root_id = o.root
	WHERE o.place <= ?4 ORDER BY o.channel, o.place`

// ListChatFreshThreads lists the first most of each channel: those that the participant wrote
// in or has a task of before the others, and the newest first.
func ListChatFreshThreads(participant string, channels []string, most int) ([]ChatFreshThread, error) {
	only, err := chatOnly(channels)
	if err != nil {
		return nil, err
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (t ChatFreshThread, err error) {
		return t, s.Scan(&t.ChannelID, &t.RootID, &t.Name, &t.Body, &t.Author, &t.Posts, &t.FirstNew, &t.Wrote, &t.Task, &t.Threads, &t.Yours)
	}, chatFreshThreads, participant, only, 0, most)
}
