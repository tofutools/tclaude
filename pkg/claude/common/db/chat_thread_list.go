package db

import (
	"database/sql"
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// The lists of open and done threads. chat_threads.listed_at is a thread's place in
// them: an open one goes by its last answer, or by the question when it has none, a done
// one by when it was marked. It is 0 for one with nothing left to show.

// chatThreadListed sets listed_at after a change of the thread. Migration 369 has the same
// rule for the threads from before.
const chatThreadListed = `UPDATE chat_threads SET listed_at = CASE
	WHEN replies = 0 AND NOT EXISTS (SELECT 1 FROM chat_posts r WHERE r.id = chat_threads.root_id AND r.deleted_at IS NULL) THEN 0
	WHEN state = 'done' THEN updated_at
	ELSE COALESCE((SELECT l.created_at FROM chat_posts l WHERE l.channel_id = chat_threads.channel_id AND l.seq = chat_threads.last_seq),
		(SELECT r.created_at FROM chat_posts r WHERE r.id = chat_threads.root_id), 0)
	END WHERE root_id = ?`

func listChatThreadTx(tx *sql.Tx, root string) error {
	_, err := tx.Exec(chatThreadListed, root)
	return err
}

// ChatThreadPage asks for a page of threads, the newest first.
type ChatThreadPage struct {
	// Channels are the ids of those to look in.
	Channels []string
	Done     bool
	// Proposed are only those of the open ones that are proposed as done.
	Proposed bool
	// NotLater leaves out those that the operator muted until a time, NotMuted those for good.
	NotLater, NotMuted bool
	// Before is ListedThread.Mark of the last one on the page before, "" for the first page.
	Before string
	Limit  int
}

type ListedThread struct {
	ChatThread
	First *ChatPost
	// Last is the newest answer, nil without one.
	Last *ChatPost
}

// Mark is where the next page goes on after this thread.
func (t ListedThread) Mark() string {
	return strconv.FormatInt(t.ListedAt.UnixNano(), 10) + "." + t.RootID
}

var chatThreadMark = regexp.MustCompile(`^([0-9]{1,18}|[0-8][0-9]{18})\.(po_[0-9a-z]+)$`)

// chatIsThread: t is one to speak of, as the page's isThread has it. A post that was opened again
// without an answer is none.
const chatIsThread = `(t.state = 'done' OR t.replies > 0 OR t.waits_for <> '' OR t.proposed_to <> '')`

// chatMutedItself goes on with NULL) for a thread t that is muted for good, and with NOT NULL) for
// one that is until a time.
const chatMutedItself = `EXISTS (SELECT 1 FROM chat_mutes q WHERE q.channel_id = t.channel_id AND q.root_id = t.root_id AND q.ends_at IS`

const chatThreadListQuery = `SELECT t.root_id FROM json_each(?1) c CROSS JOIN chat_threads t ON t.channel_id = c.value AND t.state = ?2
	WHERE (?6 = 0 OR t.proposed_to <> '') AND ` + chatIsThread + ` AND t.listed_at > 0 AND NOT (?7 AND ` + chatMutedItself + ` NOT NULL)) AND NOT (?8 AND ` + chatMutedItself + ` NULL)) AND (t.listed_at, t.root_id) < (?3, ?4) ORDER BY t.listed_at DESC, t.root_id DESC LIMIT ?5`

// ListChatThreads returns a page of threads, and whether there are more.
func ListChatThreads(in ChatThreadPage) (out []ListedThread, more bool, err error) {
	if in.Limit <= 0 {
		return nil, false, chatInvalid("a page needs a limit")
	}
	at, root := int64(math.MaxInt64), ""
	if in.Before != "" {
		m := chatThreadMark.FindStringSubmatch(in.Before)
		if m == nil {
			return nil, false, chatInvalid("before takes what the page before gave as next")
		}
		root = m[2]
		if at, err = strconv.ParseInt(m[1], 10, 64); err != nil {
			return nil, false, err
		}
	}
	d, err := Open()
	if err != nil {
		return nil, false, err
	}
	state := "open"
	if in.Done {
		state = "done"
	}
	channels, err := json.Marshal(in.Channels)
	if err != nil {
		return nil, false, err
	}
	roots, err := queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) },
		chatThreadListQuery, string(channels), state, at, root, in.Limit+1, in.Proposed, in.NotLater, in.NotMuted)
	if err != nil {
		return nil, false, err
	}
	if more = len(roots) > in.Limit; more {
		roots = roots[:in.Limit]
	}
	if len(roots) == 0 {
		return nil, false, nil
	}
	among, err := json.Marshal(roots)
	if err != nil {
		return nil, false, err
	}
	threads, err := queryRows(d, scanChatThread, chatThreadSelect+` WHERE t.root_id IN (SELECT value FROM json_each(?))
		ORDER BY t.listed_at DESC, t.root_id DESC`, string(among))
	if err != nil {
		return nil, false, err
	}
	posts, err := queryRows(d, scanChatPost, chatPostSelect+` WHERE p.id IN (SELECT value FROM json_each(?1))
		OR p.id IN (SELECT l.id FROM json_each(?1) j CROSS JOIN chat_threads t ON t.root_id = j.value
			CROSS JOIN chat_posts l ON l.channel_id = t.channel_id AND l.seq = t.last_seq WHERE t.replies > 0)`, string(among))
	if err != nil {
		return nil, false, err
	}
	first, last := map[string]*ChatPost{}, map[string]*ChatPost{}
	for _, p := range posts {
		if p.RootID == "" {
			first[p.ID] = p
		} else {
			last[p.RootID] = p
		}
	}
	for _, t := range threads {
		if first[t.RootID] != nil {
			out = append(out, ListedThread{ChatThread: t, First: first[t.RootID], Last: last[t.RootID]})
		}
	}
	return out, more, nil
}

// ChatThreadLine is a thread in one line: its name, or else the first line with words of its first post.
type ChatThreadLine struct {
	RootID, ChannelID, Line string
}

// ChatThreadLines returns the newest open threads in the channels that fit, and whether there are
// more. The thread with the id also may be a done one. Nothing else of the posts is looked at. A thread whose first post is deleted, or has no
// text and no name, is left out.
func ChatThreadLines(channels []string, id string, limit int, fits func(ChatThreadLine) bool) (out []ChatThreadLine, more bool, err error) {
	d, err := Open()
	if err != nil {
		return nil, false, err
	}
	in, err := json.Marshal(channels)
	if err != nil {
		return nil, false, err
	}
	rows, err := d.Query(`SELECT t.root_id, t.channel_id, t.title, substr(p.body, 1, 500) FROM json_each(?) c
		CROSS JOIN chat_threads t ON t.channel_id = c.value AND (t.state = 'open' OR t.root_id = ?) CROSS JOIN chat_posts p ON p.id = t.root_id
		WHERE `+chatIsThread+` AND t.listed_at > 0 AND p.deleted_at IS NULL ORDER BY t.listed_at DESC, t.root_id DESC`, string(in), id)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t ChatThreadLine
		var body string
		if err := rows.Scan(&t.RootID, &t.ChannelID, &t.Line, &body); err != nil {
			return nil, false, err
		}
		if t.Line == "" {
			t.Line = firstLineWithWords(body)
		}
		if t.Line = strings.TrimSpace(t.Line); t.Line == "" || !fits(t) {
			continue
		}
		if len(out) == limit {
			return out, true, nil
		}
		out = append(out, t)
	}
	return out, false, rows.Err()
}

// firstLineWithWords leaves out rules, fences and empty quotes.
func firstLineWithWords(body string) string {
	for line := range strings.Lines(body) {
		if !strings.HasPrefix(strings.TrimSpace(line), "```") && strings.ContainsFunc(line, func(r rune) bool {
			return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSymbol(r) && r > unicode.MaxASCII
		}) {
			return line
		}
	}
	return ""
}

// ChatMutedThreads counts the open threads of the page that the operator muted themselves: until a
// time, and for good.
func ChatMutedThreads(in ChatThreadPage) (later, forGood int, err error) {
	channels, err := json.Marshal(in.Channels)
	if err != nil {
		return 0, 0, err
	}
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	err = d.QueryRow(`SELECT COUNT(q.ends_at), COUNT(*) - COUNT(q.ends_at) FROM chat_mutes q CROSS JOIN chat_threads t ON t.root_id = q.root_id
		WHERE q.root_id <> '' AND q.channel_id IN (SELECT value FROM json_each(?1)) AND t.state = 'open' AND (?2 = 0 OR t.proposed_to <> '')
		AND `+chatIsThread+` AND t.listed_at > 0`, string(channels), in.Proposed).Scan(&later, &forGood)
	return later, forGood, err
}

// ChatOpenThreads counts the channels' open threads, those that ListChatThreads lists. A channel
// without any is left out.
func ChatOpenThreads(channels []string) (map[string]int, error) {
	list, err := json.Marshal(channels)
	if err != nil {
		return nil, err
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	type count struct {
		channel string
		n       int
	}
	counts, err := queryRows(d, func(s rowScanner) (c count, err error) { return c, s.Scan(&c.channel, &c.n) },
		`SELECT t.channel_id, COUNT(*) FROM json_each(?) c CROSS JOIN chat_threads t ON t.channel_id = c.value AND t.state = 'open' AND t.listed_at > 0
			WHERE `+chatIsThread+` GROUP BY t.channel_id`, string(list))
	out := map[string]int{}
	for _, c := range counts {
		out[c.channel] = c.n
	}
	return out, err
}

// ListChatOperatorChannels returns the ids of the channels that the operator is in, with
// along also of those that they only read along; read-only ones too.
func ListChatOperatorChannels(along bool) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) }, `
		SELECT c.id FROM chat_channels c WHERE c.last_seq > 0 AND (?1 OR
			NOT EXISTS (SELECT 1 FROM chat_read r WHERE r.participant = ?2 AND r.channel_id = c.id AND r.root_id = '' AND r.follows = ?3)
			AND (c.private = 0 OR EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = ?2)))`, along, ChatOperator, chatLeft)
}
