package db

import (
	"database/sql"
	"errors"
)

// PeerHumanChat is what a linked machine's operator may see of the chat that waits for this
// node's operator, beside their rights.
type PeerHumanChat struct {
	// Told: this node's operator was told that full trust opens it. Until then it opens nothing.
	Told bool
	// Off: the operator has shut it for this machine, whatever its trust and grants.
	Off bool
}

// GetPeerHumanChat returns it for a machine, not told and not off when nothing is stored.
func GetPeerHumanChat(peer string) (PeerHumanChat, error) {
	var c PeerHumanChat
	d, err := Open()
	if err != nil {
		return c, err
	}
	err = d.QueryRow(`SELECT told, off FROM federation_peer_human_chat WHERE peer = ?`, peer).Scan(&c.Told, &c.Off)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return c, err
}

// SetPeerHumanChatOff shuts it for a machine, or opens it again. Whoever sets it knows of it.
func SetPeerHumanChatOff(peer string, off bool) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO federation_peer_human_chat (peer, told, off) VALUES (?, 1, ?)
		ON CONFLICT (peer) DO UPDATE SET told = 1, off = excluded.off`, peer, off)
	return err
}

// TellOfPeerHumanChat stores the message that these machines may see it, and with it that the
// operator was told, all or nothing. It stores neither and says false when one of them has lost
// its full trust, was told of or was shut meanwhile, as the text is about all.
func TellOfPeerHumanChat(peers []string, m *HumanMessage) (told bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, peer := range peers {
		res, err := tx.Exec(`INSERT INTO federation_peer_human_chat (peer, told)
			SELECT instance_id, 1 FROM federation_peers WHERE instance_id = ? AND trust_level = ?
			ON CONFLICT (peer) DO UPDATE SET told = 1 WHERE told = 0 AND off = 0`, peer, FederationTrustUnrestricted)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return false, err
		}
	}
	if _, err := insertHumanMessage(tx, m); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
