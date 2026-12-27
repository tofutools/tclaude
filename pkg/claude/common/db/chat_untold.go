package db

import (
	"database/sql"
	"time"
)

// A question to somebody on another machine who will not answer it, as nobody there told them or
// the channel is not open to them any more. The thread goes on waiting, and says so, until
// somebody else is asked in it, somebody answers or the question ends.

const (
	// ChatUntoldRefused: their machine did not take the question.
	ChatUntoldRefused = "refused"
	// ChatUntoldClosed: they can't read the channel any more.
	ChatUntoldClosed = "closed"
)

// ChatAskedThere is a thread that waits for somebody on another machine because of a question.
type ChatAskedThere struct {
	Thread, Channel, Question string
	// Asker is who asked.
	Asker string
	// Participant is a ChatElsewhere.
	Participant string
	Untold      string
	// Refused: the notice of it did not get there and is not sent again.
	Refused bool
	// envelope is that of the notice, "" for none.
	envelope string
}

// ListChatAskedThere lists the open questions to people on other machines. One of which their
// machine could not be told before the given time counts as refused.
func ListChatAskedThere(before time.Time) ([]ChatAskedThere, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (q ChatAskedThere, err error) {
		return q, s.Scan(&q.Thread, &q.Channel, &q.Question, &q.Asker, &q.Participant, &q.Untold, &q.Refused, &q.envelope)
	}, `SELECT t.root_id, t.channel_id, n.post_id, a.author, t.waits_for, t.waits_untold,
			CASE WHEN n.envelope_id = '' THEN n.created_at < ?2 ELSE COALESCE(b.state IN ('`+FedOutboxRefused+`', '`+FedOutboxExpired+`'), 0) END, n.envelope_id
		FROM chat_threads t
		CROSS JOIN chat_notices n ON n.id = (SELECT MAX(l.id) FROM chat_notices l WHERE l.root_id = t.root_id AND l.participant = t.waits_for AND l.why = 'asked' AND l.confirm = 0)
		CROSS JOIN chat_posts a ON a.id = n.post_id
		LEFT JOIN federation_outbox b ON b.envelope_id = n.envelope_id
		WHERE t.state = 'open' AND t.waits_for <> '' AND t.waits_for >= ?1 AND substr(t.waits_for, 1, length(?1)) = ?1 AND NOT `+chatNoticeSettled+`
		ORDER BY n.id`, chatElsewherePrefix, dbTime(before))
}

// ChatNoticeNotTheirs is why a notice in the outbox was refused here: they can't read the channel, or
// the post is gone.
const ChatNoticeNotTheirs = "the post is not for them any more"

// SendChatNoticeAgain has the notice of a question go out that was refused here, now that they can
// read the channel again. It reports whether it does.
func SendChatNoticeAgain(q ChatAskedThere, now time.Time) (bool, error) {
	if q.envelope == "" {
		return false, nil
	}
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE federation_outbox SET state = ?1, last_error = '', next_attempt_at = ?2, updated_at = ?2
		WHERE envelope_id = ?3 AND state = ?4 AND last_error = ?5 AND expires_at > ?2`, FedOutboxQueued, dbTime(now), q.envelope, FedOutboxRefused, ChatNoticeNotTheirs)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetChatUntold keeps why the question will not be answered, or "" that it can be again. It
// reports whether that is new, and changes nothing once the thread waits for something else.
func SetChatUntold(q ChatAskedThere, why string) (changed bool, err error) {
	err = withChatTx(func(tx *sql.Tx, _ time.Time) error {
		var version int64
		if err := tx.QueryRow(`SELECT version + 1 FROM chat_channels WHERE id = ?`, q.Channel).Scan(&version); err != nil {
			return err
		}
		changed, err = chatRowsChanged(tx, `UPDATE chat_threads SET waits_untold = ?1, version = ?2 WHERE root_id = ?3 AND state = 'open' AND waits_for = ?4 AND waits_untold <> ?1
			AND NOT EXISTS (SELECT 1 FROM chat_posts p JOIN chat_posts a ON a.id = ?5 WHERE p.root_id = ?3 AND p.seq > a.seq AND `+chatLiveQuestion("p")+`)`,
			why, version, q.Thread, q.Participant, q.Question)
		if err != nil || !changed {
			return err
		}
		_, err := tx.Exec(`UPDATE chat_channels SET version = ? WHERE id = ?`, version, q.Channel)
		return err
	})
	return changed, err
}
