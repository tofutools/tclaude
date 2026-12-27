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
	ID int64
	// Group is the identity (grp_…) of the group that the channel is in. All of these stay when
	// the post is gone.
	Post, Thread, Channel, Group string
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

func addChatNoticesTx(tx *sql.Tx, p *ChatPost, groupID int64, notices []ChatNotice, now time.Time) error {
	for _, n := range notices {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_notices (post_id, root_id, channel_id, group_ref, participant, why, state, created_at)
			VALUES (?, ?, ?, COALESCE((SELECT opaque_id FROM federation_group_identities WHERE group_id = ?), ''), ?, ?, 'new', ?)`,
			p.ID, p.Thread(), p.ChannelID, groupID, n.Participant, n.Why, dbTime(now)); err != nil {
			return err
		}
	}
	return nil
}

// chatNoticeSettled is the condition for a notice n of a question that nobody there needs to
// answer any more: the thread waits for somebody else or for nobody, or because of a newer
// question, or nobody can answer in it.
var chatNoticeSettled = `NOT EXISTS (SELECT 1 FROM chat_posts p
	CROSS JOIN chat_threads t ON t.root_id = n.root_id AND t.state = 'open' AND t.waits_for = n.participant
	CROSS JOIN chat_channels c ON c.id = p.channel_id AND c.archived_at IS NULL
	CROSS JOIN agent_groups g ON g.id = c.group_id AND g.archived_at IS NULL
	WHERE p.id = n.post_id AND ` + chatLiveQuestion("p") + `
		AND NOT EXISTS (SELECT 1 FROM chat_posts q WHERE q.root_id = n.root_id AND q.seq > p.seq AND ` + chatLiveQuestion("q") + `))`

// OpenChatNotices lists the oldest notices after one, 0 for the first, with which there is
// something to do: those that no machine was told of, and the questions that one was told of and
// that are settled.
func OpenChatNotices(after int64, most int) ([]ChatNotice, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (n ChatNotice, err error) {
		var created dbTimestamp
		err = s.Scan(&n.ID, &n.Post, &n.Thread, &n.Channel, &n.Group, &n.Participant, &n.Why, &n.Asking, &n.Settled, &n.EnvelopeID, &created)
		n.CreatedAt = created.Time()
		return n, err
	}, `SELECT n.id, n.post_id, n.root_id, n.channel_id, n.group_ref, n.participant, n.why, n.state = 'asking', n.why = 'asked' AND `+chatNoticeSettled+`, n.envelope_id, n.created_at
		FROM chat_notices n WHERE n.state <> 'over' AND n.id > ? AND (n.state = 'new' OR `+chatNoticeSettled+`) ORDER BY n.id LIMIT ?`, after, most)
}

// ForgetChatNotices drops those that are over and older than before, when no envelope can tell of
// them any more.
func ForgetChatNotices(before time.Time) error {
	return chatNoticeUpdate(`DELETE FROM chat_notices WHERE state = 'over' AND created_at < ?`, dbTime(before))
}

// ChatNoticeSent keeps with which envelope a notice went out. A question stays open until it is
// settled, and anything else is over with that.
func ChatNoticeSent(id int64, envelope, why string) error {
	return chatNoticeUpdate(`UPDATE chat_notices SET envelope_id = ?2, why = ?3, state = CASE why WHEN 'asked' THEN 'asking' ELSE 'over' END WHERE id = ?1`, id, envelope, why)
}

// ReplaceChatNotices takes back what waits to go out to the notice's participant about older posts
// of its thread, but for questions, and reports whether one of those posts names them.
func ReplaceChatNotices(n ChatNotice) (named bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	const waits = ` FROM chat_notices o CROSS JOIN federation_outbox b ON b.envelope_id = o.envelope_id AND b.state IN ('` + FedOutboxQueued + `', '` + FedOutboxSent + `')
		WHERE o.root_id = ?1 AND o.participant = ?2 AND o.id < ?3 AND o.why <> 'asked' AND o.envelope_id <> ''`
	if err := d.QueryRow(`SELECT EXISTS (SELECT 1`+waits+` AND o.why = 'named')`, n.Thread, n.Participant, n.ID).Scan(&named); err != nil {
		return false, err
	}
	_, err = d.Exec(`UPDATE federation_outbox SET state = ?4, last_error = 'a newer notice of the thread replaces it', updated_at = ?5
		WHERE envelope_id IN (SELECT o.envelope_id`+waits+`)`, n.Thread, n.Participant, n.ID, FedOutboxExpired, dbTime(time.Now()))
	return named, err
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

// ChatNoticeOfEnvelope is what the envelope tells of, nil when it is none.
func ChatNoticeOfEnvelope(envelope string) (*ChatNotice, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	n := &ChatNotice{EnvelopeID: envelope}
	err = d.QueryRow(`SELECT id, post_id, root_id, channel_id, group_ref, participant, why FROM chat_notices WHERE envelope_id = ? AND envelope_id <> ''`,
		envelope).Scan(&n.ID, &n.Post, &n.Thread, &n.Channel, &n.Group, &n.Participant, &n.Why)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return n, err
}
