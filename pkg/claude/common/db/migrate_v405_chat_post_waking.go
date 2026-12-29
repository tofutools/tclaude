package db

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Until v405 the words counted at the start of a post alone.
var chatWakingV404 = regexp.MustCompile(`(?i)^\s*@(silent|only)(?:$|[^\p{L}\p{N}_./@-]|[./@-](?:$|[^\p{L}\p{N}_]))`)

// migrateV404toV405 adds the word in a post that chose whom it woke (ChatPost.Waking). To go back,
// drop the column.
func migrateV404toV405(d *sql.DB) error {
	const about = "migrate v404→v405 (chat post waking)"
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("%s: begin: %w", about, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`ALTER TABLE chat_posts ADD COLUMN waking TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	rows, err := tx.Query(`SELECT n, body FROM chat_posts WHERE source = '' AND (body LIKE '%@silent%' OR body LIKE '%@only%')`)
	if err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	words := map[int64]string{}
	for rows.Next() {
		var n int64
		var body string
		if err := rows.Scan(&n, &body); err != nil {
			_ = rows.Close()
			return fmt.Errorf("%s: %w", about, err)
		}
		if m := chatWakingV404.FindStringSubmatch(body); m != nil {
			words[n] = strings.ToLower(m[1])
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	for n, word := range words {
		if _, err := tx.Exec(`UPDATE chat_posts SET waking = ? WHERE n = ?`, word, n); err != nil {
			return fmt.Errorf("%s: %w", about, err)
		}
	}
	if _, err := tx.Exec(`UPDATE schema_version SET version = 405`); err != nil {
		return fmt.Errorf("%s: %w", about, err)
	}
	return tx.Commit()
}
