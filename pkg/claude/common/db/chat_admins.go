package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Admins of a channel, invitations to one, and how many channels an agent may have made.

// chatAdminSelect lists the admins who are in the channel a.channel_id = c.id: one who is
// not has no say in it, and is an ordinary member if they come back.
const chatAdminSelect = `SELECT a.channel_id, a.participant FROM chat_admins a JOIN chat_channels c ON c.id = a.channel_id
	WHERE c.kind = 'topic' AND (
		EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = a.participant AND m.guest = 1)
		OR (EXISTS (SELECT 1 FROM agent_group_members g WHERE g.group_id = c.group_id AND g.agent_id = a.participant)
			OR EXISTS (SELECT 1 FROM agent_group_owners o WHERE o.group_id = c.group_id AND o.agent_id = a.participant))
		AND (c.private = 0 OR EXISTS (SELECT 1 FROM chat_members m WHERE m.channel_id = c.id AND m.participant = a.participant)))`

// ChatAdmins lists the admins of the channel, or with "" of every channel, by channel and
// the first one first. The operator needs to be none and never is.
func ChatAdmins(channelID string) (map[string][]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	query, args := chatAdminSelect, []any{}
	if channelID != "" {
		query, args = query+` AND a.channel_id = ?`, append(args, channelID)
	}
	out := map[string][]string{}
	_, err = queryRows(d, func(s rowScanner) (_ struct{}, err error) {
		var channel, who string
		if err = s.Scan(&channel, &who); err == nil {
			out[channel] = append(out[channel], who)
		}
		return struct{}{}, err
	}, query+` ORDER BY a.channel_id, a.added_at, a.participant`, args...)
	return out, err
}

// SetChatAdmin makes a participant an admin of the channel, or no longer one, and reports
// whether that changed anything. Only who is in the channel can become one.
func SetChatAdmin(channelID, participant, by string, admin bool) (changed bool, err error) {
	if err := chatHere(participant, by); err != nil {
		return false, err
	}
	err = changeChatMembers(channelID, func(tx *sql.Tx, c *ChatChannel, now time.Time) (bool, error) {
		if c.Kind != ChatTopic {
			return false, chatInvalid("a group's main channel has no admins")
		}
		if !admin {
			return chatRowsChanged(tx, `DELETE FROM chat_admins WHERE channel_id = ? AND participant = ?`, c.ID, participant)
		}
		added, err := chatRowsChanged(tx, `INSERT INTO chat_admins (channel_id, participant, added_by, added_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			c.ID, participant, by, dbTime(now))
		if err != nil {
			return false, err
		}
		var in bool
		if err := tx.QueryRow(`SELECT EXISTS(`+chatAdminSelect+` AND a.channel_id = ? AND a.participant = ?)`, c.ID, participant).Scan(&in); err != nil {
			return false, err
		}
		if !in {
			return false, chatInvalid("only somebody in the channel can be its admin, and not as the Steward alone; add them first")
		}
		return added, nil
	}, &changed)
	return changed && err == nil, err
}

// ChatInvitation asks an agent into a channel. Whether it still holds is a question of who
// made it and of the channel (agentd's chatInvitationHolds).
type ChatInvitation struct {
	ChannelID   string
	Participant string
	InvitedBy   string
	InvitedAt   time.Time
	// Guest was invited from outside the channel's group.
	Guest bool
	// Posts are the ids of those that named the agent, with spaces between.
	Posts string
}

// ListChatInvitations lists the invitations to a channel, or of a participant; "" is any.
func ListChatInvitations(channelID, participant string) ([]ChatInvitation, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (i ChatInvitation, err error) {
		var at dbTimestamp
		err = s.Scan(&i.ChannelID, &i.Participant, &i.InvitedBy, &at, &i.Guest, &i.Posts)
		i.InvitedAt = at.Time()
		return i, err
	}, `SELECT channel_id, participant, invited_by, invited_at, guest, posts FROM chat_invitations
		WHERE (?1 = '' OR channel_id = ?1) AND (?2 = '' OR participant = ?2) ORDER BY invited_at, channel_id, participant`, channelID, participant)
}

// AddChatInvitation stores an invitation, in the place of an earlier one.
func AddChatInvitation(in ChatInvitation) error {
	if err := chatHere(in.Participant, in.InvitedBy); err != nil {
		return err
	}
	var changed bool
	return changeChatMembers(in.ChannelID, func(tx *sql.Tx, c *ChatChannel, now time.Time) (bool, error) {
		return chatRowsChanged(tx, `INSERT OR REPLACE INTO chat_invitations (channel_id, participant, invited_by, invited_at, guest, posts) VALUES (?, ?, ?, ?, ?, ?)`,
			c.ID, in.Participant, in.InvitedBy, dbTime(now), in.Guest, in.Posts)
	}, &changed)
}

// AddChatInvitationPost adds a post that named the agent to its invitation.
func AddChatInvitationPost(channelID, participant, postID string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE chat_invitations SET posts = trim(posts || ' ' || ?1) WHERE channel_id = ?2 AND participant = ?3 AND instr(posts, ?1) = 0`, postID, channelID, participant)
	return err
}

// ErrChatNotInvited: the invitation is gone, taken back meanwhile.
var ErrChatNotInvited = errors.New("there is no such invitation any more")

// AcceptChatInvitation puts who is invited into the channel, and settles the invitation.
func AcceptChatInvitation(in ChatInvitation) (changed bool, err error) {
	err = changeChatMembers(in.ChannelID, func(tx *sql.Tx, c *ChatChannel, now time.Time) (bool, error) {
		if is, err := chatRowsChanged(tx, `DELETE FROM chat_invitations WHERE channel_id = ? AND participant = ? AND invited_by = ?`, c.ID, in.Participant, in.InvitedBy); err != nil {
			return false, err
		} else if !is {
			return false, ErrChatNotInvited
		}
		_, err := addChatMemberTx(tx, c.ID, in.Participant, in.InvitedBy, in.Guest, now)
		return true, err
	}, &changed)
	return changed && err == nil, err
}

// addChatMemberTx stores a member and reports whether that changed anything.
func addChatMemberTx(tx *sql.Tx, channelID, participant, by string, guest bool, now time.Time) (bool, error) {
	return chatRowsChanged(tx, `INSERT INTO chat_members (channel_id, participant, added_by, added_at, guest) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT DO UPDATE SET added_by = excluded.added_by, added_at = excluded.added_at, guest = excluded.guest
		WHERE guest <> excluded.guest`, channelID, participant, by, dbTime(now), guest)
}

// RemoveChatInvitation takes an invitation away and reports whether there was one.
func RemoveChatInvitation(channelID, participant string) (changed bool, err error) {
	err = withChatTx(func(tx *sql.Tx, _ time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, channelID)
		if err != nil {
			return err
		}
		if changed, err = chatRowsChanged(tx, `DELETE FROM chat_invitations WHERE channel_id = ? AND participant = ?`, c.ID, participant); err != nil || !changed {
			return err
		}
		return chatMembersChangedTx(tx, c.ID)
	})
	return changed, err
}

// changeChatMembers runs a change of who is in a channel that can be written in.
func changeChatMembers(channelID string, change func(tx *sql.Tx, c *ChatChannel, now time.Time) (bool, error), changed *bool) error {
	return withChatTx(func(tx *sql.Tx, now time.Time) error {
		c, err := getChatChannel(tx, `c.id = ?`, channelID)
		if err != nil {
			return err
		}
		if c.Kind == ChatDirect {
			return chatInvalid("a direct message stays between those it was started with")
		}
		if c.ReadOnly() {
			return ErrChatReadOnly
		}
		if *changed, err = change(tx, c, now); err != nil || !*changed {
			return err
		}
		return chatMembersChangedTx(tx, c.ID)
	})
}

func chatRowsChanged(tx *sql.Tx, query string, args ...any) (bool, error) {
	res, err := tx.Exec(query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// chatMembersChangedTx notes that somebody came, went or changed standing in the channel.
// Migration 371 does the same in triggers for the group's members and owners.
func chatMembersChangedTx(tx *sql.Tx, channelID string) error {
	_, err := tx.Exec(`UPDATE chat_channels SET version = version + 1, members_version = members_version + 1 WHERE id = ?`, channelID)
	return err
}

// ChatOwnLimitError refuses a channel to an agent that has made as many as it may.
type ChatOwnLimitError struct {
	Limit int
	// Channels are the active ones that it made.
	Channels []*ChatChannel
}

func (e *ChatOwnLimitError) Error() string {
	if e.Limit == 0 {
		return "making a channel takes a grant of chat.channels.create here"
	}
	return fmt.Sprintf("you may have made %d active channels, and have %d", e.Limit, len(e.Channels))
}

// chatOwnLimitTx refuses one more active channel of the maker, in whatever group or none; nil is
// no limit.
func chatOwnLimitTx(tx *sql.Tx, maker string, limit *int) error {
	if limit == nil {
		return nil
	}
	made, err := queryRows(tx, scanChatChannel, chatChannelSelect+` WHERE c.created_by = ? AND c.kind = 'topic' AND c.archived_at IS NULL
		AND (c.ungrouped = 1 OR g.id IS NOT NULL AND g.archived_at IS NULL) ORDER BY c.created_at, c.id`, maker)
	if err != nil {
		return err
	}
	if len(made) < *limit {
		return nil
	}
	return &ChatOwnLimitError{Limit: *limit, Channels: made}
}

// ChatHasName reports whether the participant is stored in the channel in any way: in it,
// invited to it or an admin, also when the agent is deleted by now.
func ChatHasName(channelID, participant string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	parts := []string{}
	for _, table := range []string{"chat_members", "chat_invitations", "chat_admins"} {
		parts = append(parts, `SELECT 1 FROM `+table+` WHERE channel_id = ?1 AND participant = ?2`)
	}
	var is bool
	err = d.QueryRow(`SELECT EXISTS(`+strings.Join(parts, ` UNION ALL `)+`)`, channelID, participant).Scan(&is)
	return is, err
}
