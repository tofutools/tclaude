package db

import (
	"database/sql"
	"time"
)

// Whoever takes part in a thread is told of its answers. An agent can stop that: its row
// for the thread in chat_read then has follows -1, as the row of a channel that was left.
// A post of its own there, and one that names or asks it, takes that back.
//
// The operator is told of nothing by mail: answers in their threads count as posts that
// name them. In a thread that they began or wrote in, their row has as follows the number
// after which answers do. When they mark the thread done it is 0, until they write there
// again or the thread is reopened.

// SetChatFollow has the participant follow the thread that starts at root, or not any
// more. Who stops has read what is there.
func SetChatFollow(participant, channelID, root string, follow bool) error {
	if err := chatHere(participant); err != nil {
		return err
	}
	err := withChatReadTx(func(tx *sql.Tx, now time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, channelID)
		if err != nil {
			return err
		}
		if c.Kind == ChatDirect {
			return chatInvalid("a direct message always reaches the one it is for")
		}
		if follow {
			return chatFollowAgainTx(tx, channelID, root, participant)
		}
		_, err = tx.Exec(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at, follows) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET follows = excluded.follows, seq = MAX(seq, excluded.seq), read_at = excluded.read_at`,
			participant, channelID, root, c.LastSeq, dbTime(now), chatLeft)
		return err
	})
	if err == nil && participant == ChatOperator {
		chatReadChanges.Add(1)
		chatChanged()
	}
	return err
}

func chatFollowAgainTx(tx *sql.Tx, channelID, root string, participants ...string) error {
	for _, who := range participants {
		if _, err := tx.Exec(`UPDATE chat_read SET follows = CASE participant WHEN '`+ChatOperator+`' THEN (SELECT last_seq FROM chat_channels WHERE id = channel_id) ELSE 0 END
			WHERE participant = ? AND channel_id = ? AND root_id = ? AND follows = ?`, who, channelID, root, chatLeft); err != nil {
			return err
		}
	}
	return nil
}

// chatOwnThreadStateTx follows a change of the thread's state by somebody.
func chatOwnThreadStateTx(tx *sql.Tx, channelID, root, by string, done bool, now time.Time) error {
	if done && by == ChatOperator {
		// Whoever says that it is done has read it, to its last post.
		_, err := tx.Exec(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
			SELECT ?1, ?2, ?3, MAX(seq), ?4 FROM (SELECT seq FROM chat_posts WHERE id = ?3 UNION ALL SELECT MAX(seq) FROM chat_posts WHERE root_id = ?3) HAVING MAX(seq) > 0
			ON CONFLICT DO UPDATE SET seq = MAX(seq, excluded.seq), read_at = excluded.read_at, follows = MIN(follows, 0)`, ChatOperator, channelID, root, dbTime(now))
		return err
	} else if done {
		return nil
	}
	_, err := tx.Exec(`UPDATE chat_read SET follows = (SELECT last_seq FROM chat_channels WHERE id = ?2) WHERE participant = ?1 AND channel_id = ?2 AND root_id = ?3 AND follows = 0
		AND EXISTS (SELECT 1 FROM chat_threads t WHERE t.root_id = ?3 AND t.state = 'done')
		AND (EXISTS (SELECT 1 FROM chat_posts p WHERE p.id = ?3 AND p.author = ?1 AND p.source = '') OR EXISTS (SELECT 1 FROM chat_posts p WHERE p.root_id = ?3 AND p.author = ?1 AND p.source = ''))`,
		ChatOperator, channelID, root)
	return err
}

// chatOwnThreadTx notes that the operator wrote post seq in the thread that starts at root,
// or began it.
func chatOwnThreadTx(tx *sql.Tx, channelID, root string, seq int64, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at, follows) VALUES (?1, ?2, ?3, ?4, ?5, ?4)
		ON CONFLICT DO UPDATE SET seq = MAX(seq, excluded.seq), read_at = excluded.read_at, follows = CASE WHEN follows > 0 THEN follows ELSE excluded.follows END`,
		ChatOperator, channelID, root, seq, dbTime(now))
	return err
}

// ChatUnfollowed returns who stopped following the thread.
func ChatUnfollowed(channelID, root string) (map[string]bool, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	list, err := queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) },
		`SELECT participant FROM chat_read WHERE channel_id = ? AND root_id = ? AND follows = ?`, channelID, root, chatLeft)
	for _, id := range list {
		out[id] = true
	}
	return out, err
}

// ChatKept is what MarkChatRead left unread: posts of a channel, or of a thread in it,
// that name the participant.
type ChatKept struct {
	ChannelID string
	RootID    string
	Posts     int
	first     int64
}

// MarkChatRead marks channels as read, up to the numbers they had when c was read, with the
// threads that the participant is in. With keepNamed the posts that name them and
// that they have not seen stay unread, and in the same channel or thread what follows: a mark
// has all that is before it. Threads that the operator muted stay as they are then.
func MarkChatRead(participant string, channels []*ChatChannel, keepNamed bool) (kept []ChatKept, err error) {
	if err := chatHere(participant); err != nil {
		return nil, err
	}
	ids := []string{}
	for _, c := range channels {
		ids = append(ids, c.ID)
	}
	only, err := chatOnly(ids)
	if err != nil {
		return nil, err
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	named, err := queryRows(d, func(s rowScanner) (k ChatKept, err error) {
		return k, s.Scan(&k.ChannelID, &k.RootID, &k.Posts, &k.first)
	}, chatUnreadRows+`SELECT channel, COALESCE(root_id, ''), COUNT(*), MIN(seq) FROM named GROUP BY 1, 2 ORDER BY 1, 2`, participant, only, 0)
	if err != nil {
		return nil, err
	}
	// The done threads with something unseen, which named leaves out, and what is kept of first
	// posts: their thread's mark would have them read.
	type place struct{ channel, root string }
	places := func(from string) ([]place, error) {
		return queryRows(d, func(s rowScanner) (at place, err error) { return at, s.Scan(&at.channel, &at.root) }, chatUnreadRows+from, participant, only, 0)
	}
	quiet, err := places(`SELECT DISTINCT channel, root_id FROM quiet`)
	if err != nil {
		return nil, err
	}
	firsts, err := places(`SELECT channel, id FROM named WHERE root_id IS NULL`)
	if err != nil {
		return nil, err
	}
	until := map[place]int64{}
	skip := map[string]bool{}
	if keepNamed {
		if participant == ChatOperator {
			for _, first := range firsts {
				skip[first.root] = true
			}
			mutes, err := ListChatMutes()
			if err != nil {
				return nil, err
			}
			for _, m := range mutes {
				skip[m.RootID] = m.RootID != ""
			}
		}
		kept = named
		for _, k := range named {
			until[place{k.ChannelID, k.RootID}] = k.first - 1
		}
	}
	changed := false
	err = withChatReadTx(func(tx *sql.Tx, now time.Time) error {
		mark := func(channel, root string, last int64) error {
			if at, ok := until[place{channel, root}]; ok {
				last = min(last, at)
			}
			did, err := setChatReadTx(tx, participant, ChatReading{ChannelID: channel, Thread: root, Seq: last}, now)
			changed = changed || did
			return err
		}
		for _, c := range channels {
			if err := mark(c.ID, "", c.LastSeq); err != nil {
				return err
			}
			roots, err := queryRows(tx, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) }, chatThreadsIn, participant, c.ID)
			if err != nil {
				return err
			}
			for _, k := range named {
				if k.ChannelID == c.ID && k.RootID != "" {
					roots = append(roots, k.RootID)
				}
			}
			for _, at := range quiet {
				if at.channel == c.ID {
					roots = append(roots, at.root)
				}
			}
			for _, root := range roots {
				if skip[root] {
					continue
				}
				if err := mark(c.ID, root, c.LastSeq); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil && changed && participant == ChatOperator {
		chatReadChanges.Add(1)
		chatChanged()
	}
	return kept, err
}

// chatThreadsIn are the threads of channel ?2 that have answers and that participant ?1 has
// opened, wrote in or is named in. The others get no mark, which would say that they are
// in them.
const chatThreadsIn = `SELECT t.root_id FROM chat_threads t WHERE t.last_seq > 0 AND t.channel_id = ?2 AND t.root_id IN (
	SELECT root_id FROM chat_read WHERE participant = ?1 AND channel_id = ?2 AND root_id <> ''
	UNION SELECT COALESCE(p.root_id, p.id) FROM chat_posts p WHERE p.channel_id = ?2 AND p.author = ?1
	UNION SELECT COALESCE(p.root_id, p.id) FROM chat_mentions n JOIN chat_posts p ON p.channel_id = n.channel_id AND p.seq = n.seq
		WHERE n.participant = ?1 AND n.channel_id = ?2)`
