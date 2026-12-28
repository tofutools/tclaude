package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// A message that its recipient hasn't read yet can be taken back or get another text. If it is
// a direct message in the chat too, both change together.

// NudgeCancelReasonTakenBack marks a message that was taken back. It counts as read, so that
// nothing sends it, reminds of it or, for an agent that comes back, revives it. Its text says
// what became of it.
const NudgeCancelReasonTakenBack = "taken back"

var (
	// ErrMailRead: it was read, or taken back, before.
	ErrMailRead = errors.New("the message was read already")
	// ErrMailOnItsWay: its notice is just being sent, or it went to another machine.
	ErrMailOnItsWay = errors.New("the message is on its way")
)

// TakenBack reports whether the message was taken back.
func (m *AgentMessage) TakenBack() bool { return m.NudgeCancelReason == NudgeCancelReasonTakenBack }

// MessageOfChatPost returns the message that is the direct message, nil for any other post.
func MessageOfChatPost(postID string) (*AgentMessage, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	m, err := scanAgentMessage(d.QueryRow(`SELECT `+agentMessageColumns+` FROM agent_messages
		WHERE chat_post_id = ? AND chat_post_id <> '' AND chat_wake = 0`, postID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

// TellsOfChatPost reports whether the message only tells of posts in a channel.
func TellsOfChatPost(messageID int64) (yes bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS(SELECT 1 FROM agent_messages WHERE id = ? AND chat_wake = 1)`, messageID).Scan(&yes)
	return yes, err
}

// TakeBackMail empties an unread message, and the post that it is. note is what is there
// instead. files are those that nothing else needs any more.
func TakeBackMail(id int64, by, note string) (files []string, err error) {
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		if files, err = takeBackMailTx(tx, id, note, now); err != nil {
			return err
		}
		post, err := postOfMailTx(tx, id)
		if err != nil || post == "" {
			return err
		}
		_, err = deleteChatPostTx(tx, now, post, by)
		return err
	})
	return files, err
}

// ReplaceMail gives an unread message that is no post in the chat another text.
func ReplaceMail(id int64, body string) error {
	return withChatTx(func(tx *sql.Tx, _ time.Time) error { return replaceMailTx(tx, id, body) })
}

func postOfMailTx(tx *sql.Tx, id int64) (post string, err error) {
	err = tx.QueryRow(`SELECT chat_post_id FROM agent_messages WHERE id = ? AND chat_wake = 0`, id).Scan(&post)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return post, err
}

// mailUnread is a message that can still be changed.
const mailUnread = `read_at IS NULL AND nudge_claimed_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM federation_mail_custody c WHERE json_extract(c.payload, '$.local_message') = agent_messages.id)`

func takeBackMailTx(tx *sql.Tx, id int64, note string, now time.Time) (files []string, err error) {
	at := dbTime(now)
	res, err := tx.Exec(`UPDATE agent_messages SET subject = '', body = ?1, read_at = ?2, nudge_cancelled_at = ?2, nudge_cancel_reason = ?3,
		processed_at = CASE WHEN regular_send = 1 THEN COALESCE(processed_at, ?2) ELSE processed_at END
		WHERE id = ?4 AND `+mailUnread, note, at, NudgeCancelReasonTakenBack, id)
	if err := mailChangedTx(tx, id, res, err); err != nil {
		return nil, err
	}
	files, err = queryRows(tx, func(s rowScanner) (path string, err error) { return path, s.Scan(&path) },
		`SELECT storage_path FROM agent_message_attachments WHERE message_id = ?`, id)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`DELETE FROM agent_message_attachments WHERE message_id = ?`, id)
	return files, err
}

func replaceMailTx(tx *sql.Tx, id int64, body string) error {
	res, err := tx.Exec(`UPDATE agent_messages SET body = ? WHERE id = ? AND `+mailUnread, body, id)
	return mailChangedTx(tx, id, res, err)
}

// mailChangedTx says why a message was not changed.
func mailChangedTx(tx *sql.Tx, id int64, res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	var read bool
	err = tx.QueryRow(`SELECT read_at IS NOT NULL FROM agent_messages WHERE id = ?`, id).Scan(&read)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("no message #%d", id)
	case err != nil:
		return err
	case read:
		return ErrMailRead
	}
	return ErrMailOnItsWay
}
