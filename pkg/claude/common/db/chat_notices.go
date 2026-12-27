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
	// Confirm: a question whether the thread is done, which the post proposes.
	Confirm bool
	// Asking: their machine was told of the question. Settled: the thread doesn't wait for them
	// because of it any more.
	Asking, Settled bool
	// Arrived: the envelope may have come there.
	Arrived    bool
	EnvelopeID string
	CreatedAt  time.Time
}

func addChatNoticesTx(tx *sql.Tx, p *ChatPost, groupID int64, notices []ChatNotice, now time.Time) error {
	for _, n := range notices {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_notices (post_id, root_id, channel_id, group_ref, participant, why, confirm, state, created_at)
			VALUES (?, ?, ?, COALESCE((SELECT opaque_id FROM federation_group_identities WHERE group_id = ?), ''), ?, ?, ?, 'new', ?)`,
			p.ID, p.Thread(), p.ChannelID, groupID, n.Participant, n.Why, n.Confirm, dbTime(now)); err != nil {
			return err
		}
	}
	return nil
}

// chatNoticeSettled is the condition for a notice n of a question that nobody there needs to
// answer any more: the thread waits for somebody else or for nobody, or because of a newer
// question, or nobody can answer in it. Of a proposal that it is not theirs to confirm any more.
var chatNoticeSettled = `NOT IIF(n.confirm, EXISTS (SELECT 1 FROM chat_threads t
	CROSS JOIN chat_channels c ON c.id = t.channel_id AND c.archived_at IS NULL
	CROSS JOIN agent_groups g ON g.id = c.group_id AND g.archived_at IS NULL
	WHERE t.root_id = n.root_id AND t.state = 'open' AND t.proposed_post = n.post_id AND t.proposed_to = n.participant), EXISTS (SELECT 1 FROM chat_posts p
	CROSS JOIN chat_threads t ON t.root_id = n.root_id AND t.state = 'open' AND t.waits_for = n.participant
	CROSS JOIN chat_channels c ON c.id = p.channel_id AND c.archived_at IS NULL
	CROSS JOIN agent_groups g ON g.id = c.group_id AND g.archived_at IS NULL
	WHERE p.id = n.post_id AND ` + chatLiveQuestion("p") + `
		AND NOT EXISTS (SELECT 1 FROM chat_posts q WHERE q.root_id = n.root_id AND q.seq > p.seq AND ` + chatLiveQuestion("q") + `)))`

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
		err = s.Scan(&n.ID, &n.Post, &n.Thread, &n.Channel, &n.Group, &n.Participant, &n.Why, &n.Confirm, &n.Asking, &n.Settled, &n.Arrived, &n.EnvelopeID, &created)
		n.CreatedAt = created.Time()
		return n, err
	}, `SELECT n.id, n.post_id, n.root_id, n.channel_id, n.group_ref, n.participant, n.why, n.confirm, n.state = 'asking', n.why = 'asked' AND `+chatNoticeSettled+`, n.arrived, n.envelope_id, n.created_at
		FROM chat_notices n WHERE n.state <> 'over' AND n.id > ? AND (n.state = 'new' OR `+chatNoticeSettled+`) ORDER BY n.id LIMIT ?`, after, most)
}

// ForgetChatNotices drops those that are over and older than before, when no envelope can tell of
// them any more.
func ForgetChatNotices(before time.Time) error {
	return chatNoticeUpdate(`DELETE FROM chat_notices WHERE state = 'over' AND created_at < ?`, dbTime(before))
}

// ChatNoticeSent keeps with which envelope a notice went out. A question stays open until it is
// settled. Anything else is over with that, and replaces what still waits of the thread's older
// posts for its participant, but for questions: of a thread, one that waits is enough.
func ChatNoticeSent(n ChatNotice, envelope string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE chat_notices SET envelope_id = ?2, why = ?3, state = CASE why WHEN 'asked' THEN 'asking' ELSE 'over' END WHERE id = ?1`,
		n.ID, envelope, n.Why); err != nil {
		return err
	}
	if n.Why != ChatWakeAsked {
		if _, err := tx.Exec(`UPDATE federation_outbox SET state = ?4, last_error = ?5, updated_at = ?6
			WHERE envelope_id IN (SELECT o.envelope_id`+chatNoticesWaiting+` AND o.id < ?3)`,
			n.Thread, n.Participant, n.ID, FedOutboxExpired, chatNoticeReplaced, dbTime(time.Now())); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const chatNoticeReplaced = "a newer notice of the thread replaces it"

// chatNoticesWaiting are the notices o, none of a question, that wait to go out to ?2 about posts
// of the thread ?1.
const chatNoticesWaiting = ` FROM chat_notices o CROSS JOIN federation_outbox b ON b.envelope_id = o.envelope_id AND b.state IN ('` + FedOutboxQueued + `', '` + FedOutboxSent + `')
	WHERE o.root_id = ?1 AND o.participant = ?2 AND o.why <> 'asked' AND o.envelope_id <> ''`

// ChatNoticesWaiting reports what waits beside a notice that is not of a question: whether an older
// one says that they were named, in a post that is there still, and whether there is a newer one.
func ChatNoticesWaiting(n ChatNotice) (named, newer bool, err error) {
	d, err := Open()
	if err != nil {
		return false, false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1`+chatNoticesWaiting+` AND o.id < ?3 AND o.why = 'named'
			AND EXISTS (SELECT 1 FROM chat_posts p WHERE p.id = o.post_id AND p.deleted_at IS NULL)),
		EXISTS (SELECT 1`+chatNoticesWaiting+` AND o.id > ?3)`, n.Thread, n.Participant, n.ID).Scan(&named, &newer)
	return named, newer, err
}

// ChatNoticeGone is for a notice whose post is gone before it went out: the one that it replaced
// waits again, if that post is there.
func ChatNoticeGone(n ChatNotice, now time.Time) error {
	return chatNoticeUpdate(`UPDATE federation_outbox SET state = ?4, last_error = '', next_attempt_at = ?6, updated_at = ?6
		WHERE state = ?5 AND last_error = ?7 AND expires_at > ?6 AND envelope_id = (SELECT o.envelope_id FROM chat_notices o CROSS JOIN chat_posts p ON p.id = o.post_id AND p.deleted_at IS NULL
			WHERE o.root_id = ?1 AND o.participant = ?2 AND o.id < ?3 AND o.why <> 'asked' AND o.envelope_id <> '' ORDER BY o.id DESC LIMIT 1)`,
		n.Thread, n.Participant, n.ID, FedOutboxQueued, FedOutboxExpired, dbTime(now), chatNoticeReplaced)
}

// ChatNoticeArrived keeps that the envelope may have come to the machine that it is for.
func ChatNoticeArrived(envelope string) error {
	return chatNoticeUpdate(`UPDATE chat_notices SET arrived = 1 WHERE envelope_id = ? AND envelope_id <> '' AND arrived = 0`, envelope)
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
	err = d.QueryRow(`SELECT id, post_id, root_id, channel_id, group_ref, participant, why, confirm FROM chat_notices WHERE envelope_id = ? AND envelope_id <> ''`,
		envelope).Scan(&n.ID, &n.Post, &n.Thread, &n.Channel, &n.Group, &n.Participant, &n.Why, &n.Confirm)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return n, err
}
