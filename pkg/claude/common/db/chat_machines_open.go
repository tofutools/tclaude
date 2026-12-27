package db

import "time"

// ChatMachinesOpen reports whether links between machines may open chat channels here: the operator
// was told what they open, or there was nothing to tell.
func ChatMachinesOpen() (open bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT EXISTS (SELECT 1 FROM chat_machines_open)`).Scan(&open)
	return open, err
}

// OpenChatMachines stores the message, if there is one, and with it that the links may open
// channels: both or neither, and once. opened is false when they could already. That the message
// is deleted later changes nothing.
func OpenChatMachines(m *HumanMessage) (opened bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	tx, err := d.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`INSERT INTO chat_machines_open (id, opened_at) VALUES (1, ?) ON CONFLICT (id) DO NOTHING`, dbTime(time.Now()))
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if m != nil {
		id, err := insertHumanMessage(tx, m)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(`UPDATE chat_machines_open SET message_id = ?`, id); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
