package db

import (
	"database/sql"
	"errors"
	"time"
)

// Whoever on a linked machine is asked or named by a post here, or is in its thread, is told by
// their own machine. The post is stored together with whom it is for, and the daemon tells the
// machines from that: so a stop in between loses nothing. A question is told of twice, the second
// time when it is settled.

// ChatNotice is somebody on a linked machine whom a post is for.
type ChatNotice struct {
	ID   int64
	Post *ChatPost
	// Participant is a ChatElsewhere.
	Participant string
	// Why is ChatWakeAsked, ChatWakeNamed or ChatWakeThread.
	Why string
	// Asking: their machine was told of the question. Settled: the thread doesn't wait for them
	// because of it any more.
	Asking, Settled bool
	EnvelopeID      string
	CreatedAt       time.Time
}

func addChatNoticesTx(tx *sql.Tx, p *ChatPost, notices []ChatNotice, now time.Time) error {
	for _, n := range notices {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_notices (post_id, participant, why, state, created_at) VALUES (?, ?, ?, 'new', ?)`,
			p.ID, n.Participant, n.Why, dbTime(now)); err != nil {
			return err
		}
	}
	return nil
}

// chatNoticeSettled is the condition for a notice n, with its post p, whose question is no more.
var chatNoticeSettled = `NOT (` + chatLiveQuestion("p") + ` AND EXISTS (SELECT 1 FROM chat_threads t
	WHERE t.root_id = COALESCE(p.root_id, p.id) AND t.state = 'open' AND t.waits_for = n.participant))`

// OpenChatNotices lists the oldest notices with which there is something to do: those that no
// machine was told of, and the questions that were told of and are settled.
func OpenChatNotices(most int) ([]ChatNotice, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	type row struct {
		ChatNotice
		post string
	}
	rows, err := queryRows(d, func(s rowScanner) (r row, err error) {
		var created dbTimestamp
		err = s.Scan(&r.ID, &r.post, &r.Participant, &r.Why, &r.Asking, &r.Settled, &r.EnvelopeID, &created)
		r.CreatedAt = created.Time()
		return r, err
	}, `SELECT n.id, n.post_id, n.participant, n.why, n.state = 'asking', n.why = 'asked' AND `+chatNoticeSettled+`, n.envelope_id, n.created_at
		FROM chat_notices n CROSS JOIN chat_posts p ON p.id = n.post_id
		WHERE n.state <> 'over' AND (n.state = 'new' OR `+chatNoticeSettled+`) ORDER BY n.id LIMIT ?`, most)
	if err != nil {
		return nil, err
	}
	out := make([]ChatNotice, 0, len(rows))
	for _, r := range rows {
		if r.Post, err = getChatPost(d, r.post); errors.Is(err, ErrChatPostNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, r.ChatNotice)
	}
	return out, nil
}

// ChatNoticeSent keeps with which envelope a notice went out. A question stays open until it is
// settled, and anything else is over with that.
func ChatNoticeSent(id int64, envelope string) error {
	return chatNoticeUpdate(`UPDATE chat_notices SET envelope_id = ?2, state = CASE why WHEN 'asked' THEN 'asking' ELSE 'over' END WHERE id = ?1`, id, envelope)
}

// ChatNoticeOver ends a notice: nobody is to be told of it (any more).
func ChatNoticeOver(id int64) error {
	return chatNoticeUpdate(`UPDATE chat_notices SET state = 'over' WHERE id = ?`, id)
}

func chatNoticeUpdate(query string, args ...any) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(query, args...)
	return err
}

// ChatNoticeOfEnvelope is what the envelope tells of, nil when it is none or its post is gone.
func ChatNoticeOfEnvelope(envelope string) (*ChatNotice, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	n, post := &ChatNotice{EnvelopeID: envelope}, ""
	err = d.QueryRow(`SELECT id, post_id, participant, why FROM chat_notices WHERE envelope_id = ? AND envelope_id <> ''`, envelope).Scan(&n.ID, &post, &n.Participant, &n.Why)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil {
		n.Post, err = getChatPost(d, post)
	}
	if err != nil {
		return nil, err
	}
	return n, nil
}
