package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// A thread can have a name of its own, chat_threads.title. Without one it goes by the first line
// of its first post.

// ChatThreadNameMax is in characters.
const ChatThreadNameMax = 120

// CheckChatThreadName returns the name as it is stored. "" takes the name away.
func CheckChatThreadName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !chatOneLine(name) {
		return "", chatInvalid("a thread's name is one line of text")
	}
	if utf8.RuneCountInString(name) > ChatThreadNameMax {
		return "", chatInvalid("a thread's name has at most %d characters", ChatThreadNameMax)
	}
	return name, nil
}

// RenameChatThread names the thread that a post is in. That is no change of its state, and is
// new for nobody.
func RenameChatThread(postID, by, name string) error {
	name, err := CheckChatThreadName(name)
	if err != nil {
		return err
	}
	return withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, postID)
		if err != nil {
			return err
		}
		if err := chatMayChange(by, c); err != nil {
			return err
		}
		var before string
		if err := tx.QueryRow(`SELECT title FROM chat_threads WHERE root_id = ?`, p.Thread()).Scan(&before); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if before == name {
			return nil
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		return setChatThreadNameTx(tx, p.Thread(), c.ID, by, name, version, now)
	})
}

func setChatThreadNameTx(tx *sql.Tx, root, channelID, by, name string, version int64, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO chat_threads (root_id, channel_id, title, updated_by, updated_at, version) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(root_id) DO UPDATE SET title = excluded.title, version = excluded.version`, root, channelID, name, by, dbTime(now), version)
	return err
}

// chatNameWords are the words of a text, as the posts' index has them: without case and accents.
func chatNameWords(text string) []string {
	var plain strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(text)) {
		if !unicode.Is(unicode.Mn, r) {
			plain.WriteRune(r)
		}
	}
	return strings.FieldsFunc(plain.String(), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.Is(unicode.Co, r) })
}

// chatNameFits reports whether all terms are in the name.
func chatNameFits(terms []chatTerm, name string) bool {
	has := chatNameWords(name)
	for _, term := range terms {
		words := chatNameWords(term.text)
		fits := len(words) == 0
		for at := 0; !fits && at+len(words) <= len(has); at++ {
			last := at + len(words) - 1
			fits = slices.Equal(has[at:last], words[:len(words)-1]) &&
				(has[last] == words[len(words)-1] || term.beginning && strings.HasPrefix(has[last], words[len(words)-1]))
		}
		if !fits {
			return false
		}
	}
	return len(terms) > 0
}

// chatThreadsNamed returns, as a JSON list, the first posts of the threads whose name has the
// words that somebody typed, in one channel or for "" in all.
func chatThreadsNamed(ctx context.Context, d *sql.DB, text, channelID string) (list string, any bool, err error) {
	rows, err := d.QueryContext(ctx, `SELECT root_id, title FROM chat_threads WHERE title <> '' AND (?1 = '' OR channel_id = ?1)`, channelID)
	if err != nil {
		return "", false, err
	}
	type named struct{ root, name string }
	all, err := collectRows(rows, func(s rowScanner) (n named, err error) { return n, s.Scan(&n.root, &n.name) })
	if err != nil {
		return "", false, err
	}
	terms, roots := chatTermsOf(text), []string{}
	for _, n := range all {
		if chatNameFits(terms, n.name) {
			roots = append(roots, n.root)
		}
	}
	out, err := json.Marshal(roots)
	return string(out), len(roots) > 0, err
}
