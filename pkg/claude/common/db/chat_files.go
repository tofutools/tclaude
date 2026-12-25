package db

import (
	"database/sql"
	"errors"
	"strings"
)

// ChatFile is a file on a post. Its bytes lie at StoragePath, in the daemon's
// private folder for files of messages.
type ChatFile struct {
	ID          int64
	PostID      string
	Filename    string
	ContentType string
	SizeBytes   int64
	StoragePath string
}

const chatFileSelect = `SELECT id, post_id, filename, content_type, size_bytes, storage_path FROM chat_post_files`

func scanChatFile(s rowScanner) (f ChatFile, err error) {
	err = s.Scan(&f.ID, &f.PostID, &f.Filename, &f.ContentType, &f.SizeBytes, &f.StoragePath)
	return f, err
}

func addChatFilesTx(tx *sql.Tx, postID string, files []ChatFile) error {
	for i, f := range files {
		if _, err := tx.Exec(`INSERT INTO chat_post_files (post_id, ordinal, filename, content_type, size_bytes, storage_path)
			VALUES (?, ?, ?, ?, ?, ?)`, postID, i, f.Filename, f.ContentType, f.SizeBytes, f.StoragePath); err != nil {
			return err
		}
	}
	return nil
}

func listChatFiles(where string, args ...any) ([]ChatFile, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(chatFileSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ChatFile
	for rows.Next() {
		f, err := scanChatFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ChatFilesOf returns the posts' files by post, in the order they were sent.
func ChatFilesOf(posts []*ChatPost) (map[string][]ChatFile, error) {
	out := map[string][]ChatFile{}
	if len(posts) == 0 {
		return out, nil
	}
	ids := make([]any, 0, len(posts))
	for _, p := range posts {
		ids = append(ids, p.ID)
	}
	files, err := listChatFiles(` WHERE post_id IN (?`+strings.Repeat(", ?", len(ids)-1)+`) ORDER BY post_id, ordinal`, ids...)
	for _, f := range files {
		out[f.PostID] = append(out[f.PostID], f)
	}
	return out, err
}

// ListAllChatFiles returns every post's files.
func ListAllChatFiles() ([]ChatFile, error) { return listChatFiles("") }

// GetChatFile returns one file of one post, or nil if the post has no such
// file.
func GetChatFile(postID string, id int64) (*ChatFile, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	f, err := scanChatFile(d.QueryRow(chatFileSelect+` WHERE post_id = ? AND id = ?`, postID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &f, nil
}

// ChatFilesUsed is how much is stored for the agents' posts, and for one
// author's.
type ChatFilesUsed struct{ Bytes, Files, AuthorBytes, AuthorFiles int64 }

// ChatFileUsage counts the files on the agents' posts. The operator's do not
// count, nor those of ordinary messages (ChatMail.Message).
func ChatFileUsage(author string) (u ChatFilesUsed, err error) {
	d, err := Open()
	if err != nil {
		return u, err
	}
	err = d.QueryRow(`SELECT COALESCE(SUM(f.size_bytes), 0), COUNT(*),
			COALESCE(SUM(f.size_bytes) FILTER (WHERE p.author = ?1), 0), COUNT(*) FILTER (WHERE p.author = ?1)
		FROM chat_post_files f JOIN chat_posts p ON p.id = f.post_id WHERE p.author <> ?2 AND COALESCE(NULLIF(p.mail, '') ->> 'message', 0) = 0`, author, ChatOperator).
		Scan(&u.Bytes, &u.Files, &u.AuthorBytes, &u.AuthorFiles)
	return u, err
}
