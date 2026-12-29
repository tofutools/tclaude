package db

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Posts that went on in a new thread can be folded in the old one, for everybody: they are one line
// there that leads to the new thread. Nothing of them changes. chat_folds says who folded or
// unfolded the posts of a copying, and when. A row is only ever added, and the last one counts.

// ChatFold is on a post that is folded.
type ChatFold struct {
	// Copy is the same for all that are folded together.
	Copy int64
	// Channel, Thread and Name are of the thread that the post went on in.
	Channel, Thread, Name string
	// By folded it, and was called ByName then.
	By, ByName string
	At         time.Time
}

// ErrChatNoCopies says that a thread has none of another one's posts.
var ErrChatNoCopies = errors.New("this thread doesn't start with posts copied from another one")

// ChatCopiedFrom returns the channel that the first posts of the thread root were copied from.
func ChatCopiedFrom(root string) (channelID string, err error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	err = d.QueryRow(`SELECT from_channel FROM chat_copies WHERE to_root = ?`, root).Scan(&channelID)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrChatNoCopies
	}
	return channelID, err
}

// SetChatFold folds the posts that the thread root was made with where they came from, or unfolds
// them. It reports whether that changed anything.
func SetChatFold(root, by, byName string, folded bool) (changed bool, err error) {
	if err := chatHere(by); err != nil {
		return false, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		var made int64
		var from string
		err := tx.QueryRow(`SELECT id, from_channel FROM chat_copies WHERE to_root = ?`, root).Scan(&made, &from)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrChatNoCopies
		} else if err != nil {
			return err
		}
		c, err := getChatChannel(tx, `c.id = ?`, from)
		if err != nil {
			return err
		}
		if c.ReadOnly() {
			return ErrChatReadOnly
		}
		if changed, err = foldChatCopiesTx(tx, made, by, byName, folded, now); err != nil || !changed {
			return err
		}
		return touchChatOriginalsTx(tx, made)
	})
	return changed && err == nil, err
}

func foldChatCopiesTx(tx *sql.Tx, made int64, by, byName string, folded bool, now time.Time) (changed bool, err error) {
	return chatRowsChanged(tx, `INSERT INTO chat_folds (copy_id, folded, by, by_name, at) SELECT ?1, ?2, ?3, ?4, ?5
		WHERE ?2 <> COALESCE((SELECT folded FROM chat_folds WHERE copy_id = ?1 ORDER BY id DESC LIMIT 1), 0)`, made, folded, by, byName, dbTime(now))
}

// touchChatOriginalsTx has the readers of the posts that were copied read them again.
func touchChatOriginalsTx(tx *sql.Tx, made int64) error {
	if _, err := tx.Exec(`UPDATE chat_channels SET version = version + 1 WHERE id = (SELECT from_channel FROM chat_copies WHERE id = ?)`, made); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE chat_posts SET version = (SELECT version FROM chat_channels WHERE id = chat_posts.channel_id)
		WHERE id IN (SELECT source_post FROM chat_copied_posts WHERE copy_id = ?)`, made)
	return err
}

// ChatFoldsOf returns by post in which threads the posts went on that they are folded for, the one
// that was folded last at the end. The first post of a thread, a deleted one, and one whose copy is
// deleted are not folded.
func ChatFoldsOf(posts []*ChatPost) (map[string][]ChatFold, error) {
	out, asked, roots := map[string][]ChatFold{}, map[string]bool{}, map[string]bool{}
	var args []any
	for _, p := range posts {
		if p.RootID == "" || !p.DeletedAt.IsZero() {
			continue
		}
		asked[p.ID] = true
		if !roots[p.RootID] {
			roots[p.RootID], args = true, append(args, p.RootID)
		}
	}
	if len(args) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	type row struct {
		post string
		fold ChatFold
	}
	all, err := queryRows(d, func(s rowScanner) (r row, err error) {
		var at int64
		err = s.Scan(&r.post, &r.fold.Copy, &r.fold.Channel, &r.fold.Thread, &r.fold.Name, &r.fold.By, &r.fold.ByName, &at)
		r.fold.At = time.Unix(0, at)
		return r, err
	}, `SELECT y.source_post, z.id, first.channel_id, first.id, COALESCE(t.title, ''), f.by, f.by_name, f.at FROM chat_copies z
		JOIN chat_folds f ON f.id = (SELECT MAX(id) FROM chat_folds WHERE copy_id = z.id) AND f.folded = 1
		JOIN chat_posts first ON first.id = z.to_root AND first.deleted_at IS NULL
		JOIN chat_copied_posts y ON y.copy_id = z.id JOIN chat_posts p ON p.id = y.post_id AND p.deleted_at IS NULL
		LEFT JOIN chat_threads t ON t.root_id = first.id
		WHERE z.from_root IN (?`+strings.Repeat(", ?", len(args)-1)+`) ORDER BY f.id`, args...)
	for _, r := range all {
		if asked[r.post] {
			out[r.post] = append(out[r.post], r.fold)
		}
	}
	return out, err
}
