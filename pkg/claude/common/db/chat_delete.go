package db

import "database/sql"

// ChatCounts is how much there is in a group's channels, private ones included.
type ChatCounts struct {
	Channels int   `json:"channels"`
	Private  int   `json:"private_channels"`
	Posts    int   `json:"posts"`
	Files    int   `json:"files"`
	Bytes    int64 `json:"bytes"`
}

const chatCountsQuery = `SELECT (SELECT COUNT(*) FROM chat_channels WHERE group_id = ?1),
	(SELECT COUNT(*) FROM chat_channels WHERE group_id = ?1 AND private = 1),
	(SELECT COUNT(*) FROM chat_channels c CROSS JOIN chat_posts p ON p.channel_id = c.id WHERE c.group_id = ?1 AND p.deleted_at IS NULL),
	COUNT(f.id), COALESCE(SUM(f.size_bytes), 0)
	FROM chat_channels c CROSS JOIN chat_posts p ON p.channel_id = c.id CROSS JOIN chat_post_files f ON f.post_id = p.id WHERE c.group_id = ?1`

func scanChatCounts(s rowScanner) (n ChatCounts, err error) {
	err = s.Scan(&n.Channels, &n.Private, &n.Posts, &n.Files, &n.Bytes)
	return n, err
}

// CountGroupChat counts what DeleteAgentGroupAndChat would delete.
func CountGroupChat(groupID int64) (ChatCounts, error) {
	d, err := Open()
	if err != nil {
		return ChatCounts{}, err
	}
	return scanChatCounts(d.QueryRow(chatCountsQuery, groupID))
}

// DeleteAgentGroupAndChat is DeleteAgentGroup that deletes the group's channels too, with
// their posts and the notices of them in the mailboxes. It returns what went, and the
// files, whose bytes are the caller's to remove. Direct messages stay: they are no group's.
func DeleteAgentGroupAndChat(name string) (n ChatCounts, files []ChatFile, err error) {
	err = deleteAgentGroup(name, func(tx *sql.Tx, groupID int64) (err error) {
		if n, err = scanChatCounts(tx.QueryRow(chatCountsQuery, groupID)); err != nil {
			return err
		}
		const posts = `SELECT p.id FROM chat_channels c CROSS JOIN chat_posts p ON p.channel_id = c.id WHERE c.group_id = ?1`
		if files, err = queryRows(tx, scanChatFile, chatFileSelect+` WHERE post_id IN (`+posts+`)`, groupID); err != nil {
			return err
		}
		for _, query := range []string{
			// What told agents of the posts has no text of its own, read or not. One that
			// is being delivered stays.
			`DELETE FROM agent_messages WHERE chat_wake = 1 AND (nudge_claimed_at IS NULL OR delivered_at IS NOT NULL)
				AND id IN (SELECT message_id FROM chat_wakes WHERE post_id IN (` + posts + `))`,
			// The answers first: a thread's first post takes them along one by one.
			`DELETE FROM chat_posts WHERE root_id IS NOT NULL AND channel_id IN (SELECT id FROM chat_channels WHERE group_id = ?1)`,
			`DELETE FROM chat_posts WHERE channel_id IN (SELECT id FROM chat_channels WHERE group_id = ?1)`,
			`DELETE FROM chat_channels WHERE group_id = ?1`,
		} {
			if _, err := tx.Exec(query, groupID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ChatCounts{}, nil, err
	}
	chatReadChanges.Add(1)
	chatChanged()
	return n, files, nil
}
