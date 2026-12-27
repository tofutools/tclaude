package db

import (
	"database/sql"
	"errors"
	"time"
)

// Stored members: of private and direct channels, and the guests that somebody
// invited to an open one. A group's own members are never stored here.

// ChatMember is a stored member of a channel.
type ChatMember struct {
	Participant string
	AddedBy     string
	AddedAt     time.Time
	// Guest was invited from outside the channel's group. Anybody else is in
	// the channel only while they are in the group.
	Guest bool
}

// ListChatMembers lists a channel's stored members, the first one first.
func ListChatMembers(channelID string) ([]ChatMember, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (m ChatMember, err error) {
		var at dbTimestamp
		err = s.Scan(&m.Participant, &m.AddedBy, &at, &m.Guest)
		m.AddedAt = at.Time()
		return m, err
	}, `SELECT participant, added_by, added_at, guest FROM chat_members WHERE channel_id = ? ORDER BY added_at, participant`, channelID)
}

// ListChatDirectMembers lists the members of every direct channel, by channel, or with a
// participant of those that they are in.
func ListChatDirectMembers(participant string) (map[string][]ChatMember, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	out := map[string][]ChatMember{}
	_, err = queryRows(d, func(s rowScanner) (m ChatMember, err error) {
		var channel string
		var at dbTimestamp
		if err = s.Scan(&channel, &m.Participant, &m.AddedBy, &at, &m.Guest); err == nil {
			m.AddedAt = at.Time()
			out[channel] = append(out[channel], m)
		}
		return m, err
	}, `SELECT m.channel_id, m.participant, m.added_by, m.added_at, m.guest FROM chat_channels c CROSS JOIN chat_members m ON m.channel_id = c.id
		WHERE c.kind = 'direct' AND (?1 = '' OR c.id IN (SELECT channel_id FROM chat_members WHERE participant = ?1))
		ORDER BY m.channel_id, m.added_at, m.participant`, participant)
	return out, err
}

// GetChatMember returns a stored member of the channel, or nil if participant is
// none.
func GetChatMember(channelID, participant string) (*ChatMember, error) {
	members, err := ListChatMembers(channelID)
	for _, m := range members {
		if m.Participant == participant {
			return &m, err
		}
	}
	return nil, err
}

// chatStewardSeat is the agent that has the Steward's seat.
const chatStewardSeat = `(SELECT agent_id FROM steward_roster WHERE seat = 'active')`

// ChatStewardIn returns the agent that is in the channel as the Steward, "" for none.
func ChatStewardIn(channelID string) (agentID string, err error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	err = d.QueryRow(`SELECT COALESCE(`+chatStewardSeat+`, '') FROM chat_members WHERE channel_id = ? AND participant = ?`, channelID, ChatSteward).Scan(&agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return agentID, err
}

// SetChatMember adds a stored member to a channel, which settles an invitation, or removes
// one, who is no admin either then. It reports whether that changed anything. guest is
// ChatMember.Guest.
func SetChatMember(channelID, participant, by string, member, guest bool) (changed bool, err error) {
	if err := chatHere(participant, by); err != nil {
		return false, err
	}
	if participant == "" || by == "" {
		return false, chatInvalid("whom?")
	}
	err = changeChatMembers(channelID, func(tx *sql.Tx, c *ChatChannel, now time.Time) (bool, error) {
		if !member {
			gone, err := chatRowsChanged(tx, `DELETE FROM chat_members WHERE channel_id = ? AND participant = ?`, c.ID, participant)
			if err == nil && gone {
				_, err = tx.Exec(`DELETE FROM chat_admins WHERE channel_id = ? AND participant = ?`, c.ID, participant)
			}
			return gone, err
		}
		invited, err := chatRowsChanged(tx, `DELETE FROM chat_invitations WHERE channel_id = ? AND participant = ?`, c.ID, participant)
		if err != nil {
			return false, err
		}
		added, err := addChatMemberTx(tx, c.ID, participant, by, guest, now)
		return added || invited, err
	}, &changed)
	return changed, err
}

const chatDirectOf = ` WHERE c.kind = 'direct' AND EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = ?)
	AND EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = ?)`

// ChatDirectChannel returns the channel between two participants. With create
// it is made when there is none; else that is ErrChatChannelNotFound.
func ChatDirectChannel(from, to string, create bool) (*ChatChannel, error) {
	if from == "" || to == "" || from == to {
		return nil, chatInvalid("a direct message is between two")
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	c, err := findChatDirect(d, from, to)
	if !create || !errors.Is(err, ErrChatChannelNotFound) {
		return c, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		c, err = chatDirectChannelTx(tx, now, from, to)
		return err
	})
	return c, err
}

func findChatDirect(q taskTx, from, to string) (*ChatChannel, error) {
	c, err := scanChatChannel(q.QueryRow(chatChannelSelect+chatDirectOf, from, to))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChatChannelNotFound
	}
	return c, err
}

// chatDirectChannelTx returns the channel between two, made if there is none.
func chatDirectChannelTx(tx *sql.Tx, now time.Time, from, to string) (*ChatChannel, error) {
	if err := chatHere(from, to); err != nil {
		return nil, err
	}
	if c, err := findChatDirect(tx, from, to); !errors.Is(err, ErrChatChannelNotFound) {
		return c, err
	}
	id := newChatID("ch_")
	if _, err := tx.Exec(`INSERT INTO chat_channels (id, kind, private, created_by, created_at) VALUES (?, 'direct', 1, ?, ?)`,
		id, from, dbTime(now)); err != nil {
		return nil, err
	}
	for _, who := range []string{from, to} {
		if _, err := tx.Exec(`INSERT INTO chat_members (channel_id, participant, added_by, added_at) VALUES (?, ?, ?, ?)`,
			id, who, from, dbTime(now)); err != nil {
			return nil, err
		}
	}
	return getChatChannel(tx, `c.id = ?`, id)
}

// ListChatChannelsOf lists the direct channels of the participant that have a
// post in them, or with direct false the channels that it is a guest in, also as the Steward.
func ListChatChannelsOf(participant string, direct bool) ([]*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatChannel, chatChannelSelect+` WHERE c.id IN (SELECT channel_id FROM chat_members WHERE guest = 1 AND participant = 'steward' AND ?1 = `+chatStewardSeat+`
			OR participant = ?1 AND (c.kind = 'direct' OR guest = 1))
		AND (c.kind = 'direct') = ?2 AND (c.kind <> 'direct' OR c.last_seq > 0) ORDER BY c.created_at, c.id`, participant, direct)
}

// ListChatDirectChannels lists every direct channel with a post in it, the one
// with the newest post first.
func ListChatDirectChannels() ([]*ChatChannel, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatChannel, chatChannelSelect+` WHERE c.kind = 'direct' AND c.last_seq > 0
		ORDER BY (SELECT p.n FROM chat_posts p WHERE p.channel_id = c.id AND p.seq = c.last_seq) DESC, c.id`)
}

// ChatHasPostBy reports whether the author has posted in the channel, also
// when the post is deleted by now.
func ChatHasPostBy(channelID, author string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var has bool
	err = d.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_posts WHERE channel_id = ? AND author = ?)`, channelID, author).Scan(&has)
	return has, err
}
