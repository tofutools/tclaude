package db

import (
	"database/sql"
	"time"
)

// NameInChatPost counts somebody as named in a post who came into the channel after it was
// written, and wakes them as if they had been there, or not if wake has no Why. It reports whether that is new.
func NameInChatPost(postID, name string, wake ChatWake) (added bool, err error) {
	if err := chatHere(wake.AgentID); err != nil {
		return false, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, postID)
		if err != nil || !p.DeletedAt.IsZero() || wake.AgentID == p.Author {
			return err
		}
		if added, err = chatRowsChanged(tx, `INSERT OR IGNORE INTO chat_mentions (participant, channel_id, seq, post_id, name) VALUES (?, ?, ?, ?, ?)`,
			wake.AgentID, p.ChannelID, p.Seq, p.ID, name); err != nil || !added {
			return err
		}
		if err := chatFollowAgainTx(tx, c.ID, p.Thread(), wake.AgentID); err != nil {
			return err
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE id = ?`, version, p.ID); err != nil {
			return err
		}
		if wake.Why == "" {
			return nil
		}
		return addChatWakesTx(tx, p, c.GroupID, []ChatWake{wake}, now)
	})
	return added && err == nil, err
}
