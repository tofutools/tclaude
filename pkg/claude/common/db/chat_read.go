package db

import (
	"database/sql"
	"encoding/json"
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
	// ReadSeq is the channel's mark: what is before it is not new.
	ReadSeq int64
	// Posts came after the mark, answers included, except those that were seen
	// in their thread. For an agent ChatUnreadMax stands for that many or more: one that reads
	// by its notices alone never marks a channel, and all since it came would be counted.
	Posts int
	// Named name or ask them, or everybody, and were not seen yet: an answer
	// only counts as seen when its thread was opened. In a direct message it is
	// every post, and for the operator also every answer in their own threads
	// (chat_follow.go).
	Named int
	// Threads are those with an answer in Named, by thread.
	Threads map[string]ChatUnreadThread
	// Quiet are the operator's done threads with something that they have not seen, with
	// how much in Named. Posts, ChatUnread.Named and Threads leave out what is in a done thread.
	Quiet map[string]ChatUnreadThread
}

// ChatUnreadMax is where ChatUnread.Posts of an agent ends.
const ChatUnreadMax = 100

const chatUnreadMax = `100` // in a query

// ChatUnreadThread is a thread with answers that ChatUnread counts.
type ChatUnreadThread struct {
	// ReadSeq is the thread's mark.
	ReadSeq int64
	Named   int
	// LastSeq is the newest of them.
	LastSeq int64
	// Seq is the thread's first post: its place in the channel.
	Seq int64
}

// chatSeqBefore is the number of the channel's last post before a time, by
// idx_chat_posts_time.
func chatSeqBefore(channel, at string) string {
	return `COALESCE((SELECT b.seq FROM chat_posts b WHERE b.channel_id = ` + channel + ` AND b.created_at < ` + at + ` ORDER BY b.created_at DESC, b.seq DESC LIMIT 1), 0)`
}

// chatBase is the number up to which nothing in the channel c is new for the
// participant ?1, whatever they have read (r is their mark): what was there before they
// came to the group, came to own it, were invited, or as the Steward took the seat. The operator is in every open
// channel, and some agents may read one without having come to it: one that they never
// opened is new to them for 7 days.
var chatBase = chatSeqBefore(`c.id`, `(CASE WHEN c.kind <> 'direct' THEN COALESCE((SELECT MIN(at) FROM (
				SELECT joined_at AS at FROM agent_group_members WHERE c.private = 0 AND group_id = c.group_id AND agent_id = ?1
				UNION ALL SELECT granted_at FROM agent_group_owners WHERE c.private = 0 AND group_id = c.group_id AND agent_id = ?1
				UNION ALL SELECT added_at FROM chat_members WHERE channel_id = c.id AND participant = ?1
				UNION ALL SELECT MAX(m.added_at, s.since) FROM steward_roster s JOIN chat_members m ON m.channel_id = c.id AND m.participant = '`+ChatSteward+`'
					WHERE s.agent_id = ?1 AND s.seat = 'active')),
			CASE WHEN r.seq IS NULL THEN (CAST(strftime('%s', 'now') AS INTEGER) - 7 * 86400) * 1000000000 END) END)`)

// chatUnreadRows are the rules of what is new, as two tables that every count
// reads: fresh are the posts that came after the channel's mark, named those
// that name the participant and were not seen, and the answers in the operator's own
// threads (chat_follow.go). What was there before the participant
// (chatBase) is only new when it names them, and not everybody. They are independent: an answer
// can be in one of them, or in both. thread_seq is the thread's mark.
// They never go through the threads that nobody opened, whose answers pile up, nor
// through the direct messages before the mark. What an agent has read as mail is not
// new, whether the mark is there yet or not (migrateV364toV365).
// SQLite reads a CROSS JOIN in the order written: a count by author would
// otherwise go through every post there is, by the author's index.
// ?1 is the participant, ?2 the channels as a JSON list or ” for all, ?3 a group's id
// or 0. marks and named_all are read several times, so they are MATERIALIZED.
// For an agent the channels should be those that it can read: what the rest has would
// be gone through too.
// Of a thread that they stopped following (chat_follow.go) only the operator's answers are
// fresh. Of what the operator muted (chat_mutes.go) nothing is, and only what names or asks
// the operator themselves is named, and in what is muted until a time not even that. m.muted stands alone, so that SQLite does not go through
// the posts of a muted channel, which pile up.
// Nothing is in a direct message that they closed (chat_direct_list.go).
// Nothing in a thread that is done is fresh or named for the operator: quiet has what they
// have not seen there, in a thread that they opened before or that is for them.
var chatUnreadRows = `WITH RECURSIVE ` + chatMutedGroups + `, marks AS MATERIALIZED (
		SELECT id, kind, mute IS NOT NULL AS muted, COALESCE(mute, 0) AS later, opened, base, MAX(opened, base) AS seq FROM (
		SELECT c.id, c.kind, ` + chatMuteOf + ` AS mute, COALESCE(r.seq, 0) AS opened, ` + chatBase + ` AS base FROM chat_channels c
		LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = c.id AND r.root_id = ''
		LEFT JOIN agent_groups g ON g.id = c.group_id
		WHERE (?2 = '' OR c.id IN (SELECT value FROM json_each(NULLIF(?2, '')))) AND (?3 = 0 OR c.group_id = ?3) AND c.archived_at IS NULL AND g.archived_at IS NULL
		AND CASE c.kind WHEN 'direct' THEN EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = ?1) AND NOT ` + chatIsClosed + `
			ELSE (g.id IS NOT NULL OR c.ungrouped = 1) AND COALESCE(r.follows, 0) <> -1
				AND (?1 <> '` + ChatOperator + `' OR c.private = 0 OR EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = ?1)) END)
	), names AS (
		SELECT m.id, n.seq FROM marks m JOIN chat_mentions n ON n.channel_id = m.id AND n.participant IN (?1, '` + ChatEveryone + `')
			WHERE m.kind <> 'direct' AND (n.participant = ?1 OR n.seq > m.base)
		UNION
		SELECT m.id, p.seq FROM marks m CROSS JOIN chat_posts p ON p.channel_id = m.id AND p.root_id IS NULL AND p.seq > m.seq WHERE m.kind = 'direct'
		UNION
		SELECT m.id, p.seq FROM marks m CROSS JOIN chat_threads t ON t.channel_id = m.id
			LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = m.id AND r.root_id = t.root_id
			CROSS JOIN chat_posts p ON p.root_id = t.root_id AND p.seq > COALESCE(r.seq, 0)
			WHERE m.kind = 'direct' AND t.last_seq > COALESCE(r.seq, 0)
		UNION
		SELECT m.id, p.seq FROM chat_read r CROSS JOIN marks m ON m.id = r.channel_id AND m.kind <> 'direct'
			CROSS JOIN chat_threads t ON t.root_id = r.root_id AND t.last_seq > MAX(r.seq, r.follows)
			CROSS JOIN chat_posts p ON p.root_id = t.root_id AND p.seq > MAX(r.seq, r.follows) AND p.source = ''
			WHERE r.participant = ?1 AND r.root_id <> '' AND r.follows > 0
	), fresh AS (
		SELECT m.id AS channel, p.n, p.id, p.author, p.root_id
		FROM marks m CROSS JOIN chat_posts p ON p.channel_id = m.id AND p.seq > m.seq
		LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = m.id AND r.root_id = ` + chatThreadMarked + ` AND (p.root_id IS NOT NULL OR r.read_at > 0)
		WHERE p.author <> ?1 AND p.deleted_at IS NULL AND p.seq > COALESCE(r.seq, 0)
		AND (COALESCE(r.follows, 0) <> -1 OR p.author = '` + ChatOperator + `')
		AND (p.source = '' OR EXISTS (SELECT 1 FROM names WHERE names.id = m.id AND names.seq = p.seq))
		AND NOT m.muted AND NOT ` + chatThreadIsMuted + ` AND NOT ` + chatThreadIsDone + ` AND ` + chatNotReadAsMail + `
	), named_all AS MATERIALIZED (
		SELECT m.id AS channel, p.n, p.id, p.author, p.root_id, p.seq, CASE WHEN p.root_id IS NULL THEN 0 ELSE COALESCE(r.seq, 0) END AS thread_seq, ` + chatThreadIsDone + ` AS done
		FROM names CROSS JOIN marks m ON m.id = names.id CROSS JOIN chat_posts p ON p.channel_id = names.id AND p.seq = names.seq
		LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = m.id AND r.root_id = ` + chatThreadMarked + ` AND (p.root_id IS NOT NULL OR r.read_at > 0)
		LEFT JOIN chat_mutes q ON ?1 = '` + ChatOperator + `' AND q.channel_id = p.channel_id AND q.root_id = COALESCE(p.root_id, p.id)
		WHERE p.author <> ?1 AND p.deleted_at IS NULL
		AND p.seq > MAX(COALESCE(r.seq, 0), CASE WHEN p.root_id IS NULL THEN m.opened ELSE 0 END)
		AND NOT CASE WHEN q.id IS NULL THEN m.later ELSE q.ends_at IS NOT NULL END
		AND (NOT (m.muted OR (q.id IS NOT NULL AND p.root_id IS NOT NULL)) OR EXISTS (SELECT 1 FROM chat_mentions x WHERE x.participant = ?1 AND x.channel_id = p.channel_id AND x.seq = p.seq))
		AND ` + chatNotReadAsMail + `
	), named AS (
		SELECT * FROM named_all WHERE NOT done
	), quiet AS (
		SELECT channel, COALESCE(root_id, id) AS root_id, seq, thread_seq FROM named_all WHERE done
		UNION
		SELECT m.id, t.root_id, p.seq, r.seq FROM chat_read r CROSS JOIN marks m ON m.id = r.channel_id
			CROSS JOIN chat_threads t ON t.root_id = r.root_id AND t.state = 'done' AND t.last_seq > r.seq
			CROSS JOIN chat_posts p ON p.root_id = t.root_id AND p.seq > r.seq
			WHERE ?1 = '` + ChatOperator + `' AND r.participant = ?1 AND r.root_id <> '' AND r.follows <> -1 AND NOT m.muted AND NOT ` + chatThreadIsMuted + `
			AND p.author <> ?1 AND p.deleted_at IS NULL AND p.source = ''
	) `

// chatThreadMarked is the thread whose mark says that the post p was seen. Who has read a thread
// has seen the post above it, also when they never opened its channel; for an agent, which reads
// by mail and by command, a first post goes by the channel's mark alone. So it does when
// the thread's mark has read_at 0: then the post was marked as unread, and its answers were not.
const chatThreadMarked = `COALESCE(p.root_id, CASE ?1 WHEN '` + ChatOperator + `' THEN p.id END)`

// chatThreadIsDone: the thread of the post p is done, and ?1 is the operator. For an agent
// it makes no difference: it has no other sign of what came there.
const chatThreadIsDone = `(?1 = '` + ChatOperator + `' AND EXISTS (SELECT 1 FROM chat_threads o WHERE o.root_id = COALESCE(p.root_id, p.id) AND o.state = 'done'))`

// chatNotReadAsMail: no message that the participant ?1 has read is the post p, or
// tells of it. Only a direct message can be the post itself.
const chatNotReadAsMail = chatNotAsMailBefore + `x.read_at IS NOT NULL` + chatNotAsMailBetween + `x.read_at IS NOT NULL` + chatNotAsMailAfter

// Its parts, around what makes a message x a read one (chatCrossedQuery has its own).
const (
	chatNotAsMailBefore = `(?1 = '` + ChatOperator + `' OR NOT (
			m.kind = 'direct' AND EXISTS (SELECT 1 FROM agent_messages x WHERE x.chat_post_id = p.id AND x.chat_post_id <> '' AND x.to_agent = ?1 AND `
	chatNotAsMailBetween = `)
			OR EXISTS (SELECT 1 FROM chat_wakes w JOIN agent_messages x ON x.id = w.message_id WHERE w.post_id = p.id AND x.to_agent = ?1 AND `
	chatNotAsMailAfter = `)))`
)

// chatUnreadQuery gives, per channel, a row with what is new in it, and one per
// thread with what names the participant, the channel's own posts as thread ”. And each
// channel's mark, and the done threads with something that was not seen. For an agent it stops
// counting at ChatUnreadMax.
var chatUnreadQuery = chatUnreadRows + `
	SELECT id, '', seq, 0, 0, 0, 0, 0 FROM marks WHERE seq > 0
	UNION ALL
	SELECT channel, '', 0, COUNT(*), 0, 0, 0, 0 FROM fresh WHERE ?1 = '` + ChatOperator + `' GROUP BY channel
	UNION ALL
	SELECT m.id, '', 0, (SELECT COUNT(*) FROM (SELECT 1 FROM fresh f WHERE f.channel = m.id LIMIT ` + chatUnreadMax + `)), 0, 0, 0, 0 FROM marks m WHERE ?1 <> '` + ChatOperator + `'
	UNION ALL
	SELECT channel, COALESCE(root_id, ''), thread_seq, 0, COUNT(*), MAX(seq), 0, COALESCE((SELECT f.seq FROM chat_posts f WHERE f.id = named.root_id), 0) FROM named GROUP BY channel, root_id
	UNION ALL
	SELECT channel, root_id, MAX(thread_seq), 0, COUNT(DISTINCT seq), MAX(seq), 1, COALESCE((SELECT f.seq FROM chat_posts f WHERE f.id = quiet.root_id), 0) FROM quiet GROUP BY channel, root_id`

// ChatUnreadOf returns what is new for the participant, by channel: in those of
// channels, or for nil in every one, that is not read-only. A direct message or a
// private channel that they are not in has none, nor has a channel they left. Every channel that is asked for has its mark.
func ChatUnreadOf(participant string, channels []string) (map[string]*ChatUnread, error) {
	return chatUnreadOf(participant, channels, 0)
}

// chatOnly is ?2 of chatUnreadRows: nil is every channel.
func chatOnly(channels []string) (string, error) {
	if channels == nil {
		return "", nil
	}
	list, err := json.Marshal(channels)
	return string(list), err
}

func chatUnreadOf(participant string, channels []string, groupID int64) (map[string]*ChatUnread, error) {
	only, err := chatOnly(channels)
	if err != nil {
		return nil, err
	}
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
		`SELECT channel_id, seq FROM chat_read WHERE participant = ?1 AND root_id = '' AND (?2 = '' OR channel_id IN (SELECT value FROM json_each(NULLIF(?2, ''))))`, participant, only)
	if err != nil {
		return nil, err
	}
	for _, m := range marks {
		of(m.channel).ReadSeq = m.seq
	}
	rows, err := d.Query(chatUnreadQuery, participant, only, groupID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var channel, root string
		var t ChatUnreadThread
		var posts int
		var quiet bool
		if err := rows.Scan(&channel, &root, &t.ReadSeq, &posts, &t.Named, &t.LastSeq, &quiet, &t.Seq); err != nil {
			return nil, err
		}
		u := of(channel)
		if quiet {
			if u.Quiet == nil {
				u.Quiet = map[string]ChatUnreadThread{}
			}
			u.Quiet[root] = t
			continue
		}
		u.Posts += posts
		u.Named += t.Named
		if root != "" {
			u.Threads[root] = t
		} else {
			u.ReadSeq = max(u.ReadSeq, t.ReadSeq)
		}
	}
	return out, rows.Err()
}

// ChatPostWaitsUnseen reports whether the post names or asks the participant, is in a
// direct message with them or an answer in the operator's own thread, and they have not seen it: whether ChatUnread.Named
// counts it.
func ChatPostWaitsUnseen(participant string, p *ChatPost) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	only, err := chatOnly([]string{p.ChannelID})
	if err != nil {
		return false, err
	}
	var waits bool
	err = d.QueryRow(chatUnreadRows+`SELECT EXISTS (SELECT 1 FROM named WHERE id = ?4)`, participant, only, 0, p.ID).Scan(&waits)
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

// ChatPlaces says where a participant is.
type ChatPlaces struct {
	// Stored are the channels, direct ones too, that keep them as a member.
	Stored map[string]bool
	// Left are the channels that they left.
	Left map[string]bool
}

// chatLeft is chat_read.follows on the row of a channel that was left.
const chatLeft = -1

// ChatPlacesOf returns where the participant is.
func ChatPlacesOf(participant string) (ChatPlaces, error) {
	out := ChatPlaces{Stored: map[string]bool{}, Left: map[string]bool{}}
	d, err := Open()
	if err != nil {
		return out, err
	}
	type place struct {
		id   string
		left bool
	}
	places, err := queryRows(d, func(s rowScanner) (p place, err error) { return p, s.Scan(&p.id, &p.left) },
		`SELECT channel_id, 0 FROM chat_members WHERE participant = ?1
		UNION ALL SELECT channel_id, 1 FROM chat_read WHERE participant = ?1 AND root_id = '' AND follows = ?2`, participant, chatLeft)
	for _, p := range places {
		if p.left {
			out.Left[p.id] = true
		} else {
			out.Stored[p.id] = true
		}
	}
	return out, err
}

// SetChatOperatorIn lets the operator join a channel or leave it; by is who asked.
// They are in an open channel unless they left it, and in a private one when it
// keeps them as a member. Who joins by themselves has read what is there.
func SetChatOperatorIn(channelID, by string, in bool) (changed bool, err error) {
	if err := chatHere(by); err != nil {
		return false, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, channelID)
		if err != nil {
			return err
		}
		if c.Kind == ChatDirect {
			return chatInvalid("a direct message stays between those it was started with")
		}
		if c.ReadOnly() {
			return ErrChatReadOnly
		}
		run := func(query string, args ...any) error {
			res, err := tx.Exec(query, args...)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			changed = changed || n > 0
			return err
		}
		if in {
			err = run(`UPDATE chat_read SET follows = 0 WHERE participant = ? AND channel_id = ? AND root_id = '' AND follows = ?`, ChatOperator, c.ID, chatLeft)
		} else {
			err = run(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at, follows) VALUES (?, ?, '', 0, ?, ?)
				ON CONFLICT DO UPDATE SET follows = excluded.follows WHERE follows <> excluded.follows`, ChatOperator, c.ID, dbTime(now), chatLeft)
		}
		if err == nil && c.Private && in {
			err = run(`INSERT INTO chat_members (channel_id, participant, added_by, added_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				c.ID, ChatOperator, by, dbTime(now))
		} else if err == nil && c.Private {
			err = run(`DELETE FROM chat_members WHERE channel_id = ? AND participant = ?`, c.ID, ChatOperator)
		}
		if err == nil && changed {
			err = chatMembersChangedTx(tx, c.ID)
		}
		if err != nil || !changed || !in || by != ChatOperator {
			return err
		}
		_, err = setChatReadingTx(tx, ChatOperator, ChatReading{ChannelID: c.ID, Seq: c.LastSeq, Threads: true}, now)
		return err
	})
	if err == nil && changed {
		chatReadChanges.Add(1)
		chatChanged()
	}
	return changed, err
}

var chatReadChanges atomic.Int64

// ChatReadChanges rises with every mark that the operator sets, and starts anew with the
// daemon.
func ChatReadChanges() int64 { return chatReadChanges.Load() }

// SetChatRead sets how far a participant has read.
func SetChatRead(participant string, in ChatReading) error {
	if err := chatHere(participant); err != nil {
		return err
	}
	changed := false
	err := withChatReadTx(func(tx *sql.Tx, now time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, in.ChannelID)
		if err != nil {
			return err
		}
		in.Seq = max(0, min(in.Seq, c.LastSeq))
		changed, err = setChatReadingTx(tx, participant, in, now)
		return err
	})
	if err == nil && changed && participant == ChatOperator {
		chatReadChanges.Add(1)
		chatChanged()
	}
	return err
}

// setChatReadingTx sets the mark, and those of the threads when asked to.
func setChatReadingTx(tx *sql.Tx, participant string, in ChatReading, now time.Time) (changed bool, err error) {
	if changed, err = setChatReadTx(tx, participant, in, now); err != nil || !in.Threads {
		return changed, err
	}
	res, err := tx.Exec(`INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at)
		SELECT ?1, t.channel_id, t.root_id, MIN(t.last_seq, ?3), ?4 FROM chat_threads t WHERE t.channel_id = ?2 AND t.last_seq > 0
		ON CONFLICT DO UPDATE SET seq = MAX(seq, excluded.seq), read_at = excluded.read_at WHERE excluded.seq > seq OR read_at = 0`,
		participant, in.ChannelID, in.Seq, dbTime(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return changed || n > 0, err
}

func setChatReadTx(tx *sql.Tx, participant string, in ChatReading, now time.Time) (changed bool, err error) {
	query := `INSERT INTO chat_read (participant, channel_id, root_id, seq, read_at) VALUES (?1, ?2, ?3, ?4, ?5)
		ON CONFLICT DO UPDATE SET seq = MAX(seq, excluded.seq), read_at = excluded.read_at WHERE excluded.seq > seq OR read_at = 0`
	if in.Back {
		// In a thread the time stays, as it speaks of the first post.
		query = `UPDATE chat_read SET seq = ?4, read_at = CASE root_id WHEN '' THEN ?5 ELSE read_at END WHERE participant = ?1 AND channel_id = ?2 AND root_id = ?3 AND seq > ?4`
	}
	res, err := tx.Exec(query, participant, in.ChannelID, in.Thread, in.Seq, dbTime(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || !in.Back || in.Thread != "" {
		return n > 0, err
	}
	// The first posts from there on are not seen by their threads' marks either (chatThreadMarked).
	res, err = tx.Exec(`UPDATE chat_read SET read_at = 0 WHERE participant = ?1 AND channel_id = ?2 AND root_id <> '' AND read_at > 0
		AND (SELECT p.seq FROM chat_posts p WHERE p.id = chat_read.root_id) > ?3`, participant, in.ChannelID, in.Seq)
	if err != nil {
		return false, err
	}
	first, err := res.RowsAffected()
	return n+first > 0, err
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

// ChatThreadReadSeq is up to where the participant read the thread, 0 when they never did.
func ChatThreadReadSeq(participant, channelID, root string) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	var seq int64
	err = d.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM chat_read WHERE participant = ? AND channel_id = ? AND root_id = ?`, participant, channelID, root).Scan(&seq)
	return seq, err
}
