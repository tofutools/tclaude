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
		WHERE p.author <> '` + ChatOperator + `' AND p.author NOT LIKE '` + chatElsewherePrefix + `%' AND f.storage_path <> ''`

// SentFile is a stored file that counts for whoever sent it.
type SentFile struct {
	Path string
	Size int64
	// Mine: the sender that was asked for sent it.
	Mine bool
}

func scanSentFile(s rowScanner) (f SentFile, err error) { return f, s.Scan(&f.Path, &f.Size, &f.Mine) }

// MessageFilesOfAgents returns the files that agents sent, in messages and in the chat. The
// operator's do not count, nor those from other machines, which have a limit of their own.
func MessageFilesOfAgents(agentID string) ([]SentFile, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanSentFile, `SELECT path, size, agent = ? FROM (`+messageFilesOfAgents+`)`, agentID)
}

// ChatFilesFromMachine returns the files on posts here that somebody of another machine wrote.
func ChatFilesFromMachine(machine string) ([]SentFile, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanSentFile, `SELECT f.storage_path, f.size_bytes, 1 FROM chat_post_files f JOIN chat_posts p ON p.id = f.post_id
		WHERE f.storage_path <> '' AND (p.author = ?1 OR p.author LIKE ?1 || '/agent:%')`, ChatElsewhere{Machine: machine}.String())
}

// MessageFilesOfSize returns where files of that size lie, those on notifications too. Many
// can be names of one file.
func MessageFilesOfSize(size int64) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (path string, err error) { return path, s.Scan(&path) },
		`SELECT storage_path FROM agent_message_attachments WHERE size_bytes = ?1
		UNION SELECT storage_path FROM chat_post_files WHERE size_bytes = ?1 AND storage_path <> ''
		UNION SELECT storage_path FROM human_message_attachments WHERE size_bytes = ?1`, size)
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
