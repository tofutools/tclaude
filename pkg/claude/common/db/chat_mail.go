package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// A message between two agents is also a post in the direct channel of the two
// (agent_messages.chat_post_id). The mailbox delivers it, the chat keeps it:
// neither is deleted with the other.

// ChatMail is what is to be known of a post that is a message between agents.
type ChatMail struct {
	// Message: it was sent with `agent message` or `reply`.
	Message bool `json:"message,omitempty"`
	// AlsoTo are the other agents that the message went to.
	AlsoTo []string `json:"also_to,omitempty"`
	// Earlier: it went to an earlier generation of the agent.
	Earlier bool `json:"earlier,omitempty"`
	// Cut: the message was longer than a post can be.
	Cut bool `json:"cut,omitempty"`
}

func (m ChatMail) stored() string {
	if !m.Message && len(m.AlsoTo) == 0 && !m.Earlier && !m.Cut {
		return ""
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

// AgentMessageChat says that a message goes into the chat too.
type AgentMessageChat struct {
	// Post is the post. For a message that was not written in the chat, only
	// AuthorName and Title are set, and the rest comes from the message.
	Post NewChatPost
	// InChat: it was written in the chat, and Post is complete but for its
	// channel and author.
	InChat bool
	// Silent: with InChat, it is to wake nobody.
	Silent bool
	// Posted is the post once it is stored.
	Posted *ChatPost
}

// TakePosted returns the post of the last message that was stored with it, nil for none.
func (c *AgentMessageChat) TakePosted() (p *ChatPost) {
	if c != nil {
		p, c.Posted = c.Posted, nil
	}
	return p
}

// ErrChatAgentAway is returned for a direct message to an agent that has left for
// another machine.
var ErrChatAgentAway = errors.New("the agent is away on another machine, which the chat does not reach yet; `tclaude agent message` does")

// ErrChatPostExists is returned for a message whose post has a key that the
// author used before: it was sent already.
var ErrChatPostExists = errors.New("this post exists already")

// addMailPostTx writes the post of a message that is stored already. A message
// that is not between two agents has none.
func addMailPostTx(tx *sql.Tx, messageID int64, m *AgentMessage, files []AgentMessageAttachment) error {
	from, err := agentIDForConvTx(tx, m.FromConv)
	if err != nil {
		return err
	}
	to, err := agentIDForConvTx(tx, m.ToConv)
	if err != nil {
		return err
	}
	if m.OperatorAuthored {
		from = ChatOperator
	}
	if from == "" || to == "" || from == to {
		return nil
	}
	now := time.Now().UTC()
	c, err := chatDirectChannelTx(tx, now, from, to)
	if err != nil {
		return err
	}
	in := m.Chat.Post
	in.ChannelID, in.Author = c.ID, from
	if !m.Chat.InChat {
		if in, err = mailAsPostTx(tx, in, m, files); err != nil {
			return err
		}
	}
	if err := in.check(); err != nil {
		return err
	}
	p, created, err := addChatPostTx(tx, now, in)
	if err != nil {
		return err
	}
	if !created {
		return ErrChatPostExists
	}
	m.Chat.Posted = p
	_, err = tx.Exec(`UPDATE agent_messages SET chat_post_id = ? WHERE id = ?`, p.ID, messageID)
	return err
}

// mailAsPostTx fills the post of an ordinary message.
func mailAsPostTx(tx *sql.Tx, in NewChatPost, m *AgentMessage, files []AgentMessageAttachment) (NewChatPost, error) {
	// A message may hold what a post must not.
	in.Body = strings.ToValidUTF8(strings.ReplaceAll(m.Body, "\x00", ""), "\uFFFD")
	in.HasFiles, in.Mail = len(files) > 0, ChatMail{Message: true, Earlier: m.PinGen}
	if len(in.Body) > ChatPostMaxBytes {
		in.Body, in.Mail.Cut = strings.ToValidUTF8(in.Body[:ChatPostMaxBytes], ""), true
	}
	if strings.TrimSpace(in.Body) == "" && !in.HasFiles {
		// No rule of the chat stops a message.
		in.Body = "(blank)"
	}
	to, err := agentIDForConvTx(tx, m.ToConv)
	if err != nil {
		return in, err
	}
	for _, conv := range slices.Concat(m.ToRecipients, m.CcRecipients) {
		id, err := agentIDForConvTx(tx, conv)
		if err != nil {
			return in, err
		}
		if id != "" && id != to && id != in.Author {
			in.Mail.AlsoTo = append(in.Mail.AlsoTo, id)
		}
	}
	// The bytes are the message's own: they stay as long as either has them.
	for _, f := range files {
		in.Files = append(in.Files, ChatFile{Filename: f.Filename, ContentType: f.ContentType, SizeBytes: f.SizeBytes, StoragePath: f.StoragePath})
	}
	if m.ParentID != 0 {
		// An answer to a message that has no post here starts anew.
		parent, err := scanChatPost(tx.QueryRow(chatPostSelect+` JOIN agent_messages m ON m.chat_post_id = p.id
			WHERE m.id = ? AND p.channel_id = ?`, m.ParentID, in.ChannelID))
		if err == nil {
			in.ReplyTo = parent.ID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return in, err
		}
	}
	return in, nil
}

// ChatPostOfMessage returns the post that the message is or tells of, nil when
// there is none.
func ChatPostOfMessage(id int64) (*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	p, err := scanChatPost(d.QueryRow(chatPostSelect+` JOIN agent_messages m ON m.chat_post_id = p.id WHERE m.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// ChatMessageToAnswer returns the newest message to the agent that is a post in
// the thread, 0 when the mailbox has none.
func ChatMessageToAnswer(root, agentID string) (id, groupID int64, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	err = d.QueryRow(`SELECT m.id, m.group_id FROM chat_posts p JOIN agent_messages m ON m.chat_post_id = p.id
		WHERE (p.id = ?1 OR p.root_id = ?1) AND m.to_agent = ?2 ORDER BY m.id DESC LIMIT 1`, root, agentID).Scan(&id, &groupID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return id, groupID, err
}

// ChatThreadHasPostBy reports whether the participant wrote in the thread.
func ChatThreadHasPostBy(root, participant string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var has bool
	err = d.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_posts WHERE (id = ?1 OR root_id = ?1) AND author = ?2 AND source = '')`, root, participant).Scan(&has)
	return has, err
}

// IsMessageFile reports whether a message in a mailbox has the stored file.
func IsMessageFile(path string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var yes bool
	err = d.QueryRow(`SELECT EXISTS(SELECT 1 FROM agent_message_attachments WHERE storage_path = ?)`, path).Scan(&yes)
	return yes, err
}
