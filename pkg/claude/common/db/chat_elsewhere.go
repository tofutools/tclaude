package db

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// ChatElsewhere is a participant of a linked machine: an agent there, or its operator, who has
// no Agent. Its stored form is "peer:<machine>/agent:<agent>" or "peer:<machine>", as of
// whoever comments on a task from there. So an agent that has the same id on two machines is two
// participants, and ChatOperator is always the one here.
type ChatElsewhere struct{ Machine, Agent string }

const chatElsewherePrefix = "peer:"

var chatElsewhereAgent = regexp.MustCompile(`^` + AgentIDPrefix + `[0-9A-Za-z_-]{1,64}$`)

func (e ChatElsewhere) String() string {
	if e.Agent == "" {
		return chatElsewherePrefix + e.Machine
	}
	return chatElsewherePrefix + e.Machine + "/agent:" + e.Agent
}

func (e ChatElsewhere) valid() bool {
	return proto.ValidInstanceID(e.Machine) && (e.Agent == "" || chatElsewhereAgent.MatchString(e.Agent))
}

// ParseChatElsewhere reads a participant of a linked machine. Any other is not ok.
func ParseChatElsewhere(participant string) (e ChatElsewhere, ok bool) {
	rest, ok := strings.CutPrefix(participant, chatElsewherePrefix)
	if !ok {
		return e, false
	}
	machine, agent, isAgent := strings.Cut(rest, "/agent:")
	e = ChatElsewhere{Machine: machine, Agent: agent}
	if isAgent == (agent == "") || !e.valid() {
		return ChatElsewhere{}, false
	}
	return e, true
}

// chatHere refuses whoever is not of this machine. From elsewhere one can write, react, and say
// what becomes of a thread, in an open channel, and be asked and named there, or confirm that a
// thread is done (chatMayName). Nobody from there is let in, or has anything else kept for them here.
func chatHere(participants ...string) error {
	for _, p := range participants {
		if strings.HasPrefix(p, chatElsewherePrefix) {
			return chatInvalid("this is only for agents and the operator of this machine")
		}
	}
	return nil
}

// chatMayChange refuses a participant that nobody can tell, and one of another machine in what is
// not an open channel of a group.
func chatMayChange(by string, c *ChatChannel) error {
	if !strings.HasPrefix(by, chatElsewherePrefix) {
		return nil
	}
	if _, ok := ParseChatElsewhere(by); !ok {
		return chatInvalid("no such participant")
	}
	if c.Private || c.Kind == ChatDirect || c.GroupID == 0 {
		return chatInvalid("another machine reaches only the open channels of groups")
	}
	return nil
}

// chatMayName refuses those of another machine that nobody can tell, and all of them in what is not
// an open channel of a group.
func chatMayName(c *ChatChannel, participants ...string) error {
	for _, p := range participants {
		if err := chatMayChange(p, c); err != nil {
			return err
		}
	}
	return nil
}

// chatElsewhereColumns are where the chat stores whoever may be of another machine.
var chatElsewhereColumns = [][2]string{
	{"chat_mentions", "participant"}, {"chat_threads", "waits_for"}, {"chat_posts", "asks"}, {"chat_notices", "participant"},
	{"chat_posts", "author"}, {"chat_threads", "updated_by"}, {"chat_threads", "proposed_by"}, {"chat_threads", "proposed_to"}, {"chat_reactions", "participant"},
	{"chat_starts", "started_by"}, {"chat_copied_posts", "author"},
}

// rebindChatElsewhereTx makes what a machine's participants wrote theirs under its new identity.
func rebindChatElsewhereTx(tx *sql.Tx, old, next string) error {
	was, is := chatElsewherePrefix+old, chatElsewherePrefix+next
	for _, at := range chatElsewhereColumns {
		if ok, err := txTableExists(tx, at[0]); err != nil {
			return err
		} else if !ok {
			continue
		}
		q := fmt.Sprintf(`UPDATE OR IGNORE %[1]s SET %[2]s = ?2 || substr(%[2]s, length(?1) + 1) WHERE %[2]s = ?1 OR substr(%[2]s, 1, length(?1) + 1) = ?1 || '/'`, at[0], at[1])
		if _, err := tx.Exec(q, was, is); err != nil {
			return err
		}
		if at[1] != "author" {
			continue
		}
		if _, err := tx.Exec(`UPDATE chat_posts SET ended = json_set(ended, '$.by', ?2 || substr(json_extract(ended, '$.by'), length(?1) + 1))
			WHERE ended <> '' AND (json_extract(ended, '$.by') = ?1 OR substr(json_extract(ended, '$.by'), 1, length(?1) + 1) = ?1 || '/')`, was, is); err != nil {
			return err
		}
	}
	return nil
}

// ChatNameElsewhere is what a participant of another machine was called when it last wrote or
// reacted here, "" for one that did neither.
func ChatNameElsewhere(participant string) (name string, err error) {
	d, err := Open()
	if err != nil {
		return "", err
	}
	err = d.QueryRow(`SELECT name FROM (SELECT author_name AS name, created_at FROM chat_posts WHERE author = ?1
		UNION ALL SELECT name, created_at FROM chat_reactions WHERE participant = ?1) ORDER BY created_at DESC LIMIT 1`, participant).Scan(&name)
	if err == sql.ErrNoRows {
		err = nil
	}
	return name, err
}

// ChatAuthorElsewhere is somebody on another machine who wrote here, by the name of their newest post.
type ChatAuthorElsewhere struct{ ID, Name string }

// ListChatAuthorsElsewhere lists everybody on other machines who wrote in the channel, or with ""
// anywhere here. It stops when ctx ends.
func ListChatAuthorsElsewhere(ctx context.Context, channel string) ([]ChatAuthorElsewhere, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	// Of a group with MAX, SQLite gives the other columns from the row that has it.
	return queryRows(untilDone{ctx, d}, func(s rowScanner) (a ChatAuthorElsewhere, err error) {
		var newest int64
		return a, s.Scan(&a.ID, &a.Name, &newest)
	}, `SELECT author, author_name, MAX(n) FROM chat_posts WHERE author >= ?1 AND author < ?2 AND (?3 = '' OR channel_id = ?3) GROUP BY author`,
		chatElsewherePrefix, strings.TrimSuffix(chatElsewherePrefix, ":")+";", channel)
}

// ChatPostedFrom counts what a machine has posted since, and the bytes of its texts.
func ChatPostedFrom(machine string, since time.Time) (posts int, bytes int64, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	operator := ChatElsewhere{Machine: machine}.String()
	// By channel, as the index of times is.
	err = d.QueryRow(`SELECT COUNT(*), COALESCE(SUM(length(CAST(p.body AS BLOB))), 0)
		FROM chat_channels c CROSS JOIN chat_posts p ON p.channel_id = c.id AND p.created_at >= ?
		WHERE p.author = ? OR substr(p.author, 1, length(?)) = ?`, dbTime(since), operator, operator+"/", operator+"/").Scan(&posts, &bytes)
	return posts, bytes, err
}
