package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Pull requests on threads. One belongs to the thread, not to the agent that presented it: it
// stays when that is retired, and when it is merged. How it stands is in the forge caches.

// ChatThreadPRsMax is how many a thread can have.
const ChatThreadPRsMax = 20

// ChatThreadPR is a pull request that somebody put on a thread.
type ChatThreadPR struct {
	Root string
	// Key is the same for each way to write its address.
	Key string
	URL string
	// Summary is what they say of it themselves.
	Summary string
	By      string
	AddedAt time.Time
}

// LinkChatThreadPR puts pr on the thread that the post is in. One that is there keeps its place,
// and gets the new summary of whoever put it there. changed is false when nothing is new.
func LinkChatThreadPR(postID string, pr ChatThreadPR) (changed bool, err error) {
	return changeChatThreadPRs(postID, pr.By, func(tx *sql.Tx, root string, now time.Time) (sql.Result, error) {
		var others int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_thread_prs WHERE root_id = ? AND pr_key <> ?`, root, pr.Key).Scan(&others); err != nil {
			return nil, err
		}
		if others >= ChatThreadPRsMax {
			return nil, chatInvalid("a thread has at most %d pull requests", ChatThreadPRsMax)
		}
		return tx.Exec(`INSERT INTO chat_thread_prs (root_id, pr_key, url, summary, added_by, added_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(root_id, pr_key) DO UPDATE SET summary = excluded.summary
				WHERE excluded.summary <> '' AND summary <> excluded.summary AND added_by = excluded.added_by`,
			root, pr.Key, pr.URL, pr.Summary, pr.By, dbTime(now))
	})
}

// UnlinkChatThreadPR takes it off the thread.
func UnlinkChatThreadPR(postID, key, by string) (changed bool, err error) {
	return changeChatThreadPRs(postID, by, func(tx *sql.Tx, root string, _ time.Time) (sql.Result, error) {
		return tx.Exec(`DELETE FROM chat_thread_prs WHERE root_id = ? AND pr_key = ?`, root, key)
	})
}

func changeChatThreadPRs(postID, by string, change func(tx *sql.Tx, root string, now time.Time) (sql.Result, error)) (changed bool, err error) {
	if err := chatHere(by); err != nil {
		return false, err
	}
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, postID)
		if err != nil {
			return err
		}
		res, err := change(tx, p.Thread(), now)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		changed = true
		return chatThreadLinksChangedTx(tx, c, p.Thread(), by, now)
	})
	return changed, err
}

// chatThreadLinksChangedTx has open pages read the thread's first post again, for what is linked
// to it. That is no change of its state, and is new for nobody.
func chatThreadLinksChangedTx(tx *sql.Tx, c *ChatChannel, root, by string, now time.Time) error {
	version, err := chatChangedTx(tx, c)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO chat_threads (root_id, channel_id, updated_by, updated_at, version) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(root_id) DO UPDATE SET version = excluded.version`, root, c.ID, by, dbTime(now), version)
	return err
}

// ChatThreadPRs returns those of the threads, in the order they were linked, by the id of the
// thread's first post.
func ChatThreadPRs(roots []string) (map[string][]ChatThreadPR, error) {
	out := map[string][]ChatThreadPR{}
	if len(roots) == 0 {
		return out, nil
	}
	rows, err := chatThreadPRRows(`SELECT root_id, pr_key, url, summary, added_by, added_at FROM chat_thread_prs
		WHERE root_id IN (SELECT value FROM json_each(?)) ORDER BY n`, roots)
	for _, pr := range rows {
		out[pr.Root] = append(out[pr.Root], pr)
	}
	return out, err
}

// ChatPRsOnThreads returns which of the pull requests, by key, are on any thread.
func ChatPRsOnThreads(keys []string) (map[string]bool, error) {
	rows, err := chatThreadPRRows(`SELECT root_id, pr_key, url, summary, added_by, added_at FROM chat_thread_prs
		WHERE pr_key IN (SELECT value FROM json_each(?))`, keys)
	out := map[string]bool{}
	for _, pr := range rows {
		out[pr.Key] = true
	}
	return out, err
}

// ChatThreadTaskRefURLs returns the links of all tasks that are on threads.
func ChatThreadTaskRefURLs() ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tasks, err := queryRows(d, func(s rowScanner) (t GroupTask, err error) {
		var more string
		err = s.Scan(&t.RefKind, &t.RefURL, &more)
		t.MoreRefs = decodeMoreRefs(more)
		return t, err
	}, `SELECT ref_kind, ref_url, more_refs FROM group_tasks
		WHERE (ref_url <> '' OR more_refs <> '') AND id IN (SELECT task_id FROM chat_thread_tasks)`)
	var out []string
	for _, t := range tasks {
		for _, ref := range t.Refs() {
			if ref.URL != "" {
				out = append(out, ref.URL)
			}
		}
	}
	return out, err
}

func chatThreadPRRows(query string, of []string) ([]ChatThreadPR, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := json.Marshal(of)
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (pr ChatThreadPR, err error) {
		var at dbTimestamp
		err = s.Scan(&pr.Root, &pr.Key, &pr.URL, &pr.Summary, &pr.By, &at)
		pr.AddedAt = at.Time()
		return pr, err
	}, query, string(list))
}

// OpenChatThreadsWithPRsOf returns the first posts of open threads, not proposed as done, on
// which the agent has a pull request, the last linked first.
func OpenChatThreadsWithPRsOf(agent string, limit int) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (root string, err error) { return root, s.Scan(&root) },
		`SELECT p.root_id FROM chat_thread_prs p JOIN chat_threads t ON t.root_id = p.root_id
		WHERE p.added_by = ? AND t.state = 'open' AND t.proposed_to = '' GROUP BY p.root_id ORDER BY MAX(p.n) DESC LIMIT ?`, agent, limit)
}

// LastOpenChatThreadOf returns the first post of the open thread that the agent wrote in last,
// "" when that was before since. Direct messages don't count.
func LastOpenChatThreadOf(agent string, since time.Time) (string, error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	var root string
	err = d.QueryRow(`SELECT COALESCE(p.root_id, p.id) FROM chat_posts p JOIN chat_channels c ON c.id = p.channel_id
		LEFT JOIN chat_threads t ON t.root_id = COALESCE(p.root_id, p.id)
		WHERE p.author = ? AND p.source = '' AND p.deleted_at IS NULL AND p.created_at >= ? AND c.kind <> 'direct' AND c.archived_at IS NULL
			AND COALESCE(t.state, 'open') = 'open'
		ORDER BY p.n DESC LIMIT 1`, agent, dbTime(since)).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return root, err
}

// ListAgentPRURLsSince returns the pull requests that the agent presented first since then, the
// newest first, those that are handled too.
func ListAgentPRURLsSince(agentID string, since time.Time) ([]string, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (url string, err error) { return url, s.Scan(&url) },
		`SELECT pr_url FROM agent_prs WHERE agent_id = ? AND created_at >= ? ORDER BY created_at DESC, id DESC LIMIT 20`, agentID, dbTime(since))
}
