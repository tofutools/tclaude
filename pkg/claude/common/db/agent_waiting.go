package db

import (
	"database/sql"
	"errors"
	"time"
)

// WaitingMailbox is what an agent has still to work on.
type WaitingMailbox struct {
	AgentID string
	// Unprocessed are the regular messages that count towards the limit
	// (countUnprocessedRegularMessageBacklog).
	Unprocessed int
	// Undelivered are all that the agent did not get yet: those of the
	// unprocessed ones, and notices, which have no limit.
	Undelivered int
	// Waiting is both together, each once, and regular messages to one generation
	// of the agent, which have a limit of their own.
	Waiting int
	// Oldest is when the longest waiting one was sent.
	Oldest time.Time
}

// WaitingMailboxes returns the agents that have something waiting, or with agentID
// that one if it has. Retired agents are left out.
func WaitingMailboxes(agentID string) ([]WaitingMailbox, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	// A discarded nudge has the time of delivery, but the agent got nothing.
	return queryRows(d, func(s rowScanner) (m WaitingMailbox, err error) {
		var oldest dbTimestamp
		err = s.Scan(&m.AgentID, &m.Waiting, &m.Unprocessed, &m.Undelivered, &oldest)
		m.Oldest = oldest.Time()
		return m, err
	}, `WITH live AS (SELECT agent_id FROM agents WHERE retired_at IS NULL AND (?1 = '' OR agent_id = ?1)),
		waits(agent_id, id) AS (
			SELECT l.agent_id, m.id FROM live l CROSS JOIN agent_messages m ON m.to_agent = l.agent_id
				WHERE m.pin_gen = 0 AND m.regular_send = 1 AND m.processed_at IS NULL
			UNION SELECT l.agent_id, m.id FROM live l CROSS JOIN agent_conversations c ON c.agent_id = l.agent_id CROSS JOIN agent_messages m ON m.to_conv = c.conv_id
				WHERE (m.to_agent = '' OR (m.pin_gen = 1 AND m.to_agent = l.agent_id)) AND m.regular_send = 1 AND m.processed_at IS NULL
			UNION SELECT l.agent_id, m.id FROM live l CROSS JOIN agent_messages m ON m.to_agent = l.agent_id
				WHERE m.delivered_at IS NULL AND m.read_at IS NULL AND m.nudge_cancelled_at IS NULL)
		SELECT w.agent_id, COUNT(*),
			SUM(m.regular_send = 1 AND m.processed_at IS NULL AND (m.pin_gen = 0 OR m.to_agent = '')),
			SUM(m.read_at IS NULL AND (m.delivered_at IS NULL OR m.nudge_discarded_at IS NOT NULL)), MIN(m.created_at)
		FROM waits w JOIN agent_messages m ON m.id = w.id GROUP BY w.agent_id ORDER BY COUNT(*) DESC, w.agent_id`, agentID)
}

// MailboxTotals counts all messages to the agent, and those of them that it read.
func MailboxTotals(agentID string) (received, read int, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	err = d.QueryRow(`SELECT COUNT(*), COUNT(read_at) FROM agent_messages
		WHERE to_agent = ?1 OR (to_agent = '' AND to_conv IN (SELECT conv_id FROM agent_conversations WHERE agent_id = ?1))`, agentID).Scan(&received, &read)
	return received, read, err
}

// LastChatMessage returns the operator's newest direct message to the agent in the
// chat, nil for none.
func LastChatMessage(agentID string) (*AgentMessage, string, error) {
	d, err := Open()
	if err != nil {
		return nil, "", err
	}
	var id int64
	var post string
	err = d.QueryRow(`SELECT m.id, m.chat_post_id FROM agent_messages m JOIN operator_agent_messages o ON o.message_id = m.id
		WHERE m.to_agent = ? AND m.chat_post_id <> '' AND m.chat_wake = 0 ORDER BY m.id DESC LIMIT 1`, agentID).Scan(&id, &post)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	} else if err != nil {
		return nil, "", err
	}
	m, err := GetAgentMessage(id)
	return m, post, err
}
