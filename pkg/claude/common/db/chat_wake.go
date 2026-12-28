package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// A post wakes an agent through its mailbox: a message that points to the post
// (chat_wakes) and has no text of its own. It goes to the agent when it runs,
// and waits when it does not. What one author wrote in a thread
// and the agent did not get yet shares a message.

// Why a post wakes an agent, the strongest first.
const (
	ChatWakeAsked    = "asked"
	ChatWakeProposed = "proposed" // it is to confirm that the thread is done
	ChatWakeNamed    = "named"
	ChatWakeCopied   = "copied" // a post of its own was copied into a new thread
	ChatWakeDirect   = "direct"
	ChatWakeThread   = "thread"
	ChatWakeOwner    = "owner"
	ChatWakeSteward  = "steward"
	ChatWakeAdmin    = "admin" // of a channel in no group, which has no owners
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
		var author, name string
		// Only the newest, so that posts come in order, and only of one author: a
		// message belongs to who sent it, and says from which machine the operator did.
		err := tx.QueryRow(`SELECT m.id, p.author, p.author_name FROM chat_wakes w JOIN agent_messages m ON m.id = w.message_id JOIN chat_posts p ON p.id = w.post_id
			WHERE (p.id = ?1 OR p.root_id = ?1) AND m.to_agent = ?2 AND `+chatWakeWaiting+` ORDER BY m.id DESC LIMIT 1`, p.Thread(), w.AgentID).Scan(&id, &author, &name)
		if errors.Is(err, sql.ErrNoRows) || err == nil && (author != p.Author || author == ChatOperator && name != p.AuthorName) {
			id, err = 0, nil
		}
		if err != nil {
			return err
		}
		if id == 0 {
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
			_, err = tx.Exec(`UPDATE agent_messages SET chat_post_id = ?, chat_wake = 1 WHERE id = ?`, p.ID, id)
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

// SeenChatPosts: the agent was shown the posts by a command of its own, so that
// messages about nothing else need not be sent or read any more. Also one whose
// notice is just being sent: that stays read when it has arrived.
func SeenChatPosts(agentID string, posts []string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	ids, err := json.Marshal(posts)
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE agent_messages AS m SET read_at = ?3
		WHERE m.id IN (SELECT message_id FROM chat_wakes WHERE post_id IN (SELECT value FROM json_each(?2)))
		AND m.to_agent = ?1 AND m.read_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM chat_wakes w WHERE w.message_id = m.id AND w.post_id NOT IN (SELECT value FROM json_each(?2)))`,
		agentID, string(ids), dbTime(time.Now()))
	if err != nil {
		return err
	}
	// A direct message is the post itself. As when it is read by its number; a post that
	// was cut does not show all of it. The + keeps SQLite from going through the whole
	// mailbox by to_agent.
	_, err = d.Exec(`UPDATE agent_messages SET read_at = COALESCE(read_at, ?3),
		processed_at = CASE WHEN regular_send = 1 THEN COALESCE(processed_at, ?3) ELSE processed_at END
		WHERE chat_post_id IN (SELECT value FROM json_each(?2)) AND chat_post_id <> '' AND chat_wake = 0 AND +to_agent = ?1
		AND NOT EXISTS (SELECT 1 FROM chat_posts p WHERE p.id = chat_post_id AND CASE WHEN p.mail <> '' THEN json_extract(p.mail, '$.cut') END)
		AND (read_at IS NULL OR (regular_send = 1 AND processed_at IS NULL))`,
		agentID, string(ids), dbTime(time.Now()))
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

// ChatWroteIn reports whether somebody wrote in the thread.
func ChatWroteIn(root, participant string) (wrote bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_posts WHERE (id = ?1 OR root_id = ?1) AND author = ?2 AND source = '')`, root, participant).Scan(&wrote)
	return wrote, err
}

// ChatThreadParticipants returns who takes part in the thread: who wrote in it,
// is named in it, or whom it waits for, also to confirm it.
func ChatThreadParticipants(root string) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) }, chatThreadParticipantsQuery, root)
}

const chatThreadParticipantsQuery = `SELECT author FROM chat_posts WHERE (id = ?1 OR root_id = ?1) AND source = ''
		UNION SELECT n.participant FROM chat_posts p CROSS JOIN chat_mentions n ON n.post_id = p.id WHERE p.id = ?1 OR p.root_id = ?1
		UNION SELECT waits_for FROM chat_threads WHERE root_id = ?1 AND waits_for <> ''
		UNION SELECT proposed_to FROM chat_threads WHERE root_id = ?1 AND proposed_to <> '' ORDER BY 1`
