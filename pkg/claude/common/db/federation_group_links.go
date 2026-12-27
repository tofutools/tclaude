package db

import (
	"database/sql"
	"errors"
	"time"
)

type FederationGroupLink struct {
	ID              string
	LocalGroupID    int64
	Peer            string
	RemoteGroupID   string
	RemoteGroupName string
	Direction       string
	Mode            string
	LocalState      string
	RemoteState     string
	ProposalID      string
	ItemID          string
	RemoteStateAt   time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// MembersHidden turns off this node's half of the member visibility the
	// link gives (see linkDerivedStatusRead and the peer grant resolver in
	// agentd): on an outbound link, our members no longer see the linked
	// group's members; on an inbound one, we no longer share our group's
	// member status with the linking peer. Node-local: each node decides its
	// own half, so the flag never rides the signed proposal.
	MembersHidden bool
	// MessagingOff turns off this node's half of messaging over the link: on
	// an outbound link our members can no longer send over it, on an inbound
	// one we no longer accept mail over it. Node-local, like MembersHidden.
	MessagingOff bool
	// ChannelsOff has this node's half of the link carry messages only: on an outbound link our
	// members don't use the open chat channels of the linked group, on an inbound one we don't
	// open ours. Node-local, like MembersHidden.
	ChannelsOff bool
	// ChannelsTold: the operator was told that the link opens channels, or read it where they made,
	// accepted or changed it. Until then it opens none, whatever ChannelsOff says.
	ChannelsTold bool
}

func ListFederationGroupLinks(groupID int64) ([]FederationGroupLink, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT id,local_group_id,peer,remote_group_id,remote_group_name,direction,mode,local_state,remote_state,proposal_id,item_id,remote_state_at,created_at,updated_at,members_hidden,messaging_off,channels_off,channels_told FROM federation_group_links WHERE (?=0 OR local_group_id=?) AND local_state!='deleted' ORDER BY created_at,id`, groupID, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FederationGroupLink{}
	for rows.Next() {
		var l FederationGroupLink
		var r, c, u dbTimestamp
		if err = rows.Scan(&l.ID, &l.LocalGroupID, &l.Peer, &l.RemoteGroupID, &l.RemoteGroupName, &l.Direction, &l.Mode, &l.LocalState, &l.RemoteState, &l.ProposalID, &l.ItemID, &r, &c, &u, &l.MembersHidden, &l.MessagingOff, &l.ChannelsOff, &l.ChannelsTold); err != nil {
			return nil, err
		}
		l.RemoteStateAt, l.CreatedAt, l.UpdatedAt = r.Time(), c.Time(), u.Time()
		out = append(out, l)
	}
	return out, rows.Err()
}
func GetFederationGroupLink(id string) (*FederationGroupLink, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var gid int64
	err = d.QueryRow(`SELECT local_group_id FROM federation_group_links WHERE id=? AND local_state!='deleted'`, id).Scan(&gid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ls, err := ListFederationGroupLinks(gid)
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		if l.ID == id {
			return &l, nil
		}
	}
	return nil, nil
}

// LinkStateDeleted marks a link the operator deleted, or the peer revoked.
// The row stays as a hidden tombstone: listings and lookups skip it, and an
// old acceptance or retry can never make it active again.
const LinkStateDeleted = "deleted"

// DeleteFederationGroupLink hides the link and returns its previous local
// state ("" when no visible link has this id). The peer only needs telling
// (e, the revoke intent, queued atomically) when the link was still live
// here: one already revoked was already told, or told us.
func DeleteFederationGroupLink(id string, e *FederationProposalEvent) (string, error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	tx, err := d.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var prev string
	err = tx.QueryRow(`SELECT local_state FROM federation_group_links WHERE id=? AND local_state!='deleted'`, id).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.Exec(`UPDATE federation_group_links SET local_state='deleted',updated_at=? WHERE id=?`, dbTime(time.Now()), id); err != nil {
		return "", err
	}
	if e != nil && prev != "revoked" {
		if err = insertProposalEvent(tx, *e); err != nil {
			return "", err
		}
	}
	return prev, tx.Commit()
}

// RecordFederationGroupLinkRevoked applies the peer's revoke of its half:
// the edge is gone on both nodes, so it is deleted here as well. It returns
// the previous local state, "" when no visible link matched.
func RecordFederationGroupLinkRevoked(id, peer string) (string, error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	var prev string
	err = d.QueryRow(`SELECT local_state FROM federation_group_links WHERE id=? AND peer=? AND local_state!='deleted'`, id, peer).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, err = d.Exec(`UPDATE federation_group_links SET local_state='deleted',remote_state='revoked',remote_state_at=?,updated_at=? WHERE id=? AND peer=?`, dbTime(time.Now()), dbTime(time.Now()), id, peer)
	return prev, err
}

// SetFederationGroupLinkFlags changes this node's half of a link's member
// visibility, messaging and chat channels; a nil flag is left as it is. It reports false
// when no visible link has this id.
func SetFederationGroupLinkFlags(id string, membersHidden, messagingOff, channelsOff *bool) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE federation_group_links SET members_hidden=COALESCE(?,members_hidden),messaging_off=COALESCE(?,messaging_off),channels_off=COALESCE(?,channels_off),updated_at=? WHERE id=? AND local_state!='deleted'`,
		membersHidden, messagingOff, channelsOff, dbTime(time.Now()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// TellOfLinkChannels stores the message that these links open chat channels, and with it that the
// operator was told, all or nothing. It stores neither and says false when they knew of one of
// them already, as the text is about all. Without a message they read it elsewhere, and the marks
// alone are stored.
func TellOfLinkChannels(ids []string, m *HumanMessage) (told bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		res, err := tx.Exec(`UPDATE federation_group_links SET channels_told=1 WHERE id=? AND channels_told=0 AND local_state!='deleted'`, id)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 && m != nil {
			return false, err
		}
	}
	if m != nil {
		if _, err := insertHumanMessage(tx, m); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
