package db

import (
	"database/sql"
	"errors"
	"slices"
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
	// Count is of all, and Posts are the newest of them, the oldest first.
	Count int
	Posts []*ChatPost
}

var chatCrossedQuery = chatUnseenOwn + `
	SELECT w.id, COUNT(*) OVER () FROM start m CROSS JOIN own p JOIN chat_posts w ON w.id = p.id
	WHERE p.author <> ?1 AND p.deleted_at IS NULL AND p.seq > ?5 AND w.source = '' AND TRIM(w.body) <> '' AND ` + chatNotReadAsMail + `
	ORDER BY p.seq DESC LIMIT ?4`

func (c *ChatCrossed) look(q taskTx, agentID, channelID, root string) error {
	c.Count, c.Posts = 0, nil
	rows, err := q.Query(chatCrossedQuery, agentID, channelID, root, ChatCrossedShown, c.After)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &c.Count); err != nil {
			return err
		}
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
