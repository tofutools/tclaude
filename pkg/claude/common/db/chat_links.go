package db

import (
	"database/sql"
	"strings"
)

// ChatLink is a channel that a post's text names: Text is what stands after the "#",
// folded.
type ChatLink struct {
	Text    string
	Channel string
}

func setChatLinksTx(tx *sql.Tx, postID string, links []ChatLink) error {
	if _, err := tx.Exec(`DELETE FROM chat_channel_links WHERE post_id = ?`, postID); err != nil {
		return err
	}
	for _, l := range links {
		// A channel can be gone since it was found.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_channel_links (post_id, text, channel_id)
			SELECT ?, ?, id FROM chat_channels WHERE id = ?`, postID, l.Text, l.Channel); err != nil {
			return err
		}
	}
	return nil
}

// ChatLinksOf returns the channels that each of the posts names, by post id.
func ChatLinksOf(posts []*ChatPost) (map[string][]ChatLink, error) {
	out := map[string][]ChatLink{}
	if len(posts) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	args := make([]any, len(posts))
	for i, p := range posts {
		args[i] = p.ID
	}
	type row struct {
		post string
		ChatLink
	}
	list, err := queryRows(d, func(s rowScanner) (l row, err error) { return l, s.Scan(&l.post, &l.Text, &l.Channel) },
		`SELECT post_id, text, channel_id FROM chat_channel_links WHERE post_id IN (?`+strings.Repeat(`, ?`, len(args)-1)+`) ORDER BY text`, args...)
	for _, l := range list {
		out[l.post] = append(out[l.post], l.ChatLink)
	}
	return out, err
}
