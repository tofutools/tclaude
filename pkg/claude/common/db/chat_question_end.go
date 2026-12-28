package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// A question can be ended without an answer: whoever asked withdraws it, and whoever is
// asked dismisses it, maybe to explain in the thread what to do instead. It then waits for nobody and takes no pick.
// Either of them can open it again.

const chatEndWhyMax = 300

// How a question ended.
const (
	ChatEndWithdrawn   = "withdrawn"
	ChatEndDismissed   = "dismissed"
	ChatEndWillExplain = "will_explain"
)

var (
	// ErrChatNotYourQuestion: neither asked nor asking.
	ErrChatNotYourQuestion = errors.New("only who asked a question and who is asked can end it or open it again")
	// ErrChatNotToExplain: somebody else is asked.
	ErrChatNotToExplain = errors.New("only the one who is asked can say that they will explain")
	// ErrChatQuestionPicked: it has its answer.
	ErrChatQuestionPicked = errors.New("the question is answered: an option is picked")
	// ErrChatQuestionEnded: somebody else was faster.
	ErrChatQuestionEnded = errors.New("the question is ended already")
)

// ChatQuestionEnd is on a question that was ended, or opened again after that, and with
// Ends alone on the post that ended one.
type ChatQuestionEnd struct {
	// Ends: the post ends a question, and so answers no other one of its thread.
	Ends bool `json:"ends,omitempty"`
	// By ended it, "" when it is open again.
	By  string `json:"by,omitempty"`
	Why string `json:"why,omitempty"`
	At  string `json:"at,omitempty"`
	// Explains: whoever is asked dismissed it, and says in the thread what to do instead. It is
	// on both posts.
	Explains bool `json:"explains,omitempty"`
	// Since is the number of the channel's last post when it was opened again: what whoever
	// is asked wrote before that is no answer.
	Since int64 `json:"since,omitempty"`
}

func (e *ChatQuestionEnd) stored() string {
	if e == nil {
		return ""
	}
	b, _ := json.Marshal(e)
	return string(b)
}

// IsEnded: somebody ended the question.
func (p *ChatPost) IsEnded() bool { return p.Ended != nil && p.Ended.By != "" }

// EndedHow is how the question ended, "" for one that did not.
func (p *ChatPost) EndedHow() string {
	switch {
	case !p.IsEnded():
		return ""
	case p.Ended.Explains:
		return ChatEndWillExplain
	case p.Ended.By == p.Author:
		return ChatEndWithdrawn
	}
	return ChatEndDismissed
}

// EndsToExplain: the post dismissed a question, and its author will explain what to do instead.
func (p *ChatPost) EndsToExplain() bool { return p.Ended != nil && p.Ended.Ends && p.Ended.Explains }

// ChatExplanationDue reports whether who dismissed a question in the thread to explain what to do
// instead has written nothing in it since.
func ChatExplanationDue(root, who string) (due bool, err error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	err = d.QueryRow(`SELECT COALESCE((SELECT json_extract(NULLIF(ended, ''), '$.explains') FROM chat_posts
		WHERE root_id = ? AND author = ? AND source = '' AND deleted_at IS NULL ORDER BY seq DESC LIMIT 1), 0)`, root, who).Scan(&due)
	return due, err
}

// chatLiveQuestion is the condition for a post, by its alias, that asks and is neither
// deleted nor ended. The newest one of a thread is the one that it waits for.
func chatLiveQuestion(alias string) string {
	return strings.ReplaceAll(`(@.asks <> '' AND @.deleted_at IS NULL AND json_extract(NULLIF(@.ended, ''), '$.by') IS NULL)`, "@", alias)
}

func checkChatEndWhy(why string) error {
	if len(why) > chatEndWhyMax || !chatOneLine(why) {
		return chatInvalid("why a question ends is one line of at most %d bytes", chatEndWhyMax)
	}
	return nil
}

// chatQuestionToChange checks that by can end the question or open it again.
func chatQuestionToChange(p *ChatPost, by string) error {
	switch {
	case p.Asks == "" || !p.DeletedAt.IsZero():
		return chatInvalid("the post %s asks nobody", p.ID)
	case by != p.Author && by != p.Asks || p.Source != "" && by != p.Asks:
		return ErrChatNotYourQuestion
	}
	return nil
}

func endChatQuestionTx(tx *sql.Tx, id, by, why string, explains bool, version int64, now time.Time) error {
	p, err := getChatPost(tx, id)
	if err != nil {
		return err
	}
	if err := chatQuestionToChange(p, by); err != nil {
		return err
	}
	if p.IsEnded() {
		return ErrChatQuestionEnded
	}
	if p.Choices != nil {
		if answer, err := chatPickedOf(tx, p); err != nil {
			return err
		} else if answer != nil {
			return ErrChatQuestionPicked
		}
	}
	if explains && by != p.Asks {
		return ErrChatNotToExplain
	}
	end := &ChatQuestionEnd{By: by, Why: why, Explains: explains, At: now.UTC().Format(time.RFC3339)}
	if _, err := tx.Exec(`UPDATE chat_posts SET ended = ?, version = ? WHERE id = ?`, end.stored(), version, id); err != nil {
		return err
	}
	if err := chatQuestionGoneTx(tx, p, by, version, now); err != nil {
		return err
	}
	// An older one takes a pick again.
	if err := chatChoicesChangedTx(tx, p.Thread(), version); err != nil {
		return err
	}
	return listChatThreadTx(tx, p.Thread())
}

// chatQuestionGoneTx has the thread wait for nobody if it waits because of the question,
// which is so for its newest one.
func chatQuestionGoneTx(tx *sql.Tx, p *ChatPost, by string, version int64, now time.Time) error {
	_, err := tx.Exec(`UPDATE chat_threads SET waits_for = '', waits_untold = '', updated_by = ?, updated_at = ?, version = ?
		WHERE root_id = ? AND waits_for <> '' AND NOT EXISTS (
			SELECT 1 FROM chat_posts q WHERE q.root_id = chat_threads.root_id AND q.seq > ? AND `+chatLiveQuestion("q")+`)`,
		by, dbTime(now), version, p.Thread(), p.Seq)
	return err
}

// EndChatQuestion ends a question, or with end false opens it again, and tells nobody. One
// that is so already stays as it is. A question that is open again waits as before, if the
// thread is not done, nothing was asked in it since and nobody proposes it as done.
func EndChatQuestion(id, by, why string, end bool) (*ChatPost, error) {
	why = strings.TrimSpace(why)
	if err := checkChatEndWhy(why); err != nil {
		return nil, err
	}
	var out *ChatPost
	err := withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, id)
		if err != nil {
			return err
		}
		if err := chatMayChange(by, c); err != nil {
			return err
		}
		if err := chatQuestionToChange(p, by); err != nil {
			return err
		}
		if out = p; p.IsEnded() == end {
			return nil
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		if end {
			err = endChatQuestionTx(tx, id, by, why, false, version, now)
		} else {
			err = reopenChatQuestionTx(tx, p, c, by, version, now)
		}
		if err != nil {
			return err
		}
		out, err = getChatPost(tx, id)
		return err
	})
	return out, err
}

func reopenChatQuestionTx(tx *sql.Tx, p *ChatPost, c *ChatChannel, by string, version int64, now time.Time) error {
	open := &ChatQuestionEnd{Since: c.LastSeq}
	if _, err := tx.Exec(`UPDATE chat_posts SET ended = ?, version = ? WHERE id = ?`, open.stored(), version, p.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE chat_threads SET waits_for = ?, waits_untold = '', updated_by = ?, updated_at = ?, version = ?
		WHERE root_id = ? AND state = 'open' AND proposed_to = '' AND NOT EXISTS (
			SELECT 1 FROM chat_posts q WHERE q.root_id = chat_threads.root_id AND q.seq > ? AND `+chatLiveQuestion("q")+`)`,
		p.Asks, by, dbTime(now), version, p.Thread(), p.Seq); err != nil {
		return err
	}
	if err := chatChoicesChangedTx(tx, p.Thread(), version); err != nil {
		return err
	}
	return listChatThreadTx(tx, p.Thread())
}

// ChatQuestionState is how it stands with a question.
type ChatQuestionState struct {
	// Picked is the answer whose pick counts, or nil, and CanPick whether a pick is taken now.
	Picked  *ChatPost
	CanPick bool
	// Words: whoever is asked wrote in the thread since, and picked nothing.
	Words bool
	// Done is the thread's.
	Done bool
}

func ChatQuestionStateOf(p *ChatPost) (out ChatQuestionState, err error) {
	d, err := Open()
	if err != nil {
		return out, err
	}
	since := p.Seq
	if p.Ended != nil {
		since = max(since, p.Ended.Since)
	}
	if err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_posts WHERE root_id = ?1 AND author = ?2 AND seq > ?3 AND source = '' AND deleted_at IS NULL
			AND json_extract(NULLIF(ended, ''), '$.ends') IS NULL),
		EXISTS(SELECT 1 FROM chat_threads WHERE root_id = ?1 AND state = 'done')`, p.Thread(), p.Asks, since).Scan(&out.Words, &out.Done); err != nil {
		return out, err
	}
	if p.Choices == nil {
		return out, nil
	}
	if out.Picked, err = chatPickedOf(d, p); err != nil {
		return out, err
	}
	out.Words = out.Words && out.Picked == nil
	asked, err := chatOpenQuestion(d, p.Thread())
	out.CanPick = err == nil && asked != nil && asked.ID == p.ID
	return out, err
}
