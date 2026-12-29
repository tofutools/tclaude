package db

import (
	"database/sql"
	"time"
)

// ChatMuteThere is something on a linked machine that the operator muted: the whole machine, a
// channel, or with Thread a thread in it. A notice of it (chat_notices_there.go) is kept.
type ChatMuteThere struct {
	Peer    string
	Channel string
	Thread  string
	// Address is what the channel was called then, without the machine.
	Address string
	// Until is zero when it holds until it is taken off.
	Until time.Time
	Since time.Time
}

// Covers reports whether the thread of the channel there is muted by m, and with thread "" whether
// the whole channel is.
func (m ChatMuteThere) Covers(peer, channel, thread string) bool {
	return m.Peer == peer && (m.Channel == "" || m.Channel == channel && (m.Thread == "" || m.Thread == thread))
}

// Longer reports whether m lasts longer than other.
func (m ChatMuteThere) Longer(other ChatMuteThere) bool {
	return ChatMute{Until: m.Until}.longer(ChatMute{Until: other.Until})
}

// ListChatMutesThere returns what is muted on linked machines, the oldest first.
func ListChatMutesThere() ([]ChatMuteThere, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (m ChatMuteThere, err error) {
		var until, since dbTimestamp
		err = s.Scan(&m.Peer, &m.Channel, &m.Thread, &m.Address, &until, &since)
		m.Until, m.Since = until.Time(), since.Time()
		return m, err
	}, `SELECT peer, channel, thread, address, ends_at, created_at FROM chat_mutes_there ORDER BY created_at, id`)
}

// SetChatMuteThere mutes it, or changes until when.
func SetChatMuteThere(m ChatMuteThere) error {
	_, err := changeChatMutes(func(tx *sql.Tx) (sql.Result, error) {
		if _, err := tx.Exec(`DELETE FROM chat_mutes_over WHERE peer = ? AND channel = ? AND thread = ?`, m.Peer, m.Channel, m.Thread); err != nil {
			return nil, err
		}
		return tx.Exec(`INSERT INTO chat_mutes_there (peer, channel, thread, address, ends_at, created_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (peer, channel, thread) DO UPDATE SET ends_at = excluded.ends_at, address = excluded.address`,
			m.Peer, m.Channel, m.Thread, m.Address, nullableDBTime(m.Until), dbTime(time.Now()))
	})
	return err
}

// EndChatMuteThere takes a mute off, and reports whether there was one.
func EndChatMuteThere(m ChatMuteThere) (bool, error) {
	return changeChatMutes(func(tx *sql.Tx) (sql.Result, error) {
		return tx.Exec(`DELETE FROM chat_mutes_there WHERE peer = ? AND channel = ? AND thread = ?`, m.Peer, m.Channel, m.Thread)
	})
}
