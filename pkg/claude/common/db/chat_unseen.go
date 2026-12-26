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
}

// ChatUnseenIn counts the posts that the agent has neither opened nor read as mail: in
// the thread, or with root "" among the channel's own posts. Its own do not count, nor with before > 0 those from that seq
// on.
func ChatUnseenIn(agentID, channelID, root string, before int64) (ChatUnseen, error) {
	var u ChatUnseen
	d, err := Open()
	if err != nil {
		return u, err
	}
	var first sql.NullInt64
	err = d.QueryRow(`WITH m AS (SELECT kind,
			COALESCE((SELECT seq FROM chat_read WHERE participant = ?1 AND channel_id = ?2 AND root_id = ''), 0) AS top,
			COALESCE((SELECT seq FROM chat_read WHERE participant = ?1 AND channel_id = ?2 AND root_id = ?3 AND ?3 <> ''), 0) AS answers
			FROM chat_channels WHERE id = ?2),
		own AS (
			SELECT p.id, p.seq, p.author, p.deleted_at FROM m CROSS JOIN chat_posts p ON ?3 = '' AND p.channel_id = ?2 AND p.root_id IS NULL AND p.seq > m.top
			UNION ALL
			SELECT p.id, p.seq, p.author, p.deleted_at FROM m CROSS JOIN chat_posts p ON p.id = ?3 AND ?3 <> '' AND p.seq > MAX(m.top, m.answers)
			UNION ALL
			SELECT p.id, p.seq, p.author, p.deleted_at FROM m CROSS JOIN chat_posts p ON p.root_id = ?3 AND ?3 <> '' AND p.seq > m.answers)
		SELECT COUNT(*), COUNT(DISTINCT p.author), MIN(p.seq) FROM m CROSS JOIN own p WHERE p.author <> ?1 AND p.deleted_at IS NULL AND (?4 = 0 OR p.seq < ?4) AND `+chatNotReadAsMail,
		agentID, channelID, root, before).Scan(&u.Posts, &u.Authors, &first)
	if first.Valid {
		u.After = first.Int64 - 1
	}
	return u, err
}

// ChatPostOfMessage returns the direct message in the chat that the mail is, nil for
// any other mail.
func ChatPostOfMessage(messageID int64) (*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var id string
	if err := d.QueryRow(`SELECT COALESCE((SELECT chat_post_id FROM agent_messages WHERE id = ?), '')`, messageID).Scan(&id); err != nil || id == "" {
		return nil, err
	}
	return getChatPost(d, id)
}
