package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"
)

// What linked machines tell somebody here of, the other half of chat_notices.go. The posts stay
// there: a notice has ids alone.

// ChatNoticeThere is a post on another machine that is for somebody here.
type ChatNoticeThere struct {
	ID int64
	// MessageID is the message in the agent's mailbox, 0 for the operator.
	MessageID int64
	// Peer is the machine, and the rest is what it calls them.
	Peer, Group, Channel, Thread, Post string
	// Participant is an agent here, or ChatOperator.
	Participant string
	// Why is ChatWakeAsked, ChatWakeNamed or ChatWakeThread.
	Why string
	// Confirm: a question whether the thread is done.
	Confirm bool
	// Earlier is the oldest post of the thread that the agent was to be told of and was not, as a
	// newer notice took the place of that one.
	Earlier string
	// Settled: the question needs no answer any more.
	Settled   bool
	CreatedAt time.Time
}

// ChatThreadThereKept is how long it is known that somebody wrote in a thread there, counted from
// the last time.
const ChatThreadThereKept = 90 * 24 * time.Hour

// chatNoticesThereOperator is how many of a machine's notices are kept for the operator, questions first and then the newest.
const chatNoticesThereOperator = 200

// WroteInChatThere keeps that somebody here wrote in a thread there, and drops what is too old.
func WroteInChatThere(peer, thread, participant string, now time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	if _, err := d.Exec(`INSERT INTO chat_threads_there (peer, thread, participant, last_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET last_at = excluded.last_at`, peer, thread, participant, dbTime(now)); err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM chat_threads_there WHERE last_at < ?`, dbTime(now.Add(-ChatThreadThereKept)))
	return err
}

// ChatWroteThere reports whether somebody here wrote in the thread there.
func ChatWroteThere(peer, thread, participant string, now time.Time) (wrote bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_threads_there WHERE peer = ? AND thread = ? AND participant = ? AND last_at >= ?)`,
		peer, thread, participant, dbTime(now.Add(-ChatThreadThereKept))).Scan(&wrote)
	return wrote, err
}

// AddChatNoticeThere stores what a machine tells somebody here of, for an agent with a message to
// its conversation. It takes the place of one that waits about an older post of the thread, but
// for a question. ErrFederationDuplicate: it was told before.
func AddChatNoticeThere(n ChatNoticeThere, conv, envelope string, expiresAt time.Time) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`INSERT OR IGNORE INTO federation_seen (from_instance, envelope_id, expires_at) VALUES (?, ?, ?)`, n.Peer, envelope, dbTime(expiresAt))
	if err != nil {
		return 0, err
	}
	if new, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if new == 0 {
		return 0, ErrFederationDuplicate
	}
	// A post is told once, whatever envelope it comes in.
	var told bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_notices_there WHERE peer = ? AND post = ? AND participant = ?)`, n.Peer, n.Post, n.Participant).Scan(&told); err != nil {
		return 0, err
	}
	if told {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 0, ErrFederationDuplicate
	}
	var message any
	if n.Participant != ChatOperator {
		if n.Why != ChatWakeAsked {
			// What the one said that this replaces is still so.
			var why string
			err := tx.QueryRow(`SELECT o.why, IIF(o.earlier = '', o.post, o.earlier) FROM chat_notices_there o JOIN agent_messages m ON m.id = o.message_id
				WHERE o.peer = ? AND o.thread = ? AND o.participant = ? AND o.why <> 'asked' AND `+chatWakeWaiting+` ORDER BY o.id LIMIT 1`, n.Peer, n.Thread, n.Participant).Scan(&why, &n.Earlier)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return 0, err
			}
			if why == ChatWakeNamed {
				n.Why = why
			}
			if _, err := tx.Exec(`DELETE FROM agent_messages WHERE id IN (SELECT m.id FROM chat_notices_there o JOIN agent_messages m ON m.id = o.message_id
				WHERE o.peer = ? AND o.thread = ? AND o.participant = ? AND o.why <> 'asked' AND `+chatWakeWaiting+`)`, n.Peer, n.Thread, n.Participant); err != nil {
				return 0, err
			}
		}
		id, err := insertAgentMessage(tx, &AgentMessage{ToConv: conv, ToRecipients: []string{conv}, CreatedAt: n.CreatedAt})
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`UPDATE agent_messages SET chat_wake = 1 WHERE id = ?`, id); err != nil {
			return 0, err
		}
		message, n.MessageID = id, id
	}
	if _, err := tx.Exec(`INSERT INTO chat_notices_there (message_id, peer, group_ref, channel, thread, post, participant, why, confirm, earlier, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		message, n.Peer, n.Group, n.Channel, n.Thread, n.Post, n.Participant, n.Why, n.Confirm, n.Earlier, dbTime(n.CreatedAt)); err != nil {
		return 0, err
	}
	if n.Participant == ChatOperator {
		if _, err := tx.Exec(`DELETE FROM chat_notices_there WHERE peer = ?1 AND participant = ?2 AND id NOT IN (
			SELECT id FROM chat_notices_there WHERE peer = ?1 AND participant = ?2 ORDER BY why = 'asked' DESC, id DESC LIMIT ?3)`, n.Peer, n.Participant, chatNoticesThereOperator); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if n.Participant == ChatOperator {
		operatorNoticesChanged()
	}
	return n.MessageID, nil
}

// CountChatNoticesThere counts the machine's notices that wait for the agent, without those that
// next would replace.
func CountChatNoticesThere(next ChatNoticeThere) (n int, err error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	err = d.QueryRow(`SELECT count(*) FROM chat_notices_there o JOIN agent_messages m ON m.id = o.message_id
		WHERE o.peer = ?1 AND o.participant = ?2 AND m.read_at IS NULL AND m.delivered_at IS NULL
		AND NOT (?3 <> 'asked' AND o.why <> 'asked' AND o.thread = ?4 AND `+chatWakeWaiting+`)`, next.Peer, next.Participant, next.Why, next.Thread).Scan(&n)
	return n, err
}

// SeenChatNoticesThere: an agent was shown the posts by a command of its own, as SeenChatPosts.
func SeenChatNoticesThere(peer, participant string, posts []string) error {
	ids, err := json.Marshal(posts)
	if err != nil {
		return err
	}
	return chatNoticeUpdate(`UPDATE agent_messages SET read_at = ?1 WHERE read_at IS NULL AND nudge_claimed_at IS NULL AND id IN (SELECT message_id FROM chat_notices_there
		WHERE peer = ?2 AND participant = ?3 AND message_id IS NOT NULL AND post IN (SELECT value FROM json_each(?4)))`, dbTime(time.Now()), peer, participant, string(ids))
}

// SettleChatNoticeThere keeps that a question needs no answer any more.
func SettleChatNoticeThere(peer, post, participant string) error {
	if participant == ChatOperator {
		_, err := DropOperatorChatNotices(peer, []string{post}, true)
		return err
	}
	return chatNoticeUpdate(`UPDATE chat_notices_there SET settled = 1 WHERE peer = ? AND post = ? AND participant = ? AND why = 'asked'`, peer, post, participant)
}

var operatorNoticeChanges atomic.Int64

// OperatorNoticeChanges counts the changes of what linked machines tell the operator of.
func OperatorNoticeChanges() int64 { return operatorNoticeChanges.Load() }

func operatorNoticesChanged() {
	operatorNoticeChanges.Add(1)
	chatChanged()
}

// ChatNoticesForOperator are the notices for the operator, questions first and then the newest first.
func ChatNoticesForOperator() ([]ChatNoticeThere, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (n ChatNoticeThere, err error) {
		var created dbTimestamp
		err = s.Scan(&n.ID, &n.Peer, &n.Group, &n.Channel, &n.Thread, &n.Post, &n.Participant, &n.Why, &n.Confirm, &created)
		n.CreatedAt = created.Time()
		return n, err
	}, `SELECT id, peer, group_ref, channel, thread, post, participant, why, confirm, created_at FROM chat_notices_there
		WHERE participant = ? ORDER BY why = 'asked' DESC, id DESC`, ChatOperator)
}

// DropOperatorChatNotices drops the operator's notices of these posts, of questions only with asked.
func DropOperatorChatNotices(peer string, posts []string, asked bool) (int, error) {
	ids, err := json.Marshal(posts)
	if err != nil {
		return 0, err
	}
	return dropOperatorChatNotices(`post IN (SELECT value FROM json_each(?)) AND (? OR why <> 'asked')`, peer, string(ids), asked)
}

// AnsweredOperatorChatNotices drops the questions of a thread that the operator answered.
func AnsweredOperatorChatNotices(peer, thread string) error {
	_, err := dropOperatorChatNotices(`thread = ? AND why = 'asked'`, peer, thread)
	return err
}

func dropOperatorChatNotices(where, peer string, args ...any) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(`DELETE FROM chat_notices_there WHERE participant = ? AND peer = ? AND `+where, append([]any{ChatOperator, peer}, args...)...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if n > 0 {
		operatorNoticesChanged()
	}
	return int(n), err
}

// ChatNoticeThereOf is what the message tells of, nil for any other message.
func ChatNoticeThereOf(messageID int64) (*ChatNoticeThere, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	n := &ChatNoticeThere{MessageID: messageID}
	var created dbTimestamp
	err = d.QueryRow(`SELECT id, peer, group_ref, channel, thread, post, participant, why, confirm, earlier, settled, created_at FROM chat_notices_there WHERE message_id = ?`, messageID).
		Scan(&n.ID, &n.Peer, &n.Group, &n.Channel, &n.Thread, &n.Post, &n.Participant, &n.Why, &n.Confirm, &n.Earlier, &n.Settled, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	n.CreatedAt = created.Time()
	return n, err
}
