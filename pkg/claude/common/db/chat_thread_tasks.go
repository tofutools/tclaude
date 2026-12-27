package db

import (
	"database/sql"
	"encoding/json"
	"time"
)

// Board tasks of a thread (docs/chat.md "Tasks of a thread"). They belong to its first post.

const (
	// ChatThreadTasksMax is how many tasks a thread can have.
	ChatThreadTasksMax = 20

	GroupTaskEventThreadLinked   = "thread_linked"
	GroupTaskEventThreadUnlinked = "thread_unlinked"
)

// SetChatThreadTask gives the thread that a post is in the task, or takes it off. It changes
// neither the thread's state nor whom it waits for, and reports whether anything changed.
func SetChatThreadTask(postID, taskID, by string, on bool) (changed bool, err error) {
	if err := chatHere(by); err != nil {
		return false, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, postID)
		if err != nil {
			return err
		}
		root := p.Thread()
		// Everybody who reads the board reads its history: which thread is not in it.
		kind, detail := GroupTaskEventThreadLinked, "linked to a chat thread"
		var res sql.Result
		if on {
			var has int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_thread_tasks WHERE root_id = ? AND task_id <> ?`, root, taskID).Scan(&has); err != nil {
				return err
			}
			if has >= ChatThreadTasksMax {
				return chatInvalid("a thread has at most %d tasks", ChatThreadTasksMax)
			}
			res, err = tx.Exec(`INSERT OR IGNORE INTO chat_thread_tasks (root_id, task_id, added_by, added_at) VALUES (?, ?, ?, ?)`, root, taskID, by, dbTime(now))
		} else {
			kind, detail = GroupTaskEventThreadUnlinked, "taken off a chat thread"
			res, err = tx.Exec(`DELETE FROM chat_thread_tasks WHERE root_id = ? AND task_id = ?`, root, taskID)
		}
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		changed = true
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO chat_threads (root_id, channel_id, updated_by, updated_at, version) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(root_id) DO UPDATE SET version = excluded.version`, root, c.ID, by, dbTime(now), version); err != nil {
			return err
		}
		var there bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM group_tasks WHERE id = ?)`, taskID).Scan(&there); err != nil || !there {
			return err
		}
		actor := "agent:" + by
		if by == ChatOperator {
			actor = "human:operator"
		}
		return addGroupTaskEventTx(tx, taskID, actor, kind, detail, now)
	})
	return changed, err
}

// ChatThreadTasks returns the ids of the threads' tasks, in the order they were linked, by the
// id of the thread's first post.
func ChatThreadTasks(roots []string) (map[string][]string, error) {
	return chatThreadTaskPairs(`SELECT root_id, task_id FROM chat_thread_tasks WHERE root_id IN (SELECT value FROM json_each(?)) ORDER BY n`, roots)
}

// GroupTaskThreads returns the first posts of the threads that have the tasks, by task.
func GroupTaskThreads(tasks []string) (map[string][]string, error) {
	return chatThreadTaskPairs(`SELECT task_id, root_id FROM chat_thread_tasks WHERE task_id IN (SELECT value FROM json_each(?)) ORDER BY n`, tasks)
}

func chatThreadTaskPairs(query string, of []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(of) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := json.Marshal(of)
	if err != nil {
		return nil, err
	}
	pairs, err := queryRows(d, func(s rowScanner) (p [2]string, err error) { return p, s.Scan(&p[0], &p[1]) }, query, string(list))
	for _, p := range pairs {
		out[p[0]] = append(out[p[0]], p[1])
	}
	return out, err
}
