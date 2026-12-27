package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// The posts by which an agent was started: the post is its task. It is written, with the
// agent's id, before the start, and what came of the start is written afterwards. Nothing
// is taken back: a thread whose agent could not be started stays, and says so.

// ChatSourceStart is the ChatPost.Source of the entry that a start failed.
const ChatSourceStart = "spawn"

// How the start of an agent went.
const (
	ChatStarting     = "starting"
	ChatStartRunning = "running"
	ChatStartFailed  = "failed"
)

// ChatStart says for whom a post is a task.
type ChatStart struct {
	PostID string
	RootID string
	Agent  string
	// Name is what the agent was called at its start.
	Name  string
	State string
	// Why is the reason of a failed start.
	Why string
	By  string
	At  time.Time
}

const chatStartSelect = `SELECT s.post_id, s.root_id, s.agent_id, s.name, s.state, s.why, s.started_by, s.created_at FROM chat_starts s`

// chatStartOpenSQL is, for the thread t, its newest start that has not led to a running agent, as
// chatStartOpen reads it.
const chatStartOpenSQL = `COALESCE((SELECT json_object('Agent', s.agent_id, 'Name', s.name, 'State', s.state, 'Why', s.why)
	FROM chat_starts s WHERE s.root_id = t.root_id AND s.state <> 'running' ORDER BY s.created_at DESC LIMIT 1), '')`

func chatStartOpen(stored string) (s *ChatStart, err error) {
	if stored != "" {
		err = json.Unmarshal([]byte(stored), &s)
	}
	return s, err
}

func scanChatStart(s rowScanner) (*ChatStart, error) {
	var out ChatStart
	var at dbTimestamp
	err := s.Scan(&out.PostID, &out.RootID, &out.Agent, &out.Name, &out.State, &out.Why, &out.By, &at)
	out.At = at.Time()
	return &out, err
}

// ChatStartsOf returns the starts that belong to the posts, by post.
func ChatStartsOf(posts []*ChatPost) (map[string]*ChatStart, error) {
	ids := make([]string, len(posts))
	for i, p := range posts {
		ids[i] = p.ID
	}
	starts, err := listChatStarts(ids)
	out := map[string]*ChatStart{}
	for _, s := range starts {
		out[s.PostID] = s
	}
	return out, err
}

func listChatStarts(ids []string) ([]*ChatStart, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatStart, chatStartSelect+` WHERE s.post_id IN (SELECT value FROM json_each(?))`, string(list))
}

// ListChatStarting lists the starts of which nobody knows yet how they went.
func ListChatStarting() ([]*ChatStart, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatStart, chatStartSelect+` WHERE s.state = 'starting' ORDER BY s.created_at`)
}

func addChatStartTx(tx *sql.Tx, p *ChatPost, in *ChatStart, now time.Time) error {
	_, err := tx.Exec(`INSERT INTO chat_starts (post_id, root_id, agent_id, name, state, started_by, created_at) VALUES (?, ?, ?, ?, 'starting', ?, ?)`,
		p.ID, p.Thread(), in.Agent, in.Name, p.Author, dbTime(now))
	return err
}

// chatStartOfTx is the start that belongs to a post, nil for none.
func chatStartOfTx(tx *sql.Tx, postID string) (*ChatStart, error) {
	s, err := scanChatStart(tx.QueryRow(chatStartSelect+` WHERE s.post_id = ?`, postID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return s, err
}

// SetChatStartRunning says that the agent of a start is there. Starts in the same thread that
// failed before are its task too now. It reports whether the start was still open.
func SetChatStartRunning(postID string) (bool, error) {
	return settleChatStart(postID, func(tx *sql.Tx, s *ChatStart, _ time.Time) (changed []string, err error) {
		if _, err := tx.Exec(`UPDATE chat_starts SET state = 'running' WHERE post_id = ?`, s.PostID); err != nil {
			return nil, err
		}
		failed, err := queryRows(tx, func(r rowScanner) (id string, err error) { return id, r.Scan(&id) },
			`SELECT post_id FROM chat_starts WHERE root_id = ? AND state = 'failed'`, s.RootID)
		if err != nil {
			return nil, err
		}
		_, err = tx.Exec(`UPDATE chat_starts SET state = 'running', why = '', agent_id = ?, name = ? WHERE root_id = ? AND state = 'failed'`, s.Agent, s.Name, s.RootID)
		return failed, err
	})
}

// FailChatStart says that a start failed and why, with entry as an answer in its thread. It
// returns the entry, nil when the start was not open any more or nobody can post there now.
func FailChatStart(postID, why string, entry NewChatPost) (*ChatPost, error) {
	if err := entry.check(); err != nil {
		return nil, err
	}
	var post *ChatPost
	_, err := settleChatStart(postID, func(tx *sql.Tx, s *ChatStart, now time.Time) ([]string, error) {
		if _, err := tx.Exec(`UPDATE chat_starts SET state = 'failed', why = ? WHERE post_id = ?`, why, s.PostID); err != nil {
			return nil, err
		}
		added, _, err := addChatPostTx(tx, now, entry)
		if errors.Is(err, ErrChatReadOnly) {
			return nil, nil
		}
		post = added
		return nil, err
	})
	return post, err
}

// settleChatStart changes a start that is still open. change returns the other posts that show
// something else now.
func settleChatStart(postID string, change func(*sql.Tx, *ChatStart, time.Time) ([]string, error)) (open bool, err error) {
	err = withChatTx(func(tx *sql.Tx, now time.Time) error {
		s, err := chatStartOfTx(tx, postID)
		if err != nil || s == nil || s.State != ChatStarting {
			return err
		}
		open = true
		posts, err := change(tx, s, now)
		if err != nil {
			return err
		}
		p, err := getChatPost(tx, postID)
		if err != nil {
			return err
		}
		c, err := getChatChannel(tx, `c.id = ?`, p.ChannelID)
		if err != nil {
			return err
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		posts = append(posts, postID, s.RootID)
		slices.Sort(posts)
		for _, id := range slices.Compact(posts) {
			if _, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE id = ?`, version, id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`UPDATE chat_threads SET version = ? WHERE root_id = ?`, version, s.RootID)
		return err
	})
	return open && err == nil, err
}

// The group's setting for the thread with a new agent's task: ChatStartNone, a channel's id, or
// "" for its main channel.
const ChatStartNone = "none"

// SetAgentGroupChatStartChannel sets it. Returns rows affected (0 = no such group).
func SetAgentGroupChatStartChannel(name, channel string) (int64, error) {
	channel = strings.TrimSpace(channel)
	if channel != "" && channel != ChatStartNone && !IsChatChannelID(channel) {
		return 0, chatInvalid("no channel %q", channel)
	}
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(`UPDATE agent_groups SET chat_start_channel = ? WHERE name = ?`, channel, name)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
