package db

import "database/sql"

// ChatUnseen is what an agent has not seen of a thread, or of the posts that start
// threads in a direct message.
type ChatUnseen struct {
	Posts int
	// Authors is how many wrote them.
	Authors int
	// After is the seq before the oldest of them: reading from there shows them all.
	After int64
	// Whole is how many posts a thread has that the agent has not been in, neither
	// reading nor writing, when posts that they have not seen come before the one that
	// names them. Else 0.
	Whole int
}

// ChatUnseenIn counts the posts that the agent has neither opened nor read as mail: in
// the thread, or with root "" among the channel's own posts. A thread counts from the
// agent's mark in it, or else from the first post there that is theirs or names them.
// Their own do not count, nor with before > 0 those from that seq on.
func ChatUnseenIn(agentID, channelID, root string, before int64) (ChatUnseen, error) {
	var u ChatUnseen
	d, err := Open()
	if err != nil {
		return u, err
	}
	var first sql.NullInt64
	err = d.QueryRow(chatUnseenQuery, agentID, channelID, root, before).Scan(&u.Posts, &u.Authors, &first, &u.Whole)
	if first.Valid {
		u.After = first.Int64 - 1
	}
	return u, err
}

// ?1 is the agent, ?2 the channel, ?3 the thread or ”, ?4 the seq to count up to or 0.
var chatUnseenQuery = `WITH thread AS (
		SELECT id, seq, author, deleted_at FROM chat_posts WHERE id = ?3 AND ?3 <> ''
		UNION ALL SELECT id, seq, author, deleted_at FROM chat_posts WHERE root_id = ?3 AND ?3 <> ''
	), m AS (SELECT c.kind, COALESCE(r.seq, 0) AS opened, MAX(COALESCE(r.seq, 0), ` + chatBase + `) AS top,
		(SELECT seq FROM chat_read WHERE participant = ?1 AND channel_id = ?2 AND root_id = ?3 AND ?3 <> '') AS answers,
		(SELECT MIN(seq) FROM thread WHERE author = ?1) AS wrote,
		(SELECT MIN(t.seq) FROM thread t JOIN chat_mentions x ON x.post_id = t.id AND x.channel_id = ?2 AND x.participant = ?1 OR x.post_id = t.id AND x.channel_id = ?2 AND x.participant = '` + ChatEveryone + `' AND x.seq > ` + chatBase + `) AS named
		FROM chat_channels c LEFT JOIN chat_read r ON r.participant = ?1 AND r.channel_id = c.id AND r.root_id = '' WHERE c.id = ?2
	), start AS (
		SELECT kind, opened, top, COALESCE(answers, MIN(COALESCE(wrote, named), COALESCE(named, wrote)) - 1, 0) AS answers, answers IS NULL AND wrote IS NULL AS never FROM m
	), own AS (
		SELECT p.id, p.seq, p.author, p.deleted_at FROM start m CROSS JOIN chat_posts p ON ?3 = '' AND p.channel_id = ?2 AND p.root_id IS NULL AND p.seq > m.top
		UNION ALL
		SELECT p.id, p.seq, p.author, p.deleted_at FROM start m CROSS JOIN chat_posts p ON p.id = ?3 AND ?3 <> '' AND p.seq > MAX(m.top, m.answers)
		UNION ALL
		SELECT p.id, p.seq, p.author, p.deleted_at FROM start m CROSS JOIN chat_posts p ON p.root_id = ?3 AND ?3 <> '' AND p.seq > m.answers)
	SELECT COUNT(*), COUNT(DISTINCT p.author), MIN(p.seq),
		COALESCE((SELECT CASE WHEN s.never AND SUM(t.seq <= s.answers AND NOT (t.id = ?3 AND t.seq <= s.opened)) > 0 THEN COUNT(*) ELSE 0 END FROM start s CROSS JOIN thread t WHERE t.deleted_at IS NULL), 0)
	FROM start m CROSS JOIN own p WHERE p.author <> ?1 AND p.deleted_at IS NULL AND (?4 = 0 OR p.seq < ?4) AND ` + chatNotReadAsMail
