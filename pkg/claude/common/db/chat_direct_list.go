package db

import (
	"database/sql"
	"time"
)

// A participant's own list of direct messages (table chat_direct_list). Closing one takes it
// out of the list and changes nothing else. It is closed up to a post: a newer one brings it
// back, and so does opening it.

// chatIsClosed: the direct channel c is closed for ?1, and nothing came since. What is new in
// it counts nowhere meanwhile (chatUnreadRows), and does again when it is back.
const chatIsClosed = `EXISTS (SELECT 1 FROM chat_direct_list q WHERE q.channel_id = c.id AND q.participant = ?1 AND q.closed_seq >= c.last_seq)`

// ChatDirectRow is what the list needs to know of a direct channel.
type ChatDirectRow struct {
	ChannelID string
	Closed    bool
	// RecentAt is when its newest post came, or when it was opened last if that is later.
	RecentAt time.Time
	// Waits: a thread in it waits for the participant's answer, or for them to confirm it.
	Waits bool
}

// ChatDirectRows returns them for those of channels that are the participant's own direct
// channels, by id; for nil for every one.
func ChatDirectRows(participant string, channels []string) (map[string]ChatDirectRow, error) {
	only, err := chatOnly(channels)
	if err != nil {
		return nil, err
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := queryRows(d, func(s rowScanner) (r ChatDirectRow, err error) {
		var at dbTimestamp
		err = s.Scan(&r.ChannelID, &r.Closed, &at, &r.Waits)
		r.RecentAt = at.Time()
		return r, err
	}, `SELECT c.id, `+chatIsClosed+`, MAX(COALESCE(p.created_at, c.created_at), COALESCE(l.opened_at, 0)),
			EXISTS (SELECT 1 FROM chat_threads t WHERE t.channel_id = c.id AND (t.waits_for = ?1 AND t.state = 'open' OR t.proposed_to = ?1))
		FROM chat_members m JOIN chat_channels c ON c.id = m.channel_id AND c.kind = 'direct'
		LEFT JOIN chat_posts p ON p.channel_id = c.id AND p.seq = c.last_seq
		LEFT JOIN chat_direct_list l ON l.channel_id = c.id AND l.participant = ?1
		WHERE m.participant = ?1 AND (?2 = '' OR c.id IN (SELECT value FROM json_each(NULLIF(?2, ''))))`, participant, only)
	out := map[string]ChatDirectRow{}
	for _, r := range rows {
		out[r.ChannelID] = r
	}
	return out, err
}

// CloseChatDirect takes a direct channel out of the participant's list, up to the post seq
// that they know of, or for 0 up to its newest.
func CloseChatDirect(channelID, participant string, seq int64) error {
	if err := chatHere(participant); err != nil {
		return err
	}
	return changeChatDirectList(`INSERT INTO chat_direct_list (channel_id, participant, closed_seq)
		SELECT id, ?2, CASE WHEN ?3 > 0 THEN MIN(?3, last_seq) ELSE last_seq END FROM chat_channels WHERE id = ?1
		ON CONFLICT (channel_id, participant) DO UPDATE SET closed_seq = excluded.closed_seq`, channelID, participant, seq)
}

// OpenChatDirect notes that the participant opened a direct channel, and has it in the list
// again when it was closed.
func OpenChatDirect(channelID, participant string) error {
	if err := chatHere(participant); err != nil {
		return err
	}
	return changeChatDirectList(`INSERT INTO chat_direct_list (channel_id, participant, opened_at) VALUES (?1, ?2, ?3)
		ON CONFLICT (channel_id, participant) DO UPDATE SET closed_seq = NULL, opened_at = excluded.opened_at`, channelID, participant, dbTime(time.Now()))
}

// changeChatDirectList counts as a read mark, as a mute does: the numbers change.
func changeChatDirectList(query string, args ...any) error {
	err := withChatReadTx(func(tx *sql.Tx, _ time.Time) error {
		_, err := tx.Exec(query, args...)
		return err
	})
	if err != nil {
		return err
	}
	chatReadChanges.Add(1)
	chatChanged()
	return nil
}
