package db

import (
	"database/sql"
	"time"
)

// The mutes whose time is over, one row for each thing that was muted, until the operator has seen
// that it is back. What they took off themselves is not among them.

// ChatMuteOver is one of them.
type ChatMuteOver struct {
	ID int64
	// Mute is what was muted here, There what was on a linked machine: that has a Peer then.
	Mute  ChatMute
	There ChatMuteThere
	// Since is when it was muted, Ended when that was over.
	Since, Ended time.Time
}

// chatMutesOverShown are the rows o to tell of: not a thread that is done or gone meanwhile, nor what
// is archived.
const chatMutesOverShown = ` FROM chat_mutes_over o
	LEFT JOIN chat_channels c ON c.id = o.channel_id LEFT JOIN agent_groups g ON g.id = COALESCE(o.group_id, c.group_id)
	WHERE c.archived_at IS NULL AND g.archived_at IS NULL AND (o.root_id = '' OR EXISTS (SELECT 1 FROM chat_posts p
		LEFT JOIN chat_threads t ON t.root_id = p.id WHERE p.id = o.root_id AND COALESCE(t.state, 'open') = 'open' AND (p.deleted_at IS NULL OR t.replies > 0)))`

const chatMutesOverColumns = `SELECT o.id, COALESCE(o.channel_id, ''), o.root_id, COALESCE(o.group_id, 0), COALESCE(g.name, ''),
	COALESCE(o.peer, ''), o.channel, o.thread, o.address, o.muted_at, o.ended_at`

func scanChatMuteOver(s rowScanner) (m ChatMuteOver, err error) {
	var since, ended dbTimestamp
	err = s.Scan(&m.ID, &m.Mute.ChannelID, &m.Mute.RootID, &m.Mute.GroupID, &m.Mute.GroupName,
		&m.There.Peer, &m.There.Channel, &m.There.Thread, &m.There.Address, &since, &ended)
	m.Since, m.Ended = since.Time(), ended.Time()
	return m, err
}

// ListChatMutesOver returns the newest limit of them, all for -1, and how many there are.
func ListChatMutesOver(limit int) (out []ChatMuteOver, total int, err error) {
	d, err := Open()
	if err != nil {
		return nil, 0, err
	}
	if err := d.QueryRow(`SELECT COUNT(*)` + chatMutesOverShown).Scan(&total); err != nil || total == 0 {
		return nil, 0, err
	}
	out, err = queryRows(d, scanChatMuteOver, chatMutesOverColumns+chatMutesOverShown+` ORDER BY o.ended_at DESC, o.id DESC LIMIT ?`, limit)
	return out, total, err
}

// TakeChatMutesOver returns those that nobody was told of yet, the oldest first, and notes that
// they are told.
func TakeChatMutesOver() ([]ChatMuteOver, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var some bool
	if err := d.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_mutes_over WHERE told = 0)`).Scan(&some); err != nil || !some {
		return nil, err
	}
	var out []ChatMuteOver
	err = withChatReadTx(func(tx *sql.Tx, _ time.Time) error {
		if out, err = queryRows(tx, scanChatMuteOver, chatMutesOverColumns+chatMutesOverShown+` AND o.told = 0 ORDER BY o.ended_at, o.id`); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE chat_mutes_over SET told = 1 WHERE told = 0`)
		return err
	})
	return out, err
}

// DropChatMutesOver forgets the one with that id, or with all every one up to it, and reports
// whether there was any.
func DropChatMutesOver(id int64, all bool) (bool, error) {
	return changeChatMutes(func(tx *sql.Tx) (sql.Result, error) {
		if all {
			return tx.Exec(`DELETE FROM chat_mutes_over WHERE id <= ?`, id)
		}
		return tx.Exec(`DELETE FROM chat_mutes_over WHERE id = ?`, id)
	})
}

// moveChatMutesOverTx ends the mutes whose time is up at now, and keeps that they were.
func moveChatMutesOverTx(tx *sql.Tx, now time.Time) (ended int64, err error) {
	for _, q := range [][2]string{
		{`INSERT OR REPLACE INTO chat_mutes_over (channel_id, root_id, group_id, muted_at, ended_at)
			SELECT channel_id, root_id, group_id, created_at, ends_at FROM chat_mutes WHERE ends_at <= ?`, `DELETE FROM chat_mutes WHERE ends_at <= ?`},
		{`INSERT OR REPLACE INTO chat_mutes_over (peer, channel, thread, address, muted_at, ended_at)
			SELECT peer, channel, thread, address, created_at, ends_at FROM chat_mutes_there WHERE ends_at <= ?`, `DELETE FROM chat_mutes_there WHERE ends_at <= ?`},
	} {
		if _, err := tx.Exec(q[0], dbTime(now)); err != nil {
			return 0, err
		}
		res, err := tx.Exec(q[1], dbTime(now))
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		ended += n
	}
	// What is not told of now is not later either, when a done thread is opened again.
	if ended > 0 {
		if _, err := tx.Exec(`DELETE FROM chat_mutes_over WHERE id NOT IN (SELECT o.id` + chatMutesOverShown + `)`); err != nil {
			return 0, err
		}
		// Nor what is still hidden, as something around it is muted for longer: it comes back with that.
		if _, err := tx.Exec(`WITH RECURSIVE `+chatMutedGroups+` DELETE FROM chat_mutes_over AS o WHERE told = 0 AND 1 = CASE WHEN o.peer IS NULL
			THEN (SELECT MIN(y.later) FROM muted_groups y WHERE y.channel = o.channel_id OR y.id = COALESCE(o.group_id, (SELECT group_id FROM chat_channels WHERE id = o.channel_id)))
			ELSE (SELECT MIN(q.ends_at IS NOT NULL) FROM chat_mutes_there q WHERE q.peer = o.peer AND (q.channel = '' OR q.channel = o.channel AND q.thread = '')) END`, ChatOperator); err != nil {
			return 0, err
		}
	}
	return ended, nil
}

// CameWhileMuted counts what others wrote here while m held that is new for the operator now, and
// the open questions and proposals there that wait for them. Of a channel or a group that is
// without what they are not in, left, or still have muted.
func (m ChatMuteOver) CameWhileMuted() (posts, questions int, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	of, id := `c.id = ?2`, any(m.Mute.ChannelID)
	if m.Mute.GroupID != 0 {
		of, id = `c.group_id IN (SELECT id FROM within)`, m.Mute.GroupID
	}
	inPosts, inThreads := ` AND `+chatMuteOf+` IS NULL AND NOT `+chatThreadIsMuted+` AND NOT `+chatThreadIsDone+`
			AND c.archived_at IS NULL AND NOT EXISTS (SELECT 1 FROM agent_groups g WHERE g.id = c.group_id AND g.archived_at IS NOT NULL)
			AND (c.private = 0 OR EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = ?1))
			AND NOT EXISTS (SELECT 1 FROM chat_read r WHERE r.participant = ?1 AND r.channel_id = c.id AND r.root_id IN ('', COALESCE(p.root_id, p.id)) AND r.follows = -1)
			AND p.seq > COALESCE((SELECT r.seq FROM chat_read r WHERE r.participant = ?1 AND r.channel_id = c.id AND r.root_id = ''), 0)`, ``
	if m.Mute.RootID != "" {
		// Whoever read the whole channel has not read a muted thread by that (KeepNamed).
		inPosts, inThreads = ` AND (p.root_id = ?4 OR p.id = ?4)`, ` AND t.root_id = ?4`
	}
	err = d.QueryRow(`WITH RECURSIVE `+chatMutedGroups+`, within(id) AS (SELECT ?2 UNION SELECT g.id FROM within w JOIN agent_groups g ON g.parent_id = w.id)
		SELECT (SELECT COUNT(*) FROM chat_channels c CROSS JOIN chat_posts p ON p.channel_id = c.id
			WHERE `+of+` AND p.created_at >= ?3 AND p.author <> ?1 AND p.deleted_at IS NULL AND p.source = ''
			AND p.seq > COALESCE((SELECT r.seq FROM chat_read r WHERE r.participant = ?1 AND r.channel_id = c.id AND r.root_id = COALESCE(p.root_id, p.id)), 0)`+inPosts+`),
		(SELECT COUNT(*) FROM chat_channels c CROSS JOIN chat_threads t ON t.channel_id = c.id LEFT JOIN agent_groups g ON g.id = c.group_id
			WHERE `+of+` AND c.archived_at IS NULL AND g.archived_at IS NULL AND t.state = 'open' AND (t.waits_for = ?1 OR t.proposed_to = ?1) AND ?4 = ?4`+chatNotLater+inThreads+`)`,
		ChatOperator, id, dbTime(m.Since), m.Mute.RootID).Scan(&posts, &questions)
	return posts, questions, err
}
