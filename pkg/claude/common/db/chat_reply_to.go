package db

import (
	"database/sql"
	"strings"
)

// A post can answer one other post of its thread, the first one or an answer. The reference is kept
// apart from the text (ChatPost.InReplyTo), and the other post is shown with it as it is now.

// chatRepliedChars is how much of the other post is read for its line.
const chatRepliedChars = 500

// ChatReplied is the post that another one answers, in one line.
type ChatReplied struct {
	*ChatPost
	// Line is its first line with words, "" when it has none or is deleted.
	Line string
}

// ChatRepliedOf returns what the posts answer, by the id of the post that is answered.
func ChatRepliedOf(posts []*ChatPost) (map[string]ChatReplied, error) {
	out := map[string]ChatReplied{}
	var ids []any
	asked := map[string]bool{}
	for _, p := range posts {
		if p.InReplyTo != "" && !asked[p.InReplyTo] {
			asked[p.InReplyTo] = true
			ids = append(ids, p.InReplyTo)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := queryRows(d, scanChatPost, strings.Replace(chatPostSelect, "p.body", "substr(p.body, 1, ?)", 1)+
		` WHERE p.id IN (?`+strings.Repeat(`, ?`, len(ids)-1)+`)`, append([]any{chatRepliedChars}, ids...)...)
	for _, p := range list {
		one := ChatReplied{ChatPost: p}
		if p.DeletedAt.IsZero() {
			one.Line = strings.TrimSpace(firstLineWithWords(p.Body))
		}
		out[p.ID] = one
	}
	return out, err
}

// chatReplyToTx refuses a reference to a post outside the thread that starts at root.
func chatReplyToTx(tx *sql.Tx, channelID, root, id string) error {
	if id == "" {
		return nil
	}
	to, err := getChatPost(tx, id)
	if err != nil {
		return err
	}
	if root == "" || to.ChannelID != channelID || to.Thread() != root {
		return chatInvalid("the post %s is not in the thread that this answers in", id)
	}
	return nil
}

// chatRepliedChangedTx has the answers to a post read again, as they show its first line.
func chatRepliedChangedTx(tx *sql.Tx, p *ChatPost, version int64) error {
	_, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE root_id = ? AND in_reply_to = ?`, version, p.Thread(), p.ID)
	return err
}

// ChatWhoWaitsFor lists whose questions in the thread wait for the participant, and who proposed to
// them that it is done.
func ChatWhoWaitsFor(root, participant string) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) }, `SELECT author FROM chat_posts p
		WHERE (p.id = ?1 OR p.root_id = ?1) AND p.asks = ?2 AND p.ended = '' AND p.deleted_at IS NULL
			AND NOT EXISTS(SELECT 1 FROM chat_posts a WHERE a.root_id = ?1 AND a.author = ?2 AND a.seq > p.seq AND a.source = '')
		UNION SELECT p.author FROM chat_threads t JOIN chat_posts p ON p.id = t.proposed_post WHERE t.root_id = ?1 AND t.proposed_to = ?2 ORDER BY 1`, root, participant)
}
