package db

import (
	"database/sql"
	"errors"
	"slices"
	"time"
)

// ErrChatCrossed: others wrote in the thread since the author last read it, and the
// post asked to be held then.
var ErrChatCrossed = errors.New("others have written in the thread since you last read it")

// ChatCrossedShown is how many posts of a ChatCrossed are listed.
const ChatCrossedShown = 10

// ChatCrossed is what others have written, in words, that the author of a new post has not
// read: in its thread, or for a direct message among the conversation's own posts.
type ChatCrossed struct {
	// Hold: with anything new the post is not stored (ErrChatCrossed).
	Hold bool
	// After is the seq up to which the author has been shown the posts already.
	After int64
	// ReadUpTo is the newest post that the author says to have read. All that others wrote after
	// it counts then, and nothing else: not what they were shown, or when. 0 when they don't say.
	ReadUpTo int64
	// Count is of all, and Posts are the newest of them, the oldest first.
	Count int
	Posts []*ChatPost
	// Unread are those of Posts that also count as unread: one that was typed into the author's
	// terminal does not.
	Unread map[string]bool
}

// chatSeenAsMail: the author has read the message x and can have seen it. One that was typed
// into their terminal counts as read at once (read_at is delivered_at), but an agent at
// work sees it only with the next thing that it gets to read. ?6 is when that was last, and ?7 when
// its turn began. The message that began the turn is noted as delivered a moment after that:
// hence ?8, chatTypedLate.
const chatSeenAsMail = `x.read_at IS NOT NULL AND (x.read_at IS NOT x.delivered_at OR x.delivered_at <= ?6 OR x.created_at <= ?7 AND x.delivered_at <= ?7 + ?8)`

const (
	chatTypedLate = 10 * time.Second
	// chatTypedUnseen is for how long a typed message counts as not seen when no hook tells.
	chatTypedUnseen = time.Minute
)

// agentHeardAt is when the agent last got something to read, and when its turn began, 0 when
// that is not known (SessionRow.HeardAt, TurnAt).
func agentHeardAt(q taskTx, agentID string) (heard, turn int64, err error) {
	err = q.QueryRow(`SELECT COALESCE(MAX(heard_at), 0), COALESCE(MAX(turn_at), 0) FROM sessions
		WHERE conv_id IN (SELECT conv_id FROM agent_conversations WHERE agent_id = ?)`, agentID).Scan(&heard, &turn)
	if heard == 0 {
		heard = time.Now().Add(-chatTypedUnseen).UnixNano()
	}
	return heard, turn, err
}

var chatCrossedQuery = chatUnseenOwn + `
	SELECT w.id, COUNT(*) OVER (), ` + chatNotReadAsMail + ` FROM start m CROSS JOIN own p JOIN chat_posts w ON w.id = p.id
	WHERE p.author <> ?1 AND p.deleted_at IS NULL AND p.seq > ?5 AND w.source = '' AND TRIM(w.body) <> '' AND ` + chatNotAsMailBefore + chatSeenAsMail + chatNotAsMailBetween + chatSeenAsMail + chatNotAsMailAfter + `
	ORDER BY p.seq DESC LIMIT ?4`

// chatWrittenAfter finds what others wrote in the thread after the post ?5, whatever the author
// has read of it.
var chatWrittenAfter = chatUnseenOwn + `
	SELECT p.id, COUNT(*) OVER (), p.id IN (SELECT id FROM own) AND ` + chatNotReadAsMail + ` FROM start m CROSS JOIN thread t JOIN chat_posts p ON p.id = t.id
	WHERE p.author <> ?1 AND p.deleted_at IS NULL AND p.seq > ?5 AND p.source = '' AND TRIM(p.body) <> ''
	ORDER BY p.seq DESC LIMIT ?4`

// ChatThreadHas says whether a post of the thread has the number, and what the newest one's is.
func ChatThreadHas(root string, seq int64) (has bool, newest int64, err error) {
	d, err := Open()
	if err != nil {
		return false, 0, err
	}
	err = d.QueryRow(`SELECT COALESCE(MAX(seq = ?2), 0), COALESCE(MAX(seq), 0) FROM (
		SELECT seq FROM chat_posts WHERE id = ?1 UNION ALL SELECT seq FROM chat_posts WHERE root_id = ?1)`, root, seq).Scan(&has, &newest)
	return has, newest, err
}

func (c *ChatCrossed) look(q taskTx, agentID, channelID, root string) error {
	c.Count, c.Posts, c.Unread = 0, nil, map[string]bool{}
	var rows *sql.Rows
	var err error
	if c.ReadUpTo > 0 {
		rows, err = q.Query(chatWrittenAfter, agentID, channelID, root, ChatCrossedShown, c.ReadUpTo)
	} else {
		var heard, turn int64
		if heard, turn, err = agentHeardAt(q, agentID); err != nil {
			return err
		}
		rows, err = q.Query(chatCrossedQuery, agentID, channelID, root, ChatCrossedShown, c.After, heard, turn, chatTypedLate.Nanoseconds())
	}
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		var unread bool
		if err := rows.Scan(&id, &c.Count, &unread); err != nil {
			return err
		}
		c.Unread[id] = unread
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range slices.Backward(ids) {
		p, err := getChatPost(q, id)
		if err != nil {
			return err
		}
		c.Posts = append(c.Posts, p)
	}
	return nil
}

// Look fills it in for a post that is not sent yet.
func (c *ChatCrossed) Look(agentID, channelID, root string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	return c.look(d, agentID, channelID, root)
}

// lookTx does it once more as the post is stored, so that of two at once the second sees the first.
func (c *ChatCrossed) lookTx(tx *sql.Tx, author string, in *ChatChannel, root string) error {
	if c == nil || root == "" && in.Kind != ChatDirect {
		return nil
	}
	if err := c.look(tx, author, in.ID, root); err != nil {
		return err
	}
	if c.Hold && c.Count > 0 {
		return ErrChatCrossed
	}
	return nil
}
