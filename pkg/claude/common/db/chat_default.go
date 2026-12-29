package db

// ChatWasUsed reports whether the chat was ever on here: its first look at a group makes that
// group's main channel, and nothing makes one while it is off.
func ChatWasUsed() (used bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_channels)`).Scan(&used)
	return used, err
}

// ShutChatToMachines shuts the chat for every machine that is linked now: the open channels that
// existing links would open, there and here, and what waits for the operator. What is linked later opens
// as ever, and the switches at the link and the machine open these. It reports whether there was any.
func ShutChatToMachines() (any bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`UPDATE federation_group_links SET channels_off = 1 WHERE local_state = 'active'`,
		`INSERT INTO federation_peer_human_chat (peer, told, off) SELECT instance_id, 1, 1 FROM federation_peers WHERE true
			ON CONFLICT (peer) DO UPDATE SET told = 1, off = 1`,
	} {
		res, err := tx.Exec(stmt)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		any = any || n > 0
	}
	return any, tx.Commit()
}

// AnyAgents reports whether an agent was ever made here.
func AnyAgents() (any bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1 FROM agents)`).Scan(&any)
	return any, err
}
