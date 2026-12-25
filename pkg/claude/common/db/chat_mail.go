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
	// Message: it was sent with `agent message` or `reply`, whose files have
	// limits of their own and do not count for the chat's.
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
	// AuthorName is what the sender is called.
	AuthorName string
	// Title is the subject that the sender gave.
	Title string
}

// addMailPostTx writes the post of a message that is stored already. A message
// that is not between two agents has none.
func addMailPostTx(tx *sql.Tx, messageID int64, m *AgentMessage, files []AgentMessageAttachment) error {
	from, err := agentIDForConvTx(tx, m.FromConv)
	if err != nil {
		return err
	}
	to, err := agentIDForConvTx(tx, m.ToConv)
	if err != nil || from == "" || to == "" || from == to {
		return err
	}
	now := time.Now().UTC()
	c, err := chatDirectChannelTx(tx, now, from, to)
	if err != nil {
		return err
	}
	in := NewChatPost{ChannelID: c.ID, Author: from, AuthorName: m.Chat.AuthorName, Title: m.Chat.Title, HasFiles: len(files) > 0,
		// A message may hold what a post must not.
		Body: strings.ToValidUTF8(strings.ReplaceAll(m.Body, "\x00", ""), "\uFFFD"), Mail: ChatMail{Message: true, Earlier: m.PinGen}}
	if len(in.Body) > ChatPostMaxBytes {
		in.Body, in.Mail.Cut = strings.ToValidUTF8(in.Body[:ChatPostMaxBytes], ""), true
	}
	if strings.TrimSpace(in.Body) == "" && !in.HasFiles {
		// No rule of the chat stops a message.
		in.Body = "(blank)"
	}
	for _, conv := range slices.Concat(m.ToRecipients, m.CcRecipients) {
		id, err := agentIDForConvTx(tx, conv)
		if err != nil {
			return err
		}
		if id != "" && id != to && id != from {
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
			WHERE m.id = ? AND p.channel_id = ?`, m.ParentID, c.ID))
		if err == nil {
			in.ReplyTo = parent.ID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if err := in.check(); err != nil {
		return err
	}
	p, _, err := addChatPostTx(tx, now, in)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE agent_messages SET chat_post_id = ? WHERE id = ?`, p.ID, messageID)
	return err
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
