package db

import (
	"database/sql"
	"time"
)

// The stored files of messages and of posts in the chat lie in one folder and count
// together. A direct message is both, with the same file.

const messageFilesOfAgents = `SELECT a.storage_path AS path, a.size_bytes AS size, m.from_agent AS agent
		FROM agent_message_attachments a JOIN agent_messages m ON m.id = a.message_id
		WHERE m.from_agent <> '' AND NOT EXISTS (SELECT 1 FROM operator_agent_messages o WHERE o.message_id = m.id)
	UNION SELECT f.storage_path, f.size_bytes, p.author FROM chat_post_files f JOIN chat_posts p ON p.id = f.post_id
		WHERE p.author <> '` + ChatOperator + `' AND f.storage_path <> ''`

// MessageFilesUsed is how much is stored for all agents, and for one of them.
type MessageFilesUsed struct{ Bytes, Files, AgentBytes, AgentFiles int64 }

// MessageFileUsage counts the files that agents sent, in messages and in the chat. The
// operator's do not count, nor those from other machines, which have a limit of their own.
func MessageFileUsage(agentID string) (u MessageFilesUsed, err error) {
	d, err := Open()
	if err != nil {
		return u, err
	}
	err = d.QueryRow(`SELECT COALESCE(SUM(size), 0), COUNT(*), COALESCE(SUM(size) FILTER (WHERE agent = ?1), 0), COUNT(*) FILTER (WHERE agent = ?1)
		FROM (`+messageFilesOfAgents+`)`, agentID).Scan(&u.Bytes, &u.Files, &u.AgentBytes, &u.AgentFiles)
	return u, err
}

// MessageFilesOfSize returns where files of that size lie, a few of them.
func MessageFilesOfSize(size int64) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (path string, err error) { return path, s.Scan(&path) },
		`SELECT storage_path FROM agent_message_attachments WHERE size_bytes = ?1
		UNION SELECT storage_path FROM chat_post_files WHERE size_bytes = ?1 AND storage_path <> '' LIMIT 8`, size)
}

// MessageFile is a stored file with where it was sent: a message, a post, or both.
type MessageFile struct {
	Path, Name string
	Size       int64
	// Agent sent it: an agent's id, ChatOperator, or "" for one from another machine.
	Agent     string
	MessageID int64
	PostID    string
	SentAt    time.Time
}

// ListMessageFiles returns the stored files, the largest first.
func ListMessageFiles() ([]MessageFile, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (f MessageFile, err error) {
		var at dbTimestamp
		err = s.Scan(&f.Path, &f.Name, &f.Size, &f.Agent, &f.MessageID, &f.PostID, &at)
		f.SentAt = at.Time()
		return f, err
	}, `SELECT path, MAX(name), MAX(size), MAX(agent), MAX(message), MAX(post), MIN(at) FROM (
			SELECT a.storage_path AS path, a.filename AS name, a.size_bytes AS size, m.id AS message, '' AS post, m.created_at AS at,
				CASE WHEN EXISTS (SELECT 1 FROM operator_agent_messages o WHERE o.message_id = m.id) THEN '`+ChatOperator+`' ELSE m.from_agent END AS agent
			FROM agent_message_attachments a JOIN agent_messages m ON m.id = a.message_id
			UNION ALL SELECT f.storage_path, f.filename, f.size_bytes, 0, p.id, p.created_at, p.author
			FROM chat_post_files f JOIN chat_posts p ON p.id = f.post_id WHERE f.storage_path <> '')
		GROUP BY path ORDER BY MAX(size) DESC, path`)
}

// ForgetMessageFile takes a file off its message and post, which stay. A post goes on
// showing the name, as of a file that is gone.
func ForgetMessageFile(path string) error {
	return withChatTx(func(tx *sql.Tx, _ time.Time) error {
		if _, err := tx.Exec(`DELETE FROM agent_message_attachments WHERE storage_path = ?`, path); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE chat_post_files SET storage_path = '', size_bytes = 0 WHERE storage_path = ?`, path)
		return err
	})
}
