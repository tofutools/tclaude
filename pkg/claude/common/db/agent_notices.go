package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// AgentNotice is the last notice that went into an agent's session.
type AgentNotice struct {
	// MessageID is the number that the notice carries, 0 for one without.
	MessageID int64
	SentAt    time.Time
	// TakenAt is zero until the harness gave the notice to the model.
	TakenAt time.Time
	// MarksConv is the last conversation in which the harness said that it took one.
	MarksConv string
}

// noticeTargetSQL is the key of a conversation's notices: its agent, so that both of
// an agent's queues share one gap, or itself when it has none.
const noticeTargetSQL = `COALESCE((SELECT agent_id FROM agent_conversations WHERE conv_id = ?1), ?1)`

// LastAgentNotice returns the last notice of the conversation's agent, nil when there
// was none.
func LastAgentNotice(convID string) (*AgentNotice, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var n AgentNotice
	var sent int64
	var taken sql.NullInt64
	err = d.QueryRow(`SELECT message_id, sent_at, taken_at, marks_conv FROM agent_notices WHERE target = `+noticeTargetSQL, convID).
		Scan(&n.MessageID, &sent, &taken, &n.MarksConv)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n.SentAt = time.Unix(0, sent)
	if taken.Valid {
		n.TakenAt = time.Unix(0, taken.Int64)
	}
	return &n, nil
}

// SetAgentNotice stores that a notice goes into the session now. It is called before
// the notice is sent: the harness may take it before the sender returns.
func SetAgentNotice(convID string, messageID int64, now time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO agent_notices (target, message_id, sent_at) VALUES (`+noticeTargetSQL+`, ?2, ?3)
		ON CONFLICT DO UPDATE SET message_id = excluded.message_id, sent_at = excluded.sent_at, taken_at = NULL`,
		convID, messageID, now.UnixNano())
	return err
}

// RestoreAgentNotice puts back what LastAgentNotice returned before SetAgentNotice, when
// the notice with this number was not sent after all.
func RestoreAgentNotice(convID string, messageID int64, last *AgentNotice) error {
	d, err := Open()
	if err != nil {
		return err
	}
	if last == nil {
		_, err = d.Exec(`DELETE FROM agent_notices WHERE target = `+noticeTargetSQL+` AND message_id = ?2`, convID, messageID)
		return err
	}
	var taken any
	if !last.TakenAt.IsZero() {
		taken = last.TakenAt.UnixNano()
	}
	_, err = d.Exec(`UPDATE agent_notices SET message_id = ?3, sent_at = ?4, taken_at = ?5 WHERE target = `+noticeTargetSQL+` AND message_id = ?2`,
		convID, messageID, last.MessageID, last.SentAt.UnixNano(), taken)
	return err
}

// SettleAgentNotice ends the wait for a notice that nothing marks. That says nothing
// about whether the harness marks what it takes.
func SettleAgentNotice(convID string, messageID int64, now time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE agent_notices SET taken_at = ?3 WHERE target = `+noticeTargetSQL+` AND message_id = ?2 AND taken_at IS NULL`,
		convID, messageID, now.UnixNano())
	return err
}

// MarkAgentNoticeTaken stores that the harness gave the notices with these numbers to
// the model. An older number still shows that this session marks what it takes.
func MarkAgentNoticeTaken(convID string, messageIDs []int64, now time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	ids, err := json.Marshal(messageIDs)
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE agent_notices SET marks_conv = ?1,
		taken_at = CASE WHEN message_id IN (SELECT value FROM json_each(?2)) AND taken_at IS NULL THEN ?3 ELSE taken_at END
		WHERE target = `+noticeTargetSQL, convID, string(ids), now.UnixNano())
	return err
}
