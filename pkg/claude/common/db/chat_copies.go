package db

import (
	"cmp"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Posts of a thread can be copied into a new one. A copy is a post of whoever made the thread:
// theirs to delete, and within their limits. chat_copied_posts says that it is a copy and whose
// words it has, and every read of a post brings that along (ChatPost.Copied). A copy stays as it
// was made, whatever becomes of the original.

// ChatCopiesMax is how many posts one new thread can start with.
const ChatCopiesMax = 200

// ChatSourceCopy is the ChatPost.Source of the copies after the first: a thread that starts with
// many is one new thing, nobody takes part in it by a copy, and none is an answer. It is no
// automatic notice.
const ChatSourceCopy = "copy"

// chatNoNotice: the post p was written by somebody, or is a copy of one that was.
const chatNoNotice = `p.source IN ('', '` + ChatSourceCopy + `')`

// ChatCopied is on a post that is a copy.
type ChatCopied struct {
	// Copy numbers the time that it was made in, Ordinal the post among the Of of that time.
	Copy    int64 `json:"copy"`
	Ordinal int   `json:"n"`
	Of      int   `json:"of"`
	// Post, Thread and Channel are where it was copied from. They can be gone.
	Post    string `json:"post"`
	Thread  string `json:"thread"`
	Channel string `json:"channel"`
	// Author, AuthorName and At are the original's.
	Author     string `json:"author"`
	AuthorName string `json:"name"`
	At         int64  `json:"at"`
}

// Last reports whether no copy comes after it.
func (c *ChatCopied) Last() bool { return c.Ordinal == c.Of }

// WrittenAt is when the original was written.
func (c *ChatCopied) WrittenAt() time.Time { return time.Unix(0, c.At) }

// chatCopiedSQL is ChatPost.Copied of the post p, as JSON or NULL.
const chatCopiedSQL = `(SELECT json_object('copy', y.copy_id, 'n', y.ordinal, 'of', z.posts, 'post', y.source_post, 'thread', z.from_root, 'channel', z.from_channel,
	'author', y.author, 'name', y.author_name, 'at', y.written_at) FROM chat_copied_posts y JOIN chat_copies z ON z.id = y.copy_id WHERE y.post_id = p.id)`

// Origin is the post as its author wrote it, as far as who and when go: of a copy the original's,
// else the post itself.
func (p *ChatPost) Origin() *ChatPost {
	if p.Copied == nil {
		return p
	}
	return &ChatPost{ID: p.Copied.Post, Author: p.Copied.Author, AuthorName: p.Copied.AuthorName, CreatedAt: p.Copied.WrittenAt()}
}

// ChatPostsAfter returns the posts of the thread after number seq that can be copied, the oldest
// first and at most limit.
func ChatPostsAfter(root string, seq int64, limit int) ([]*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatPost, chatPostSelect+` WHERE p.root_id = ? AND p.seq > ? AND p.deleted_at IS NULL AND `+chatNoNotice+` ORDER BY p.seq LIMIT ?`, root, seq, limit)
}

// NewChatCopies is a new thread that starts with copies.
type NewChatCopies struct {
	// First is the first copy: the channel, who makes the thread, the key, whom it names and wakes.
	// Its text comes from Posts.
	First NewChatPost
	// Posts are the originals, all of one thread, in the order that they get.
	Posts []*ChatPost
	// Files are the copied files by original post. The caller removes them if nothing is made.
	Files map[string][]ChatFile
	Name  string
	// Fold folds the originals where they are (chat_folds.go).
	Fold bool
	// Request is what was asked for, as a retry with the same key repeats it.
	Request string
	// Words are the maker's own, an answer below the copies; nil for none.
	Words *NewChatPost
}

func (in *NewChatCopies) check() (err error) {
	switch {
	case len(in.Posts) == 0:
		return chatInvalid("which posts? There is none to copy")
	case len(in.Posts) > ChatCopiesMax:
		return chatInvalid("at most %d posts can be copied at once", ChatCopiesMax)
	case in.First.Author == "":
		return chatInvalid("a post needs an author")
	case len(in.First.Key) > chatClientKeyMaxBytes:
		return chatInvalid("a key has at most %d bytes", chatClientKeyMaxBytes)
	}
	for _, p := range in.Posts {
		if p.Thread() != in.Posts[0].Thread() {
			return chatInvalid("the posts are of more than one thread")
		}
	}
	if err := chatHere(in.First.Author); err != nil {
		return err
	}
	if in.Name, err = CheckChatThreadName(in.Name); err != nil {
		return err
	}
	if in.Words != nil {
		return CheckChatBody(in.Words.Body, false)
	}
	return nil
}

// sentCopy is NewChatPost.sent of the first copy. It has none of the copied text, which can be
// changed or gone when the request comes again.
func sentCopy(key, request string) string {
	return (&NewChatPost{Key: key, copyOf: request}).sent("")
}

// ChatCopiesByKey returns the first post of the thread that the author made with the key, nil for a
// key that is new. Another request with it is ErrChatKeyConflict.
func ChatCopiesByKey(channelID, author, key, request string) (*ChatPost, error) {
	if key == "" {
		return nil, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	p, err := chatPostByKey(d, channelID, author, key)
	if errors.Is(err, ErrChatPostNotFound) {
		return nil, nil
	} else if err == nil && p.sent != sentCopy(key, request) {
		return nil, ErrChatKeyConflict
	}
	return p, err
}

// copyBody is the text of a copy: the original's, with the options of a question. An original can
// do without a text where a copy cannot, and then the copy says what it was.
func copyBody(tx *sql.Tx, p *ChatPost, files bool) (string, error) {
	body := truncateUTF8(p.Body+chatOptionsAsText(p.Choices), ChatPostMaxBytes)
	if files || strings.TrimSpace(body) != "" {
		return body, nil
	}
	start, err := chatStartOfTx(tx, p.ID)
	if err != nil {
		return "", err
	}
	if start != nil {
		return "(started the agent " + cmp.Or(start.Name, start.Agent) + ")", nil
	}
	return "(its files were removed)", nil
}

// CopyChatPosts makes the thread, all of it or nothing. A key that the maker already used gives
// the first post of the thread from then back, created false. words is the post with the maker's own.
func CopyChatPosts(in NewChatCopies) (first, words *ChatPost, created bool, err error) {
	if err := in.check(); err != nil {
		return nil, nil, false, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		from := in.Posts[0]
		res, err := tx.Exec(`INSERT INTO chat_copies (from_channel, from_root, made_by, made_at, posts) VALUES (?, ?, ?, ?, ?)`,
			from.ChannelID, from.Thread(), in.First.Author, dbTime(now), len(in.Posts))
		if err != nil {
			return err
		}
		made, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for i, p := range in.Posts {
			// Again: it can be changed or deleted since it was read.
			p, err := getChatPost(tx, p.ID)
			if err != nil {
				return err
			}
			if !p.DeletedAt.IsZero() || p.Source != "" && p.Source != ChatSourceCopy {
				return chatInvalid("%s cannot be copied: it is deleted, or an automatic notice", p.ID)
			}
			origin := p.Origin()
			one := NewChatPost{ChannelID: in.First.ChannelID, Author: in.First.Author, AuthorName: in.First.AuthorName, Source: ChatSourceCopy}
			if i == 0 {
				one = in.First
				one.copyOf = in.Request
			} else {
				one.ReplyTo = first.ID
			}
			one.Title, one.Files = p.Title, in.Files[p.ID]
			if one.Body, err = copyBody(tx, p, len(one.Files) > 0); err != nil {
				return err
			}
			one.copied = &ChatCopied{Copy: made, Ordinal: i + 1, Post: p.ID, Author: origin.Author, AuthorName: origin.AuthorName, At: origin.CreatedAt.UnixNano()}
			post, isNew, err := addChatPostTx(tx, now, one)
			if err != nil {
				return err
			}
			if i > 0 {
				continue
			}
			if first, created = post, isNew; !created {
				_, err := tx.Exec(`DELETE FROM chat_copies WHERE id = ?`, made)
				return err
			}
			if _, err := tx.Exec(`UPDATE chat_copies SET to_root = ? WHERE id = ?`, first.ID, made); err != nil {
				return err
			}
		}
		if in.Name != "" {
			if err := setChatThreadNameTx(tx, first.ID, first.ChannelID, in.First.Author, in.Name, first.Version, now); err != nil {
				return err
			}
		}
		if in.Words != nil {
			own := *in.Words
			own.ChannelID, own.ReplyTo, own.Author, own.AuthorName = first.ChannelID, first.ID, in.First.Author, in.First.AuthorName
			if words, _, err = addChatPostTx(tx, now, own); err != nil {
				return err
			}
		}
		if in.Fold {
			if _, err := foldChatCopiesTx(tx, made, in.First.Author, in.First.AuthorName, true, now); err != nil {
				return err
			}
		}
		return touchChatOriginalsTx(tx, made)
	})
	if err != nil {
		return nil, nil, false, err
	}
	return first, words, created, nil
}

// chatOptionsAsText lists the options of a question, which a copy does not ask again.
func chatOptionsAsText(c *ChatChoices) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n")
	for _, o := range c.Options {
		b.WriteString("\n- " + o.Label)
		if o.Descr != "" {
			b.WriteString(": " + o.Descr)
		}
	}
	return b.String()
}

func addChatCopiedTx(tx *sql.Tx, id string, c *ChatCopied) error {
	_, err := tx.Exec(`INSERT INTO chat_copied_posts (post_id, copy_id, ordinal, source_post, author, author_name, written_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, c.Copy, c.Ordinal, c.Post, c.Author, c.AuthorName, c.At)
	return err
}

// ChatContinued is a thread that posts were copied into.
type ChatContinued struct {
	// From is the first of the originals, Posts how many there were.
	From  string
	Posts int
	// Folded: they are folded (chat_folds.go).
	Folded bool
	// Channel, Thread and Name are the new thread's.
	Channel, Thread, Name string
}

// ChatContinuedIn returns the threads that were made with copies of the posts, by the first post
// that each has, the oldest first. A thread whose first post is deleted is none.
func ChatContinuedIn(posts []*ChatPost) (map[string][]ChatContinued, error) {
	out := map[string][]ChatContinued{}
	roots := map[string]bool{}
	var args []any
	for _, p := range posts {
		if root := p.Thread(); !roots[root] {
			roots[root], args = true, append(args, root)
		}
	}
	if len(args) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	all, err := queryRows(d, func(s rowScanner) (c ChatContinued, err error) {
		return c, s.Scan(&c.From, &c.Posts, &c.Channel, &c.Thread, &c.Name, &c.Folded)
	}, `SELECT y.source_post, z.posts, p.channel_id, p.id, COALESCE(t.title, ''),
		COALESCE((SELECT folded FROM chat_folds WHERE copy_id = z.id ORDER BY id DESC LIMIT 1), 0) FROM chat_copies z
		JOIN chat_copied_posts y ON y.copy_id = z.id AND y.ordinal = 1 JOIN chat_posts p ON p.id = z.to_root
		LEFT JOIN chat_threads t ON t.root_id = p.id
		WHERE z.from_root IN (?`+strings.Repeat(", ?", len(args)-1)+`) AND p.deleted_at IS NULL ORDER BY z.id`, args...)
	for _, c := range all {
		out[c.From] = append(out[c.From], c)
	}
	return out, err
}
