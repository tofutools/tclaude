package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Peer agent view policies: whether this node serves peer views a trusted
// peer's agents open (agent principals). The default, with no row, is allow;
// the peer's own grants still bound every request.
const (
	FederationPeerAgentViewsAllow = "allow"
	FederationPeerAgentViewsDeny  = "deny"
)

// GetFederationPeerAgentViews returns peer's agent view policy, allow when
// none is set.
func GetFederationPeerAgentViews(peer string) (string, error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	var policy string
	err = d.QueryRow(`SELECT policy FROM federation_peer_agent_views WHERE peer=?`, peer).Scan(&policy)
	if errors.Is(err, sql.ErrNoRows) {
		return FederationPeerAgentViewsAllow, nil
	}
	if err != nil {
		return "", err
	}
	return policy, nil
}

// SetFederationPeerAgentViews stores peer's agent view policy.
func SetFederationPeerAgentViews(peer, policy string) error {
	if policy != FederationPeerAgentViewsAllow && policy != FederationPeerAgentViewsDeny {
		return fmt.Errorf("invalid agent view policy %q", policy)
	}
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if policy == FederationPeerAgentViewsAllow {
		// While they were shut out, the operator was told that the links into groups here open chat
		// channels to the machine's operator alone. They open none until it is told anew.
		if _, err := tx.Exec(`UPDATE federation_group_links SET channels_told=0 WHERE peer=?1 AND direction='in' AND channels_off=0
			AND EXISTS (SELECT 1 FROM federation_peer_agent_views WHERE peer=?1 AND policy=?2)`, peer, FederationPeerAgentViewsDeny); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT INTO federation_peer_agent_views(peer, policy, updated_at) VALUES(?,?,?)
		ON CONFLICT(peer) DO UPDATE SET policy=excluded.policy, updated_at=excluded.updated_at`, peer, policy, dbTime(time.Now())); err != nil {
		return err
	}
	return tx.Commit()
}
