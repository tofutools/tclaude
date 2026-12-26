package db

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
var chatUnreadList = chatUnreadRows + `, behind AS (
		SELECT m.id AS channel, p.n, p.root_id
		FROM (SELECT channel, root_id FROM fresh WHERE root_id IS NOT NULL UNION SELECT channel, root_id FROM named WHERE root_id IS NOT NULL) h
		CROSS JOIN marks m ON m.id = h.channel
		CROSS JOIN chat_read r ON r.participant = ?1 AND r.channel_id = h.channel AND r.root_id = h.root_id
		CROSS JOIN chat_posts p ON p.root_id = h.root_id AND p.seq > r.seq
		WHERE p.author <> ?1 AND p.deleted_at IS NULL AND p.source = '' AND ` + chatNotReadAsMail + `
	), both AS (
		SELECT channel, n, root_id, 0 AS named FROM fresh UNION ALL SELECT channel, n, root_id, 1 FROM named
		UNION ALL SELECT channel, n, root_id, 0 FROM behind
	), one AS (
		SELECT channel, n, root_id, MAX(named) AS named FROM both GROUP BY n
	), sorted AS (
		SELECT channel, n, named OR root_id IS NULL
			OR EXISTS (SELECT 1 FROM chat_read r WHERE r.participant = ?1 AND r.channel_id = one.channel AND r.root_id = one.root_id)
			OR EXISTS (SELECT 1 FROM chat_posts o WHERE o.id = one.root_id AND o.author = ?1)
			OR EXISTS (SELECT 1 FROM chat_posts o WHERE o.root_id = one.root_id AND o.author = ?1)
			OR EXISTS (SELECT 1 FROM chat_posts o JOIN chat_mentions x ON x.post_id = o.id AND x.participant = ?1 WHERE o.root_id = one.root_id OR o.id = one.root_id)
			AS wanted
		FROM one
	) `

// ChatUnreadPlaces lists the channels with something new: those of channels, or all for nil.
func ChatUnreadPlaces(participant string, channels []string) ([]ChatUnreadPlace, error) {
	only, err := chatOnly(channels)
	if err != nil {
		return nil, err
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (p ChatUnreadPlace, err error) {
		return p, s.Scan(&p.ChannelID, &p.LastSeq, &p.Elsewhere)
	},
		chatUnreadList+`SELECT s.channel, MAX(p.seq), SUM(NOT s.wanted) FROM sorted s JOIN chat_posts p ON p.n = s.n GROUP BY s.channel`, participant, only, 0)
}

// ListChatUnread lists what is new in the channels, at most limit posts: the channel
// with the oldest first, and in each the oldest first. left is how many more there are,
// by channel.
func ListChatUnread(participant string, channels []string, limit int) (posts []*ChatPost, left map[string]int, err error) {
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
	rows, err := queryRows(d, func(s rowScanner) (r row, err error) { return r, s.Scan(&r.channel, &r.n) },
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
