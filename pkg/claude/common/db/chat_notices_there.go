package db

import (
	"database/sql"
	"errors"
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
	// Settled: the question needs no answer any more.
	Settled   bool
	CreatedAt time.Time
}

// ChatThreadThereKept is how long it is known that somebody wrote in a thread there, counted from
// the last time.
const ChatThreadThereKept = 90 * 24 * time.Hour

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
func AddChatNoticeThere(n ChatNoticeThere, conv string, in FederationInbound, expiresAt time.Time) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`INSERT OR IGNORE INTO federation_seen (from_instance, envelope_id, expires_at) VALUES (?, ?, ?)`, in.FromInstance, in.EnvelopeID, dbTime(expiresAt))
	if err != nil {
		return 0, err
	}
	if new, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if new == 0 {
		return 0, ErrFederationDuplicate
	}
	var message any
	if n.Participant != ChatOperator {
		if n.Why != ChatWakeAsked {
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
		if _, err := tx.Exec(`INSERT INTO federation_inbound (message_id, envelope_id, from_instance, from_agent, from_name, received_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, in.EnvelopeID, in.FromInstance, in.FromAgent, in.FromName, dbTime(n.CreatedAt)); err != nil {
			return 0, err
		}
		message, n.MessageID = id, id
	}
	if _, err := tx.Exec(`INSERT INTO chat_notices_there (message_id, peer, group_ref, channel, thread, post, participant, why, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (peer, post, participant) DO UPDATE SET message_id = excluded.message_id, why = excluded.why, created_at = excluded.created_at`,
		message, n.Peer, n.Group, n.Channel, n.Thread, n.Post, n.Participant, n.Why, dbTime(n.CreatedAt)); err != nil {
		return 0, err
	}
	return n.MessageID, tx.Commit()
}

// SettleChatNoticeThere keeps that a question needs no answer any more.
func SettleChatNoticeThere(peer, post, participant string) error {
	return chatNoticeUpdate(`UPDATE chat_notices_there SET settled = 1 WHERE peer = ? AND post = ? AND participant = ? AND why = 'asked'`, peer, post, participant)
}

// ChatNoticeThereOf is what the message tells of, nil for any other message.
func ChatNoticeThereOf(messageID int64) (*ChatNoticeThere, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	n := &ChatNoticeThere{MessageID: messageID}
	var created dbTimestamp
	err = d.QueryRow(`SELECT id, peer, group_ref, channel, thread, post, participant, why, settled, created_at FROM chat_notices_there WHERE message_id = ?`, messageID).
		Scan(&n.ID, &n.Peer, &n.Group, &n.Channel, &n.Thread, &n.Post, &n.Participant, &n.Why, &n.Settled, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	n.CreatedAt = created.Time()
	return n, err
}
