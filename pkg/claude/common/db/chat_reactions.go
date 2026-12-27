package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/emoji"
)

// A reaction is one emoji by one participant on one post. It is no post: it has no number,
// is new for nobody, wakes nobody, and answers no question.

// ChatReactionsMax is how many different emojis a post can have.
const ChatReactionsMax = 20

// ErrChatReactionLimit: the post has ChatReactionsMax others.
var ErrChatReactionLimit = fmt.Errorf("the post already has %d different emojis, which is the most; use one of those", ChatReactionsMax)

// ChatReactionPeopleMax is how many of one linked machine can react to a post: whether they exist is
// only what that machine says.
const ChatReactionPeopleMax = 20

// ChatReactionEmojisThere is how many different emojis the people of one machine can put on a post,
// so that they don't take all of ChatReactionsMax.
const ChatReactionEmojisThere = 10

// ErrChatReactionEmojis: the participant's machine has put that many others on it.
var ErrChatReactionEmojis = fmt.Errorf("that machine has put %d different emojis on the post, which is the most; use one that is there", ChatReactionEmojisThere)

// ErrChatReactionPeople: ChatReactionPeopleMax others of the participant's machine did.
var ErrChatReactionPeople = fmt.Errorf("%d others of that machine have reacted to the post already, which is the most", ChatReactionPeopleMax)

// ChatReaction is an emoji on a post, with who put it there, the first one first.
type ChatReaction struct {
	Emoji string
	Who   []ChatMention
}

// SetChatReaction adds a participant's reaction to a post, or takes it back. What is so
// already changes nothing. name is what the participant is called now.
func SetChatReaction(postID, by, name, symbol string, on bool) (*ChatPost, error) {
	if by == "" || !emoji.Is(symbol) {
		return nil, chatInvalid("a reaction is one emoji")
	}
	var out *ChatPost
	err := withChatTx(func(tx *sql.Tx, now time.Time) error {
		p, c, err := chatPostToChangeTx(tx, postID)
		if err != nil {
			return err
		}
		if err := chatMayChange(by, c); err != nil {
			return err
		}
		if !p.DeletedAt.IsZero() {
			return chatInvalid("the post is deleted")
		}
		out = p
		var others int
		var there bool
		if err := tx.QueryRow(`SELECT COUNT(DISTINCT CASE WHEN emoji <> ?2 THEN emoji END), COALESCE(MAX(emoji = ?2), 0) FROM chat_reactions WHERE post_id = ?1`,
			postID, symbol).Scan(&others, &there); err != nil {
			return err
		}
		var changed bool
		if on {
			if !there && others >= ChatReactionsMax {
				return ErrChatReactionLimit
			}
			if from, ok := ParseChatElsewhere(by); ok {
				var people, emojis int
				if err := tx.QueryRow(`SELECT COUNT(DISTINCT CASE WHEN participant <> ?2 THEN participant END), COUNT(DISTINCT emoji) FROM chat_reactions WHERE post_id = ?1
					AND (participant = ?3 OR substr(participant, 1, length(?3) + 1) = ?3 || '/')`, postID, by, ChatElsewhere{Machine: from.Machine}.String()).Scan(&people, &emojis); err != nil {
					return err
				}
				if people >= ChatReactionPeopleMax {
					return ErrChatReactionPeople
				}
				if !there && emojis >= ChatReactionEmojisThere {
					return ErrChatReactionEmojis
				}
			}
			tell := p.Author
			if tell == ChatOperator || tell == by || p.Source != "" || chatHere(tell) != nil {
				tell = ""
			}
			changed, err = chatRowsChanged(tx, `INSERT OR IGNORE INTO chat_reactions (post_id, emoji, participant, name, created_at, tell, place) VALUES (?1, ?2, ?3, ?4, ?5, ?6,
				COALESCE((SELECT MIN(place) FROM chat_reactions WHERE post_id = ?1 AND emoji = ?2), (SELECT MAX(place) + 1 FROM chat_reactions WHERE post_id = ?1), 1))`,
				postID, symbol, by, name, dbTime(now), tell)
		} else {
			changed, err = chatRowsChanged(tx, `DELETE FROM chat_reactions WHERE post_id = ? AND emoji = ? AND participant = ?`, postID, symbol, by)
		}
		if err != nil || !changed {
			return err
		}
		version, err := chatChangedTx(tx, c)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE chat_posts SET version = ? WHERE id = ?`, version, postID); err != nil {
			return err
		}
		out, err = getChatPost(tx, postID)
		return err
	})
	return out, err
}

type chatReactionRow struct {
	post, emoji string
	who         ChatMention
	at          dbTimestamp
}

func scanChatReaction(s rowScanner) (r chatReactionRow, err error) {
	return r, s.Scan(&r.post, &r.emoji, &r.who.Participant, &r.who.Name, &r.at)
}

const chatReactionSelect = `SELECT r.post_id, r.emoji, r.participant, r.name, r.created_at FROM chat_reactions r`

const chatReactionOrder = `r.place, r.created_at, r.participant`

// chatReactionsByPost puts rows, which are in order, together.
func chatReactionsByPost(rows []chatReactionRow) map[string][]ChatReaction {
	out := map[string][]ChatReaction{}
	for _, r := range rows {
		list, at := out[r.post], -1
		for i := range list {
			if list[i].Emoji == r.emoji {
				at = i
			}
		}
		if at < 0 {
			list, at = append(list, ChatReaction{Emoji: r.emoji}), len(list)
		}
		list[at].Who = append(list[at].Who, r.who)
		out[r.post] = list
	}
	return out
}

// ChatReactionsOf returns the reactions to each of the posts, by post id: the emoji that
// came first before the others.
func ChatReactionsOf(posts []*ChatPost) (map[string][]ChatReaction, error) {
	if len(posts) == 0 {
		return map[string][]ChatReaction{}, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	args := make([]any, len(posts))
	for i, p := range posts {
		args[i] = p.ID
	}
	rows, err := queryRows(d, scanChatReaction, chatReactionSelect+` WHERE r.post_id IN (?`+strings.Repeat(`, ?`, len(args)-1)+`)
		ORDER BY `+chatReactionOrder, args...)
	return chatReactionsByPost(rows), err
}

// ChatReactionNews is what an author was not told yet of the reactions to a post.
type ChatReactionNews struct {
	Post      *ChatPost
	Reactions []ChatReaction
}

// ChatReactionsToTell returns the reactions to the agent's posts that it was not told of,
// the post that was reacted to first before the others.
func ChatReactionsToTell(agentID string) ([]ChatReactionNews, error) {
	if agentID == "" {
		return nil, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	// The index has only rows with somebody to tell, which SQLite must be able to see.
	rows, err := queryRows(d, scanChatReaction, chatReactionSelect+` WHERE r.tell = ? AND r.tell <> '' ORDER BY r.created_at, r.emoji, r.participant`, agentID)
	if err != nil {
		return nil, err
	}
	var out []ChatReactionNews
	byPost, seen := chatReactionsByPost(rows), map[string]bool{}
	for _, r := range rows {
		if seen[r.post] {
			continue
		}
		seen[r.post] = true
		p, err := getChatPost(d, r.post)
		if errors.Is(err, ErrChatPostNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, ChatReactionNews{Post: p, Reactions: byPost[r.post]})
	}
	return out, nil
}

// ChatReactionsTold stores that the agent was told of these.
func ChatReactionsTold(agentID string, news []ChatReactionNews) error {
	if len(news) == 0 {
		return nil
	}
	return withChatReadTx(func(tx *sql.Tx, _ time.Time) error {
		for _, n := range news {
			for _, r := range n.Reactions {
				for _, who := range r.Who {
					if _, err := tx.Exec(`UPDATE chat_reactions SET tell = '' WHERE post_id = ? AND emoji = ? AND participant = ? AND tell = ?`,
						n.Post.ID, r.Emoji, who.Participant, agentID); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}
