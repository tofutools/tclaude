package db

import "sync/atomic"

// What tells the dashboard that the chat changed. The hook says only that
// something did: a reader compares versions to see what, so a change that is
// made without the hook is found by the next comparison.

var chatChangeHook atomic.Pointer[func()]

// OnChatChange sets what runs after a change of the chat is stored. It must
// not block.
func OnChatChange(fn func()) { chatChangeHook.Store(&fn) }

func chatChanged() {
	if fn := chatChangeHook.Load(); fn != nil {
		(*fn)()
	}
}

// ChatVersions returns the version of every channel, by id. Any change in a
// channel raises its version.
func ChatVersions() (map[string]int64, error) {
	return chatVersions(`SELECT id, version FROM chat_channels`)
}

// ChatOperatorVersions is ChatVersions without the direct messages between agents, which
// are never new for the operator.
func ChatOperatorVersions() (map[string]int64, error) {
	return chatVersions(`SELECT id, version FROM chat_channels WHERE (group_id IS NOT NULL OR ungrouped = 1)
		UNION ALL SELECT c.id, c.version FROM chat_members m CROSS JOIN chat_channels c ON c.id = m.channel_id WHERE m.participant = ? AND c.kind = 'direct'`, ChatOperator)
}

func chatVersions(query string, args ...any) (map[string]int64, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var version int64
		if err := rows.Scan(&id, &version); err != nil {
			return nil, err
		}
		out[id] = version
	}
	return out, rows.Err()
}

// CountChatWaiting counts the open threads that wait for the participant,
// without those in read-only channels, where nobody can answer, and for the operator
// without those that are muted until a time.
func CountChatWaiting(participant string) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	var n int
	err = d.QueryRow(`WITH RECURSIVE `+chatMutedGroups+` `+chatWaitingCount, participant).Scan(&n)
	return n, err
}

// chatWaitingCount counts the threads t that wait for ?1, as CountChatWaiting does. It needs
// chatMutedGroups before it, as chatProposalCount does.
var chatWaitingCount = chatThreadCount + `t.waits_for = ?1 AND t.waits_for <> '' AND t.state = 'open'` + chatNotLater

// chatProposalCount counts the threads t that ?1 is to confirm.
var chatProposalCount = chatThreadCount + `t.proposed_to = ?1 AND t.proposed_to <> ''` + chatNotLater

// chatNotLater leaves out what the operator muted until a time.
var chatNotLater = ` AND NOT ` + chatThreadIsLater(`t.channel_id`, `t.root_id`, `COALESCE(`+chatMuteOf+`, 0)`)

const chatThreadCount = `SELECT count(*) FROM chat_threads t JOIN chat_channels c ON c.id = t.channel_id
		LEFT JOIN agent_groups g ON g.id = c.group_id
		WHERE c.archived_at IS NULL AND g.archived_at IS NULL AND (c.kind = 'direct' OR c.ungrouped = 1 OR g.id IS NOT NULL) AND `
