package db

import (
	"database/sql"
	"errors"
	"time"
)

// A post wakes an agent through its mailbox: a message that points to the post
// (chat_wakes) and has no text of its own. It goes to the agent when it runs,
// and waits when it does not. Posts in one thread that the agent did not get yet
// share a message.

// Why a post wakes an agent, the strongest first.
const (
	ChatWakeAsked    = "asked"
	ChatWakeNamed    = "named"
	ChatWakeDirect   = "direct"
	ChatWakeThread   = "thread"
	ChatWakeOwner    = "owner"
	ChatWakeEveryone = "everyone"
)

// ChatWake is an agent that a post wakes.
type ChatWake struct {
	AgentID string
	// Conv is the agent's conversation now.
	Conv string
	Why  string
}

// chatWakeWaiting is a message that the agent did not get yet, and that is not
// on its way.
const chatWakeWaiting = `m.delivered_at IS NULL AND m.read_at IS NULL AND m.nudge_claimed_at IS NULL AND m.nudge_cancelled_at IS NULL`

func addChatWakesTx(tx *sql.Tx, p *ChatPost, groupID int64, wakes []ChatWake, now time.Time) error {
	for _, w := range wakes {
		var id int64
		err := tx.QueryRow(`SELECT m.id FROM chat_wakes w JOIN agent_messages m ON m.id = w.message_id JOIN chat_posts p ON p.id = w.post_id
			WHERE (p.id = ?1 OR p.root_id = ?1) AND m.to_agent = ?2 AND `+chatWakeWaiting+` ORDER BY m.id DESC LIMIT 1`, p.Thread(), w.AgentID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			var from string
			if p.Author != ChatOperator {
				if from, err = currentConvForAgentTx(tx, p.Author); err != nil {
					return err
				}
			}
			m := &AgentMessage{GroupID: groupID, FromConv: from, ToConv: w.Conv, ToRecipients: []string{w.Conv}, CreatedAt: now, OperatorAuthored: p.Author == ChatOperator}
			if id, err = insertAgentMessage(tx, m); err != nil {
				return err
			}
			if m.OperatorAuthored {
				if _, err := tx.Exec(`INSERT INTO operator_agent_messages (message_id) VALUES (?)`, id); err != nil {
					return err
				}
			}
			_, err = tx.Exec(`UPDATE agent_messages SET chat_post_id = ? WHERE id = ?`, p.ID, id)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chat_wakes (message_id, post_id, why) VALUES (?, ?, ?)`, id, p.ID, w.Why); err != nil {
			return err
		}
	}
	return nil
}

// forgetChatWakesTx takes a deleted post out of the messages that are still to
// be sent, and those with no other post with it.
func forgetChatWakesTx(tx *sql.Tx, postID string) error {
	_, err := tx.Exec(`DELETE FROM agent_messages WHERE id IN (
			SELECT m.id FROM chat_wakes w JOIN agent_messages m ON m.id = w.message_id WHERE w.post_id = ?1 AND `+chatWakeWaiting+`
			AND NOT EXISTS (SELECT 1 FROM chat_wakes o WHERE o.message_id = m.id AND o.post_id <> ?1))`, postID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM chat_wakes WHERE post_id = ?1 AND message_id IN (SELECT m.id FROM agent_messages m WHERE `+chatWakeWaiting+`)`, postID)
	return err
}

// seenChatWakesTx: the agent has read the posts by itself, so that a message
// about them alone need not be sent any more. root is a thread, or "" for the
// channel's own posts.
func seenChatWakesTx(tx *sql.Tx, agentID, channelID, root string, seq int64, now time.Time) error {
	_, err := tx.Exec(`UPDATE agent_messages AS m SET read_at = ?5 WHERE m.to_agent = ?1 AND `+chatWakeWaiting+`
		AND EXISTS (SELECT 1 FROM chat_wakes w WHERE w.message_id = m.id)
		AND NOT EXISTS (SELECT 1 FROM chat_wakes w JOIN chat_posts p ON p.id = w.post_id
			WHERE w.message_id = m.id AND NOT (p.channel_id = ?2 AND p.seq <= ?4 AND (p.id = ?3 OR COALESCE(p.root_id, '') = ?3)))`,
		agentID, channelID, root, seq, dbTime(now))
	return err
}

// ChatWokenBy is a post that a message tells of.
type ChatWokenBy struct {
	Post *ChatPost
	Why  string
}

// ChatWakesOf returns the posts that the message tells of, the oldest first, and
// none for any other message.
func ChatWakesOf(messageID int64) ([]ChatWokenBy, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	type row struct{ post, why string }
	rows, err := queryRows(d, func(s rowScanner) (r row, err error) { return r, s.Scan(&r.post, &r.why) },
		`SELECT w.post_id, w.why FROM chat_wakes w JOIN chat_posts p ON p.id = w.post_id WHERE w.message_id = ? ORDER BY p.seq`, messageID)
	if err != nil {
		return nil, err
	}
	var out []ChatWokenBy
	for _, r := range rows {
		p, err := getChatPost(d, r.post)
		if err != nil {
			return nil, err
		}
		out = append(out, ChatWokenBy{Post: p, Why: r.why})
	}
	return out, nil
}

// ChatThreadParticipants returns who takes part in the thread: who wrote in it,
// is named in it, or whom it waits for.
func ChatThreadParticipants(root string) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) },
		`SELECT author FROM chat_posts WHERE (id = ?1 OR root_id = ?1) AND source = ''
		UNION SELECT n.participant FROM chat_posts p JOIN chat_mentions n ON n.channel_id = p.channel_id AND n.seq = p.seq WHERE p.id = ?1 OR p.root_id = ?1
		UNION SELECT waits_for FROM chat_threads WHERE root_id = ?1 AND waits_for <> '' ORDER BY 1`, root)
}
