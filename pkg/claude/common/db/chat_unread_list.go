package db

import "encoding/json"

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
// opened or wrote in, or that name them.
var chatUnreadList = chatUnreadRows + `, both AS (
		SELECT channel, n, root_id, 0 AS named FROM fresh UNION ALL SELECT channel, n, root_id, 1 FROM named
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

// ChatUnreadPlaces lists the channels with something new: one, or with channelID "" all.
func ChatUnreadPlaces(participant, channelID string) ([]ChatUnreadPlace, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (p ChatUnreadPlace, err error) {
		return p, s.Scan(&p.ChannelID, &p.LastSeq, &p.Elsewhere)
	},
		chatUnreadList+`SELECT s.channel, MAX(p.seq), SUM(NOT s.wanted) FROM sorted s JOIN chat_posts p ON p.n = s.n GROUP BY s.channel`, participant, channelID, 0)
}

// ListChatUnread lists what is new in the channels, at most limit posts: the channel
// with the oldest first, and in each the oldest first. left is how many more there are,
// by channel.
func ListChatUnread(participant string, channels []string, limit int) (posts []*ChatPost, left map[string]int, err error) {
	d, err := Open()
	if err != nil {
		return nil, nil, err
	}
	in, err := json.Marshal(channels)
	if err != nil {
		return nil, nil, err
	}
	only := ""
	if len(channels) == 1 {
		only = channels[0]
	}
	type row struct {
		channel string
		n       int64
	}
	rows, err := queryRows(d, func(s rowScanner) (r row, err error) { return r, s.Scan(&r.channel, &r.n) },
		chatUnreadList+`SELECT channel, n FROM (SELECT channel, n, MIN(n) OVER (PARTITION BY channel) AS oldest FROM sorted
			WHERE wanted AND channel IN (SELECT value FROM json_each(?4))) ORDER BY oldest, n`, participant, only, 0, string(in))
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
