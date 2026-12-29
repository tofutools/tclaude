package db

import (
	"database/sql"
	"database/sql/driver"
	"time"
)

// What the operator muted: a channel, a thread, or a group with all its channels and
// subgroups. In what is muted only a post that names or asks the operator themselves is
// new (chatUnreadRows), and in what is muted until a time nothing is: that comes back by itself.
// EndChatMutes ends those whose time is up, so a row that is there holds, and what came
// meanwhile is new again after it (chat_mutes_over.go).

// ChatMute is one of them.
type ChatMute struct {
	id int64
	// ChannelID, with RootID for a thread in it, or GroupID says what is muted.
	ChannelID string
	RootID    string
	GroupID   int64
	// GroupName is the group's, in what is read.
	GroupName string
	// Until is zero when it holds until it is taken off.
	Until time.Time
	Since time.Time
}

// longer reports whether m lasts longer than other.
func (m ChatMute) longer(other ChatMute) bool {
	return !other.Until.IsZero() && (m.Until.IsZero() || m.Until.After(other.Until))
}

const (
	// chatMutedGroups are the groups that are muted for ?1, with their subgroups, and beside
	// them the channels that are muted themselves; later: until a time. A group can be there twice.
	// It is short, and so is what reads it: SQLite copies both for each use of chatUnreadRows' parts,
	// and allows only so many.
	chatMutedGroups = `muted_groups(id, channel, later) AS (
		SELECT group_id, channel_id, ends_at IS NOT NULL FROM chat_mutes WHERE root_id = '' AND ?1 = '` + ChatOperator + `'
		UNION SELECT g.id, NULL, m.later FROM muted_groups m JOIN agent_groups g ON g.parent_id = m.id)`
	// chatMuteOf is NULL when the channel c is not muted for ?1, by itself or with its group. Else it
	// is 1 when that is until a time, and 0 when anything mutes it for good.
	chatMuteOf = `(SELECT MIN(y.later) FROM muted_groups y WHERE y.channel = c.id OR y.id = c.group_id)`
	// chatThreadIsMuted: the thread of the post p is muted for ?1.
	chatThreadIsMuted = `(?1 = '` + ChatOperator + `' AND EXISTS (SELECT 1 FROM chat_mutes q WHERE q.channel_id = p.channel_id AND q.root_id = COALESCE(p.root_id, p.id)))`
)

const chatMuteSelect = `SELECT q.id, COALESCE(q.channel_id, ''), q.root_id, COALESCE(q.group_id, 0), COALESCE(g.name, ''), q.ends_at, q.created_at
	FROM chat_mutes q LEFT JOIN agent_groups g ON g.id = q.group_id`

func scanChatMute(s rowScanner) (m ChatMute, err error) {
	var until, since dbTimestamp
	err = s.Scan(&m.id, &m.ChannelID, &m.RootID, &m.GroupID, &m.GroupName, &until, &since)
	m.Until, m.Since = until.Time(), since.Time()
	return m, err
}

// ListChatMutes returns what is muted, the oldest first.
func ListChatMutes() ([]ChatMute, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatMute, chatMuteSelect+` ORDER BY q.created_at, q.id`)
}

// ChatMutedChannels returns, by channel, the mute that covers it whole: its own or that of a
// group above it, the one that lasts longest.
func ChatMutedChannels() (map[string]ChatMute, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	mutes, err := queryRows(d, scanChatMute, chatMuteSelect)
	if err != nil || len(mutes) == 0 {
		return nil, err
	}
	byID := map[int64]ChatMute{}
	for _, m := range mutes {
		byID[m.id] = m
	}
	type cover struct {
		channel string
		mute    int64
	}
	covers, err := queryRows(d, func(s rowScanner) (c cover, err error) { return c, s.Scan(&c.channel, &c.mute) }, `
		WITH RECURSIVE covers(mute, group_id) AS (
			SELECT id, group_id FROM chat_mutes WHERE group_id IS NOT NULL
			UNION SELECT v.mute, g.id FROM covers v JOIN agent_groups g ON g.parent_id = v.group_id)
		SELECT channel_id, id FROM chat_mutes WHERE channel_id IS NOT NULL AND root_id = ''
		UNION ALL SELECT c.id, v.mute FROM covers v JOIN chat_channels c ON c.group_id = v.group_id`)
	out := map[string]ChatMute{}
	for _, c := range covers {
		m, there := byID[c.mute]
		if old, ok := out[c.channel]; there && (!ok || m.longer(old)) {
			out[c.channel] = m
		}
	}
	return out, err
}

// chatThreadIsLater: the thread root in the channel is muted for ?1 until a time. Its own mute says
// so, and without one that of the channel, whole.
func chatThreadIsLater(channel, root, whole string) string {
	return `(?1 = '` + ChatOperator + `' AND COALESCE((SELECT q.ends_at IS NOT NULL FROM chat_mutes q WHERE q.channel_id = ` + channel + ` AND q.root_id = ` + root + `), ` + whole + `))`
}

// ChatLater says until when the threads are muted that come back by themselves.
type ChatLater struct {
	threads  map[string]ChatMute
	channels map[string]ChatMute
}

// ReadChatLater reads the operator's mutes for it.
func ReadChatLater() (l ChatLater, err error) {
	all, err := ListChatMutes()
	if err != nil {
		return l, err
	}
	l.threads = map[string]ChatMute{}
	for _, m := range all {
		if m.RootID != "" {
			l.threads[m.RootID] = m
		}
	}
	l.channels, err = ChatMutedChannels()
	return l, err
}

// Until is when the thread comes back, zero for one that is not muted or that is for good. It is
// chatThreadIsLater's rule.
func (l ChatLater) Until(channel, root string) time.Time {
	whole, muted := l.channels[channel]
	own, has := l.threads[root]
	switch {
	case !has && !muted:
		return time.Time{}
	case !has:
		return whole.Until
	case own.Until.IsZero():
		return time.Time{}
	case muted && whole.Until.After(own.Until):
		return whole.Until
	}
	return own.Until
}

// Thread is the thread's own mute, nil without one.
func (l ChatLater) Thread(root string) *ChatMute {
	if m, ok := l.threads[root]; ok {
		return &m
	}
	return nil
}

// ChatPostMuted reports whether the operator muted the post's thread, channel or group, or had when
// it came: then the message that this is back counts it.
func ChatPostMuted(p *ChatPost, came time.Time) (muted bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`WITH RECURSIVE `+chatMutedGroups+`, above(id) AS (
			SELECT group_id FROM chat_channels WHERE id = ?2 UNION SELECT g.parent_id FROM above a JOIN agent_groups g ON g.id = a.id)
		SELECT `+chatMuteOf+` IS NOT NULL OR EXISTS (SELECT 1 FROM chat_mutes q WHERE q.channel_id = c.id AND q.root_id = ?3)
			OR EXISTS (SELECT 1 FROM chat_mutes_over o WHERE o.ended_at > ?4 AND (o.channel_id = c.id AND o.root_id IN ('', ?3) OR o.group_id IN (SELECT id FROM above)))
		FROM chat_channels c WHERE c.id = ?2`,
		ChatOperator, p.ChannelID, p.Thread(), dbTime(came)).Scan(&muted)
	return muted, err
}

// SetChatMute mutes something for the operator, or changes until when.
func SetChatMute(m ChatMute) error {
	_, err := changeChatMutes(func(tx *sql.Tx) (sql.Result, error) {
		if m.GroupID == 0 {
			if _, err := getChatChannel(tx, `c.id = ?`, m.ChannelID); err != nil {
				return nil, err
			}
		}
		target := `channel_id, root_id`
		if m.GroupID != 0 {
			target = `group_id`
		}
		if _, err := tx.Exec(`DELETE FROM chat_mutes_over WHERE group_id = NULLIF(?1, 0) OR channel_id = NULLIF(?2, '') AND root_id = ?3`, m.GroupID, m.ChannelID, m.RootID); err != nil {
			return nil, err
		}
		return tx.Exec(`INSERT INTO chat_mutes (channel_id, root_id, group_id, ends_at, created_at) VALUES (NULLIF(?, ''), ?, NULLIF(?, 0), ?, ?)
			ON CONFLICT (`+target+`) DO UPDATE SET ends_at = excluded.ends_at`, m.ChannelID, m.RootID, m.GroupID, nullableDBTime(m.Until), dbTime(time.Now()))
	})
	return err
}

// EndChatMute takes a mute off, and reports whether there was one.
func EndChatMute(m ChatMute) (bool, error) {
	return changeChatMutes(func(tx *sql.Tx) (sql.Result, error) {
		if m.GroupID != 0 {
			return tx.Exec(`DELETE FROM chat_mutes WHERE group_id = ?`, m.GroupID)
		}
		return tx.Exec(`DELETE FROM chat_mutes WHERE channel_id = ? AND root_id = ?`, m.ChannelID, m.RootID)
	})
}

// EndChatMutes ends those whose time is up at now, also on linked machines.
func EndChatMutes(now time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	var some bool
	if err := d.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_mutes WHERE ends_at <= ?1) OR EXISTS (SELECT 1 FROM chat_mutes_there WHERE ends_at <= ?1)`, dbTime(now)).Scan(&some); err != nil || !some {
		return err
	}
	_, err = changeChatMutes(func(tx *sql.Tx) (sql.Result, error) {
		n, err := moveChatMutesOverTx(tx, now)
		return driver.RowsAffected(n), err
	})
	return err
}

// changeChatMutes counts as a read mark that the operator set: the numbers change.
func changeChatMutes(fn func(tx *sql.Tx) (sql.Result, error)) (changed bool, err error) {
	err = withChatReadTx(func(tx *sql.Tx, _ time.Time) error {
		res, err := fn(tx)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		changed = n > 0
		return err
	})
	if err != nil || !changed {
		return false, err
	}
	chatReadChanges.Add(1)
	chatChanged()
	return true, nil
}
