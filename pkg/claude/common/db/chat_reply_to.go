package db

import (
	"cmp"
	"database/sql"
	"regexp"
	"slices"
	"strings"
)

// A post can answer one other post of its thread, the first one or an answer. The reference is kept
// apart from the text (ChatPost.InReplyTo), and the other post is shown with it as it is now.

// chatRepliedChars is how much of the other post is read for its line.
const chatRepliedChars = 1500

// ChatReplied is the post that another one answers, in one line.
type ChatReplied struct {
	*ChatPost
	// Line is its first line that says something (chatSaidLine), "" when it has none or is deleted.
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
	if err != nil {
		return nil, err
	}
	named, err := chatMentionsOf(d, list)
	for _, p := range list {
		one := ChatReplied{ChatPost: p}
		if p.DeletedAt.IsZero() {
			one.Line = strings.TrimSpace(chatSaidLine(p.Body, named[p.ID]))
		}
		out[p.ID] = one
	}
	return out, err
}

// chatSaidLine is the first line with the post's own words: not one that only names people or says
// whom to tell ("@only @ann"), nor a quote. A name can have spaces, so those that the post names are
// looked for. A post of nothing else has its first line. The dashboard
// has the same in saidLine (chat-tab-reply.js).
func chatSaidLine(body string, named []ChatMention) string {
	var names []string
	for _, one := range named {
		if one.Name != "" {
			names = append(names, regexp.QuoteMeta(one.Name))
		}
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	name := regexp.MustCompile(`(?i)@(?:` + strings.Join(names, "|") + `)`)
	var own strings.Builder
	for line := range strings.Lines(body) {
		says := slices.ContainsFunc(strings.Fields(name.ReplaceAllString(line, "@")), func(word string) bool { return !strings.HasPrefix(word, "@") })
		if says && !strings.HasPrefix(strings.TrimSpace(line), ">") {
			own.WriteString(line)
		}
	}
	return cmp.Or(firstLineWithWords(own.String()), firstLineWithWords(body))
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
		WHERE (p.id = ?1 OR p.root_id = ?1) AND p.asks = ?2 AND `+chatLiveQuestion("p")+`
			AND NOT EXISTS(SELECT 1 FROM chat_posts a WHERE a.root_id = ?1 AND a.author = ?2 AND a.seq > max(p.seq, COALESCE(json_extract(NULLIF(p.ended, ''), '$.since'), 0)) AND a.source = '')
		UNION SELECT p.author FROM chat_threads t JOIN chat_posts p ON p.id = t.proposed_post WHERE t.root_id = ?1 AND t.proposed_to = ?2 ORDER BY 1`, root, participant)
}
