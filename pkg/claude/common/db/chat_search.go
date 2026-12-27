package db

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The search over the chat's posts, on the index chat_posts_fts, and over the names
// of agents and channels.

// ChatSearch says which posts to find. Deleted ones are never found.
type ChatSearch struct {
	// Text is what somebody typed: words that must all be in the post, "a phrase"
	// in quotes, and the beginning of the last word. "" finds every post that the
	// rest allows.
	Text string
	// Channels are the only ones that are looked in, nil for every one there is.
	Channels []string
	// First: only those that begin a thread, written by somebody.
	First bool
	// NoStarts leaves out the entries that a start failed.
	NoStarts bool
	// Post is the one post to find, by its id.
	Post string
	// Authors are the participants of whom one wrote it, nil for anybody.
	Authors []string
	// Since and Until bound when it was written. Until itself is outside.
	Since, Until time.Time
	// Before is the post after which an earlier page ended.
	Before string
	Limit  int
}

// ChatHit is a post that was found.
type ChatHit struct {
	Post *ChatPost
	// Piece is the part of the text around what was found, or its beginning.
	Piece []ChatPiece
	// n is its place among all posts.
	n int64
}

// ChatPiece is a stretch of a hit's text. Match: it is what was searched for.
type ChatPiece struct {
	Text  string `json:"text"`
	Match bool   `json:"match,omitempty"`
}

const (
	chatPieceWords = 32
	chatPieceRunes = 240
	// A shorter beginning of a word fits so many words that collecting them takes
	// 100 ms with 200,000 posts, however few of them are wanted.
	chatPrefixRunes = 4
	chatSearchTerms = 32
	// These enclose a match in what the index gives back.
	chatMatchStart, chatMatchEnd = "\x02", "\x03"
)

// chatPieceSQL is the text around a match, for chatPieces.
var chatPieceSQL = `snippet(chat_posts_fts, 0, char(2), char(3), '…', ` + strconv.Itoa(chatPieceWords) + `)`

// ChatSearchable reports whether there is a word in the text to search for, and
// whether the last one is too short to be the beginning of a longer one.
func ChatSearchable(text string) (ok, short bool) {
	query := chatFTSQuery(text)
	return query != "", query != "" && !strings.HasSuffix(query, "*") && !strings.HasSuffix(strings.TrimSpace(text), `"`)
}

// chatTerm is a word or a phrase of what was typed.
type chatTerm struct {
	text string
	// beginning: its last word can go on.
	beginning bool
}

// chatFTSQuery writes the typed text as a query of the index. Each term is quoted,
// so that nothing in it is syntax: a word with a - or a : in it is a phrase.
func chatFTSQuery(text string) string {
	var terms []string
	for _, term := range chatTermsOf(text) {
		quoted := `"` + term.text + `"`
		if term.beginning {
			quoted += "*"
		}
		terms = append(terms, quoted)
	}
	return strings.Join(terms, " ")
}

func chatTermsOf(text string) (terms []chatTerm) {
	isWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }
	add := func(term string, beginning bool) {
		if len(terms) == chatSearchTerms || !strings.ContainsFunc(term, isWord) {
			return
		}
		last := []rune(term[strings.LastIndexFunc(term, func(r rune) bool { return !isWord(r) && !unicode.IsMark(r) })+1:])
		terms = append(terms, chatTerm{term, beginning && len(last) >= chatPrefixRunes})
	}
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", " "), " ")
	parts := strings.Split(text, `"`)
	for i, part := range parts {
		if i%2 == 1 && i < len(parts)-1 {
			add(strings.Join(strings.Fields(part), " "), false)
			continue
		}
		words := strings.Fields(part)
		for j, word := range words {
			add(word, i == len(parts)-1 && j == len(words)-1)
		}
	}
	return terms
}

// withColumns scans further columns behind those that a scan function takes.
type withColumns struct {
	rowScanner
	more []any
}

func (s withColumns) Scan(dest ...any) error {
	return s.rowScanner.Scan(append(dest, s.more...)...)
}

// SearchChatPosts returns the newest posts that fit, newest first, and whether there
// are more. A thread's first post also fits by the thread's name. It stops when ctx ends.
func SearchChatPosts(ctx context.Context, in ChatSearch) (hits []ChatHit, more bool, err error) {
	d, err := Open()
	if err != nil {
		return nil, false, err
	}
	if hits, err = searchChatPosts(ctx, d, in, ""); err != nil {
		return nil, false, err
	}
	if in.Text != "" {
		named, some, err := chatThreadsNamed(ctx, d, in.Text, "")
		if err != nil {
			return nil, false, err
		}
		if some {
			// Both are the newest in the same order, so that together they are too.
			byName, err := searchChatPosts(ctx, d, in, named)
			if err != nil {
				return nil, false, err
			}
			hits = mergeChatHits(hits, byName)
		}
	}
	if len(hits) > in.Limit {
		return hits[:in.Limit], true, nil
	}
	return hits, false, nil
}

func mergeChatHits(a, b []ChatHit) []ChatHit {
	out := make([]ChatHit, 0, len(a)+len(b))
	for len(a) > 0 || len(b) > 0 {
		switch {
		case len(b) == 0 || len(a) > 0 && a[0].n > b[0].n:
			out, a = append(out, a[0]), a[1:]
		case len(a) == 0 || b[0].n > a[0].n:
			out, b = append(out, b[0]), b[1:]
		default:
			out, a, b = append(out, a[0]), a[1:], b[1:]
		}
	}
	return out
}

// searchChatPosts returns up to one more than in.Limit. With among, a JSON list of posts, those
// alone are looked at, and not for the words.
func searchChatPosts(ctx context.Context, d *sql.DB, in ChatSearch, among string) (hits []ChatHit, err error) {
	var where []string
	var args []any
	need := func(clause string, value any) {
		where, args = append(where, clause), append(args, value)
	}
	// The numbers of the posts that somebody may read, or that somebody wrote, come
	// first, from an index. Else a word that is frequent elsewhere has every such post
	// read in vain. The + keeps the order by the words' index.
	from, piece, order, number := `FROM chat_posts p`, `''`, `p.n`, `p.n`
	named := among != ""
	if named {
		need(`p.id IN (SELECT value FROM json_each(?))`, among)
	} else if words := chatFTSQuery(in.Text); words != "" {
		number = `+f.rowid`
		// The index gives its rows newest first, and only as many as are asked for.
		from, order = `FROM chat_posts_fts f CROSS JOIN chat_posts p ON p.n = f.rowid`, `f.rowid`
		piece = chatPieceSQL
		need(`chat_posts_fts MATCH ?`, words)
	}
	where = append(where, `p.deleted_at IS NULL`)
	if in.NoStarts {
		need(`p.source <> ?`, ChatSourceStart)
	}
	if in.First {
		where = append(where, `p.root_id IS NULL AND p.source = ''`)
	}
	for _, among := range []struct {
		column string
		values []string
	}{{"channel_id", in.Channels}, {"author", in.Authors}} {
		if among.values == nil {
			continue
		}
		list, err := json.Marshal(among.values)
		if err != nil {
			return nil, err
		}
		if named {
			// These are few: look at each.
			need(`+p.`+among.column+` IN (SELECT value FROM json_each(?))`, string(list))
			continue
		}
		need(number+` IN (SELECT n FROM chat_posts WHERE `+among.column+` IN (SELECT value FROM json_each(?)))`, string(list))
	}
	if in.Post != "" {
		need(`p.id = ?`, in.Post)
	}
	for _, bound := range []struct {
		at      time.Time
		compare string
	}{{in.Since, ` >= ?`}, {in.Until, ` < ?`}} {
		if bound.at.IsZero() {
			continue
		}
		n, err := chatPostAt(ctx, d, bound.at)
		if err != nil {
			return nil, err
		}
		need(order+bound.compare, n)
	}
	if in.Before != "" {
		// One that may not be read is like one that is not there.
		var among []byte
		if in.Channels != nil {
			if among, err = json.Marshal(in.Channels); err != nil {
				return nil, err
			}
		}
		where = append(where, order+` < (SELECT n FROM chat_posts WHERE id = ? AND (? OR channel_id IN (SELECT value FROM json_each(?))))`)
		args = append(args, in.Before, in.Channels == nil, cmp.Or(string(among), `[]`))
	}
	args = append(args, in.Limit+1)
	columns, _, _ := strings.Cut(chatPostSelect, ` FROM chat_posts p`)
	rows, err := d.QueryContext(ctx, strings.TrimRight(columns, " \t\n")+`, p.n, `+piece+` `+from+` WHERE `+strings.Join(where, ` AND `)+` ORDER BY `+order+` DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	hits, err = collectRows(rows, func(s rowScanner) (h ChatHit, err error) {
		var found string
		if h.Post, err = scanChatPost(withColumns{s, []any{&h.n, &found}}); err == nil {
			h.Piece = chatPieces(found, h.Post.Body)
		}
		return h, err
	})
	return hits, err
}

// chatPostAt is the number of the first post from that time on. The numbers rise with
// the time, so it halves what is left until it is found: no index has the times
// of all channels together.
func chatPostAt(ctx context.Context, d *sql.DB, at time.Time) (int64, error) {
	var low, high int64
	if err := d.QueryRowContext(ctx, `SELECT COALESCE(min(n), 0), COALESCE(max(n), 0) + 1 FROM chat_posts`).Scan(&low, &high); err != nil {
		return 0, err
	}
	for low < high {
		middle := low + (high-low)/2
		var n int64
		var before bool
		err := d.QueryRowContext(ctx, `SELECT n, created_at < ? FROM chat_posts WHERE n >= ? ORDER BY n LIMIT 1`, dbTime(at), middle).Scan(&n, &before)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			high = middle
		case err != nil:
			return 0, err
		case before:
			low = n + 1
		default:
			high = middle
		}
	}
	return low, nil
}

// chatPieces splits what the index gave into the matches and what is between them.
// Without that it is the beginning of the text.
func chatPieces(found, body string) []ChatPiece {
	if found == "" {
		if r := []rune(body); len(r) > chatPieceRunes {
			body = strings.TrimSpace(string(r[:chatPieceRunes])) + "…"
		}
		return []ChatPiece{{Text: body}}
	}
	var out []ChatPiece
	add := func(text string, match bool) {
		if text = strings.NewReplacer(chatMatchStart, "", chatMatchEnd, "").Replace(text); text != "" {
			out = append(out, ChatPiece{Text: text, Match: match})
		}
	}
	for i, part := range strings.Split(found, chatMatchStart) {
		if i == 0 {
			add(part, false)
			continue
		}
		match, rest, _ := strings.Cut(part, chatMatchEnd)
		add(match, true)
		add(rest, false)
	}
	return out
}

// AgentName is what an agent is found by.
type AgentName struct {
	AgentID, ConvID, Name string
	Retired               bool
	// Grouped: it is in a group.
	Grouped bool
}

// ListAgentNames lists every agent of this node with its name by the rule of
// AgentDisplayTitle, the newest first. It leaves out those that moved to another one.
func ListAgentNames() ([]AgentName, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (a AgentName, err error) {
		return a, s.Scan(&a.AgentID, &a.ConvID, &a.Name, &a.Retired, &a.Grouped)
	}, `SELECT a.agent_id, a.current_conv_id,
		substr(COALESCE(NULLIF(ci.custom_title, ''), NULLIF(a.pending_name, ''), NULLIF(ci.summary, ''), ci.first_prompt, ''), 1, 200),
		a.retired_at IS NOT NULL, EXISTS (SELECT 1 FROM agent_group_members m WHERE m.agent_id = a.agent_id)
		FROM agents a LEFT JOIN conv_index ci ON ci.conv_id = a.current_conv_id
		WHERE a.retired_at IS NULL OR NOT EXISTS (SELECT 1 FROM agent_federation_presence p WHERE p.agent_id = a.agent_id AND p.state = 'away')
		ORDER BY a.created_at DESC, a.rowid DESC`)
}

// ListAllChatGroupChannels lists the channels of all groups, archived ones and those of
// deleted groups too.
func ListAllChatGroupChannels() ([]*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatChannel, chatChannelSelect+` WHERE c.kind <> 'direct' ORDER BY c.kind <> 'main', c.name, c.created_at, c.id`)
}

// ChatDirectChannelsWith lists the direct channels with a post that one of the
// participants is in: those of the reader first, or with only those alone, and the one
// with the newest post first.
func ChatDirectChannelsWith(participants []string, reader string, only bool, limit int) ([]*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := json.Marshal(participants)
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatChannel, chatChannelSelect+` WHERE c.kind = 'direct' AND c.last_seq > 0
		AND c.id IN (SELECT channel_id FROM chat_members WHERE participant IN (SELECT value FROM json_each(?1)))
		AND (NOT ?3 OR c.id IN (SELECT channel_id FROM chat_members WHERE participant = ?2))
		ORDER BY c.id IN (SELECT channel_id FROM chat_members WHERE participant = ?2) DESC,
			(SELECT p.n FROM chat_posts p WHERE p.channel_id = c.id AND p.seq = c.last_seq) DESC, c.id LIMIT ?4`, string(list), reader, only, limit)
}
