package db

import (
	"database/sql"
	"fmt"
)

// AgentMessageAttachment is daemon-owned metadata for a file accompanying an
// inbox message. StoragePath is absolute and daemon-private: agents fetch the bytes through the daemon, which checks they may read the message.
type AgentMessageAttachment struct {
	ID          int64  `json:"id"`
	MessageID   int64  `json:"-"`
	Ordinal     int    `json:"-"`
	Filename    string `json:"name"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size"`
	StoragePath string `json:"-"`
}

// InsertAgentMessageWithAttachments atomically persists the inbox row and all
// attachment metadata. Callers own cleanup of copied bytes if this fails.
func InsertAgentMessageWithAttachments(m *AgentMessage, attachments []AgentMessageAttachment) (int64, error) {
	id, _, err := insertAgentMessageWithAttachmentsBounded(m, attachments, 0)
	return id, err
}

// InsertAgentMessageWithAttachmentsBounded is the attachment-aware twin of
// InsertAgentMessageBounded. The queue check, message row, operator marker,
// and attachment rows commit as one transaction.
func InsertAgentMessageWithAttachmentsBounded(m *AgentMessage, attachments []AgentMessageAttachment, limit int) (id int64, pending int, err error) {
	if limit <= 0 {
		return 0, 0, fmt.Errorf("agent message queue limit must be positive")
	}
	m.RegularSend = true
	return insertAgentMessageWithAttachmentsBounded(m, attachments, limit)
}

func insertAgentMessageWithAttachmentsBounded(m *AgentMessage, attachments []AgentMessageAttachment, limit int, after ...func(*sql.Tx, int64) error) (id int64, pending int, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if limit > 0 {
		pending, err = countUnprocessedRegularMessageBacklog(tx, m)
		if err != nil {
			return 0, 0, err
		}
		if pending >= limit {
			return 0, pending, &AgentMessageQueueFullError{Pending: pending, Limit: limit}
		}
	}
	id, err = insertAgentMessage(tx, m)
	if err != nil {
		return 0, 0, err
	}
	if m.OperatorAuthored {
		if _, err := tx.Exec(`INSERT INTO operator_agent_messages (message_id) VALUES (?)`, id); err != nil {
			return 0, 0, err
		}
	}
	if err := insertAgentMessageAttachments(tx, id, attachments); err != nil {
		return 0, 0, err
	}
	if m.Chat != nil {
		if err := addMailPostTx(tx, id, m, attachments); err != nil {
			return 0, 0, err
		}
	}
	for _, hook := range after {
		if err := hook(tx, id); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	if m.Chat != nil {
		chatChanged()
	}
	if limit > 0 {
		pending++
	}
	return id, pending, nil
}

func countUnprocessedRegularMessageBacklog(q dbExecQuerier, m *AgentMessage) (int, error) {
	if m.ToConv == "" {
		return 0, fmt.Errorf("message target is required")
	}
	if !m.PinGen {
		agentID, err := agentIDForConvTx(q, m.ToConv)
		if err != nil {
			return 0, err
		}
		if agentID != "" {
			var n int
			err = q.QueryRow(`SELECT COUNT(*) FROM agent_messages
				WHERE regular_send = 1 AND processed_at IS NULL AND (
					(to_agent = ? AND pin_gen = 0) OR
					(to_agent = '' AND to_conv IN (
						SELECT conv_id FROM agent_conversations WHERE agent_id = ?)))`,
				agentID, agentID).Scan(&n)
			return n, err
		}
	}
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM agent_messages
		WHERE to_conv = ? AND (pin_gen = 1 OR to_agent = '') AND regular_send = 1 AND processed_at IS NULL`,
		m.ToConv).Scan(&n)
	return n, err
}

// ImportedSender reports whether a message's sender stands for the operator or the tclaude of
// an imported file. It is its own name, no conversation, and there is nobody to answer.
func ImportedSender(conv string) bool {
	return conv == ChatImportedOperator || conv == ImportedTclaude
}

func IsOperatorAgentMessage(messageID int64) bool {
	d, err := Open()
	if err != nil {
		return false
	}
	var n int
	return d.QueryRow(`SELECT COUNT(*) FROM operator_agent_messages WHERE message_id = ?`, messageID).Scan(&n) == nil && n == 1
}

func ListAgentMessageAttachments(messageID int64) ([]AgentMessageAttachment, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT id, message_id, ordinal, filename, content_type, size_bytes, storage_path
		FROM agent_message_attachments WHERE message_id = ? ORDER BY ordinal`, messageID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []AgentMessageAttachment{}
	for rows.Next() {
		var a AgentMessageAttachment
		if err := rows.Scan(&a.ID, &a.MessageID, &a.Ordinal, &a.Filename, &a.ContentType, &a.SizeBytes, &a.StoragePath); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func ListAllAgentMessageAttachments() ([]AgentMessageAttachment, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT id, message_id, ordinal, filename, content_type, size_bytes, storage_path FROM agent_message_attachments`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []AgentMessageAttachment{}
	for rows.Next() {
		var a AgentMessageAttachment
		if err := rows.Scan(&a.ID, &a.MessageID, &a.Ordinal, &a.Filename, &a.ContentType, &a.SizeBytes, &a.StoragePath); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func DeleteAgentMessageAttachment(id int64) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM agent_message_attachments WHERE id = ?`, id)
	return err
}

// insertAgentMessageAttachments writes attachment metadata for message id
// inside the caller's transaction, in order.
func insertAgentMessageAttachments(tx *sql.Tx, id int64, attachments []AgentMessageAttachment) error {
	for i := range attachments {
		a := &attachments[i]
		a.MessageID = id
		a.Ordinal = i
		if a.ContentType == "" {
			a.ContentType = "application/octet-stream"
		}
		res, err := tx.Exec(`INSERT INTO agent_message_attachments
			(message_id, ordinal, filename, content_type, size_bytes, storage_path)
			VALUES (?, ?, ?, ?, ?, ?)`, id, i, a.Filename, a.ContentType, a.SizeBytes, a.StoragePath)
		if err != nil {
			return err
		}
		a.ID, _ = res.LastInsertId()
	}
	return nil
}

// GetAgentMessageAttachment returns one attachment of one message, or nil when
// the pair does not exist. Keying on both ids keeps a download URL from
// reaching another message's file by swapping the attachment id.
func GetAgentMessageAttachment(messageID, attachmentID int64) (*AgentMessageAttachment, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var a AgentMessageAttachment
	err = d.QueryRow(`SELECT id, message_id, ordinal, filename, content_type, size_bytes, storage_path
		FROM agent_message_attachments WHERE message_id = ? AND id = ?`, messageID, attachmentID).
		Scan(&a.ID, &a.MessageID, &a.Ordinal, &a.Filename, &a.ContentType, &a.SizeBytes, &a.StoragePath)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// ListAgentMessageAttachmentsBatch loads the attachments of a page of messages
// in ordinal order, keyed by message id. Messages without attachments are
// absent from the map.
func ListAgentMessageAttachmentsBatch(messageIDs []int64) (map[int64][]AgentMessageAttachment, error) {
	out := make(map[int64][]AgentMessageAttachment)
	if len(messageIDs) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	for _, chunk := range chunkInt64s(messageIDs, batchChunkSize) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := d.Query(`SELECT id, message_id, ordinal, filename, content_type, size_bytes, storage_path
			FROM agent_message_attachments WHERE message_id IN (`+sqlPlaceholders(len(chunk))+`)
			ORDER BY message_id, ordinal`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a AgentMessageAttachment
			if err := rows.Scan(&a.ID, &a.MessageID, &a.Ordinal, &a.Filename, &a.ContentType, &a.SizeBytes, &a.StoragePath); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[a.MessageID] = append(out[a.MessageID], a)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// BriefingMessagesBatch reports which of messageIDs are startup briefings
// tclaude wrote itself: a spawn's startup context or a re-injection of it,
// neither operator-authored nor arrived from a federation peer. Only those
// rows' "Attached files" sections name files the daemon put there; a subject
// is free text on every send path, so the authorship check is what keeps a
// peer from listing paths of its own choosing.
func BriefingMessagesBatch(messageIDs []int64) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if len(messageIDs) == 0 {
		return out, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	for _, chunk := range chunkInt64s(messageIDs, batchChunkSize) {
		args := make([]any, 0, len(chunk)+3)
		args = append(args, StartupContextSubject, ReinjectedAfterCompactSubject, ReinjectedAfterClearSubject)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := d.Query(`SELECT m.id FROM agent_messages m
			WHERE m.subject IN (?, ?, ?) AND m.id IN (`+sqlPlaceholders(len(chunk))+`)
			  AND NOT EXISTS (SELECT 1 FROM operator_agent_messages o WHERE o.message_id = m.id)
			  AND NOT EXISTS (SELECT 1 FROM federation_inbound f WHERE f.message_id = m.id)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[id] = true
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UpdateAgentMessageAttachmentPath repoints an attachment at its moved file.
func UpdateAgentMessageAttachmentPath(id int64, path string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE agent_message_attachments SET storage_path = ? WHERE id = ?`, path, id)
	return err
}
