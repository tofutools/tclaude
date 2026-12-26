package db

import (
	"database/sql"
	"sync/atomic"
	"time"
)

// What a participant has read (table chat_read): a mark per channel, the post
// up to which it was open, and one per thread. They are not part of the channel,
// so a mark raises no version.

// ChatUnread is what is new for a participant in a channel. Their own posts,
// deleted ones and edits are never new; an automatic notice only when it names
// them.
type ChatUnread struct {
	// ReadSeq is the channel's mark.
	ReadSeq int64
	// Posts came after the mark, answers included, except those that were seen
	// in their thread.
	Posts int
	// Named name or ask them, or everybody, and were not seen yet: an answer
	// only counts as seen when its thread was opened. In a direct message it is
	// every post.
	Named int
	// Threads are those with an answer in Named, by thread.
	Threads map[string]ChatUnreadThread
}

// ChatUnreadThread is a thread with answers that name the participant and were
// not seen.
type ChatUnreadThread struct {
	// ReadSeq is the thread's mark.
	ReadSeq int64
	Named   int
	// LastSeq is the newest of them.
	LastSeq int64
}

// chatUnreadRows are the rules of what is new, as two tables that every count
// reads: fresh are the posts that came after the channel's mark, named those
// that name the participant and were not seen. They are independent: an answer
// can be in one of them, or in both. thread_seq is the thread's mark.
// They never go through the threads that nobody opened, whose answers pile up.
// SQLite reads a CROSS JOIN in the order written: a count by author would
// otherwise go through every post there is, by the author's index.
// ?1 is the participant, ?2 a channel or ”, ?3 a group's id or 0.
const chatUnreadRows = `WITH marks AS (
		SELECT c.id, c.kind, COALESCE(r.seq, 0) AS seq FROM chat_channels c
		LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = c.id AND r.root_id = ''
		LEFT JOIN agent_groups g ON g.id = c.group_id
		WHERE (?2 = '' OR c.id = ?2) AND (?3 = 0 OR c.group_id = ?3) AND c.archived_at IS NULL AND g.archived_at IS NULL
		AND CASE c.kind WHEN 'direct' THEN EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = ?1)
			ELSE g.id IS NOT NULL END
	), names AS (
		SELECT m.id, n.seq FROM marks m JOIN chat_mentions n ON n.channel_id = m.id AND n.participant IN (?1, '` + ChatEveryone + `')
			WHERE m.kind <> 'direct'
		UNION
		SELECT m.id, p.seq FROM marks m JOIN chat_posts p ON p.channel_id = m.id WHERE m.kind = 'direct'
	), fresh AS (
		SELECT m.id AS channel, p.n, p.id, p.author, p.root_id
		FROM marks m CROSS JOIN chat_posts p ON p.channel_id = m.id AND p.seq > m.seq
		LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = m.id AND r.root_id = p.root_id
		WHERE p.author <> ?1 AND p.deleted_at IS NULL AND p.seq > COALESCE(r.seq, 0)
		AND (p.source = '' OR EXISTS (SELECT 1 FROM names WHERE names.id = m.id AND names.seq = p.seq))
	), named AS (
		SELECT m.id AS channel, p.n, p.id, p.author, p.root_id, p.seq, COALESCE(r.seq, 0) AS thread_seq
		FROM names CROSS JOIN marks m ON m.id = names.id CROSS JOIN chat_posts p ON p.channel_id = names.id AND p.seq = names.seq
		LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = m.id AND r.root_id = p.root_id
		WHERE p.author <> ?1 AND p.deleted_at IS NULL
		AND p.seq > CASE WHEN p.root_id IS NULL THEN m.seq ELSE COALESCE(r.seq, 0) END
	) `

// chatUnreadQuery gives, per channel, a row with what is new in it, and one per
// thread with what names the participant, the channel's own posts as thread ”.
const chatUnreadQuery = chatUnreadRows + `
	SELECT channel, '', 0, COUNT(*), 0, 0 FROM fresh GROUP BY channel
	UNION ALL
	SELECT channel, COALESCE(root_id, ''), thread_seq, 0, COUNT(*), MAX(seq) FROM named GROUP BY channel, root_id`

// ChatUnreadOf returns what is new for the participant, by channel: in one
// channel, or with "" in every one that is not read-only. A direct message that
// they are not in has none. Every channel that is asked for has its mark.
func ChatUnreadOf(participant, channelID string) (map[string]*ChatUnread, error) {
	return chatUnreadOf(participant, channelID, 0)
}

func chatUnreadOf(participant, channelID string, groupID int64) (map[string]*ChatUnread, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	out := map[string]*ChatUnread{}
	of := func(channel string) *ChatUnread {
		if out[channel] == nil {
			out[channel] = &ChatUnread{Threads: map[string]ChatUnreadThread{}}
		}
		return out[channel]
	}
	type mark struct {
		channel string
		seq     int64
	}
	marks, err := queryRows(d, func(s rowScanner) (m mark, err error) { return m, s.Scan(&m.channel, &m.seq) },
		`SELECT channel_id, seq FROM chat_read WHERE participant = ?1 AND root_id = '' AND (?2 = '' OR channel_id = ?2)`, participant, channelID)
	if err != nil {
		return nil, err
	}
	for _, m := range marks {
		of(m.channel).ReadSeq = m.seq
	}
	rows, err := d.Query(chatUnreadQuery, participant, channelID, groupID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var channel, root string
		var t ChatUnreadThread
		var posts int
		if err := rows.Scan(&channel, &root, &t.ReadSeq, &posts, &t.Named, &t.LastSeq); err != nil {
			return nil, err
		}
		u := of(channel)
		u.Posts += posts
		u.Named += t.Named
		if root != "" {
			u.Threads[root] = t
		}
	}
	return out, rows.Err()
}

// ChatPostWaitsUnseen reports whether the post names or asks the participant, or is
// in a direct message with them, and they have not seen it: whether ChatUnread.Named
// counts it.
func ChatPostWaitsUnseen(participant string, p *ChatPost) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var waits bool
	err = d.QueryRow(chatUnreadRows+`SELECT EXISTS (SELECT 1 FROM named WHERE id = ?4)`, participant, p.ChannelID, 0, p.ID).Scan(&waits)
	return waits, err
}

// ChatReading is what SetChatRead marks.
type ChatReading struct {
	ChannelID string
	// Thread is the thread to mark, "" for the channel.
	Thread string
	// Seq is the last post that was seen.
	Seq int64
	// Back moves the mark back to Seq, and never forward. Otherwise it only
	// goes forward.
	Back bool
	// Threads marks every thread of the channel too, up to Seq.
	Threads bool
}

var chatReadChanges atomic.Int64

// ChatReadChanges rises with every mark that the operator sets, and starts anew with the
// daemon.
func ChatReadChanges() int64 { return chatReadChanges.Load() }

// SetChatRead sets how far a participant has read.
func SetChatRead(participant string, in ChatReading) error {
	changed := false
	err := withChatReadTx(func(tx *sql.Tx, now time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, in.ChannelID)
		if err != nil {
			return err
		}
		in.Seq = max(0, min(in.Seq, c.LastSeq))
		if changed, err = setChatReadTx(tx, participant, in, now); err != nil {
			return err
		}
		if !in.Threads {
			return nil
		}
		res, err := tx.Exec(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
			SELECT ?1, t.channel_id, t.root_id, MIN(t.last_seq, ?3), ?4 FROM chat_threads t WHERE t.channel_id = ?2 AND t.last_seq > 0
			ON CONFLICT DO UPDATE SET seq = excluded.seq, read_at = excluded.read_at WHERE excluded.seq > seq`,
			participant, c.ID, in.Seq, dbTime(now))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		changed = changed || n > 0
		return err
	})
	if err == nil && changed && participant == ChatOperator {
		chatReadChanges.Add(1)
		chatChanged()
	}
	return err
}

func setChatReadTx(tx *sql.Tx, participant string, in ChatReading, now time.Time) (changed bool, err error) {
	query := `INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at) VALUES (?1, ?2, ?3, ?4, ?5)
		ON CONFLICT DO UPDATE SET seq = excluded.seq, read_at = excluded.read_at WHERE excluded.seq > seq`
	if in.Back {
		query = `UPDATE chat_read SET seq = ?4, read_at = ?5 WHERE participant = ?1 AND channel_id = ?2 AND root_id = ?3 AND seq > ?4`
	}
	res, err := tx.Exec(query, participant, in.ChannelID, in.Thread, in.Seq, dbTime(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// withChatReadTx is withChatTx without the news of a change.
func withChatReadTx(fn func(tx *sql.Tx, now time.Time) error) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}
