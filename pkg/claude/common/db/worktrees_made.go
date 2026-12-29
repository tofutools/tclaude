package db

import "time"

// WorktreeMade is a worktree that the daemon made. With an agent, only the one
// that was made for it is removed without a further question; an agent works in
// others too.
type WorktreeMade struct {
	Path, Repo, Branch string
	// Inode is the folder's: another worktree can come to the same path.
	Inode uint64
	// MadeBy is the agent that asked for it, empty for the operator.
	MadeBy string
	// AgentID is the agent it was made for, empty until that one is enrolled.
	AgentID string
	MadeAt  time.Time
}

// RecordWorktreeMade records one that was just made, in place of what was at its
// path before.
func RecordWorktreeMade(m WorktreeMade) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT OR REPLACE INTO worktrees_made (path, repo, branch, inode, made_by, agent_id, made_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, m.Path, m.Repo, m.Branch, int64(m.Inode), m.MadeBy, m.AgentID, m.MadeAt.Unix())
	return err
}

// BindWorktreeMade says for which agent the worktree at path was made: the first
// that whoever had it made starts there. It reports whether it is this one.
func BindWorktreeMade(path string, inode uint64, madeBy, agentID string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE worktrees_made SET agent_id = ?
		WHERE path = ? AND inode = ? AND made_by = ? AND agent_id = ''`, agentID, path, int64(inode), madeBy)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// WorktreeMadeAt is the record of the worktree at path, nil without one.
func WorktreeMadeAt(path string) (*WorktreeMade, error) {
	made, err := worktreesMade(`WHERE path = ?`, path)
	if err != nil || len(made) == 0 {
		return nil, err
	}
	return &made[0], nil
}

// WorktreesMadeFor are those made for the agent, the newest first.
func WorktreesMadeFor(agentID string) ([]WorktreeMade, error) {
	if agentID == "" {
		return nil, nil
	}
	return worktreesMade(`WHERE agent_id = ? ORDER BY made_at DESC, path`, agentID)
}

// WorktreesMade are all of them.
func WorktreesMade() ([]WorktreeMade, error) { return worktreesMade(`ORDER BY path`) }

// ForgetWorktreeMade drops the record of one that is gone. The inode keeps a
// new one at the same path.
func ForgetWorktreeMade(path string, inode uint64) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM worktrees_made WHERE path = ? AND inode = ?`, path, int64(inode))
	return err
}

func worktreesMade(where string, args ...any) (made []WorktreeMade, err error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT path, repo, branch, inode, made_by, agent_id, made_at FROM worktrees_made `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m WorktreeMade
		var inode, at int64
		if err := rows.Scan(&m.Path, &m.Repo, &m.Branch, &inode, &m.MadeBy, &m.AgentID, &at); err != nil {
			return nil, err
		}
		m.Inode, m.MadeAt = uint64(inode), time.Unix(at, 0)
		made = append(made, m)
	}
	return made, rows.Err()
}
