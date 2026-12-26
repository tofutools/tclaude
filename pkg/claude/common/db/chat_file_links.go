package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// SetChatPostFileLinks stores the checked file links of a post whose text is body. A post that
// was changed or deleted meanwhile keeps none, as they are places in the text.
//
// The post has no new version by it: agents see versions, and its author could tell from one
// that the check found the file. ShowChatFileLinks gives it one in any case.
func SetChatPostFileLinks(id, body string, links []HumanFileLink) error {
	d, err := Open()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(links)
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE chat_posts SET file_links = ? WHERE id = ? AND body = ? AND deleted_at IS NULL`, string(encoded), id, body)
	return err
}

// ShowChatFileLinks gives a post a new version, so that a page that has it reads it again.
func ShowChatFileLinks(id string) error {
	return withChatTx(func(tx *sql.Tx, _ time.Time) error {
		p, c, err := chatPostToChangeTx(tx, id)
		if errors.Is(err, ErrChatPostNotFound) || errors.Is(err, ErrChatReadOnly) {
			return nil
		} else if err != nil {
			return err
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE chat_posts SET version = ? WHERE id = ?`, version, p.ID)
		return err
	})
}
