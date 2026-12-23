package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// HumanMessage is one notification a coordinating agent sent the human
// via `tclaude agent notify-human` — a row of the human_messages table,
// surfaced in the dashboard Messages tab (see migrateV43toV44).
//
// FromTitle and GroupName are snapshots taken at insert time, not live
// lookups: a later rename or deletion of the sending agent must not
// blank an old message. FromConv is kept raw so the tab's focus button
// can raise that conversation's terminal window.
//
// FromAgent is the stable agent_id companion of FromConv (JOH-321 F2),
// DERIVED from it at insert via agent_conversations — the pruning-immune
// sender attribution the Messages tab leads with, falling back to the
// FromConv resolution for old rows / a non-actor sender (empty FromAgent).
//
// ReadAt is the zero time while the message is unread, and the time the
// human marked it read otherwise.
type HumanMessage struct {
	ID               int64
	FromConv         string
	FromAgent        string
	FromTitle        string
	GroupName        string
	Subject          string
	Body             string
	CreatedAt        time.Time
	ReadAt           time.Time
	ProcessRunID     string
	ProcessNodeID    string
	ProcessCommandID string
	Attachments      []*HumanMessageAttachment
	// Options turn the notification into a decision put to the operator:
	// 2–6 short choices, Recommended the 1-based one the agent suggests (0
	// none). Decision is the option the operator picked, DecidedAt when.
	Options     []string
	Recommended int
	// OptionAttachments pairs each option with its picture: one entry per
	// option, the 1-based place of its file among Attachments, 0 for none.
	// Nil when no option has one.
	OptionAttachments []int
	Decision          string
	DecidedAt         time.Time
	// DismissedAt marks a decision withdrawn without an answer, by
	// DismissedBy (HumanDismissedByOperator or HumanDismissedByAgent), with an
	// optional DismissReason. A decision is answered or dismissed, not both.
	DismissedAt   time.Time
	DismissedBy   string
	DismissReason string
	// Action is the one action link the message carries: a name from a fixed
	// list ("terminal", "drawing_board:<id>", "pr:<url>", "tab:<name>"), which the
	// daemon resolves when the operator clicks. "" for none.
	Action string
	// FileLinks are the files on this machine the body names by path and whose
	// sender proved it can read them. The operator can download them.
	FileLinks []HumanFileLink
}

// HumanFileLink is one file link in a message's body: Body[Start:End] covers
// it, Label is its text when that is not the path itself. The rest pins the
// file that was checked; a download serves only a file that still matches.
type HumanFileLink struct {
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Label     string `json:"label,omitempty"`
	Path      string `json:"path"` // symlinks resolved
	Device    uint64 `json:"dev"`
	Inode     uint64 `json:"ino"`
	Size      int64  `json:"size"`
	MtimeNs   int64  `json:"mtime_ns"`
	MediaType string `json:"media_type,omitempty"` // the video or audio type to play it as, "" for neither
}

// SetHumanMessageFileLinks stores the checked file links of a message. A
// message deleted meanwhile stays deleted.
func SetHumanMessageFileLinks(id int64, links []HumanFileLink) error {
	d, err := Open()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(links)
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE human_messages SET file_links = ? WHERE id = ?`, string(encoded), id)
	return err
}

// HumanMessageAttachment is one daemon-owned downloadable artifact published
// with a human notification. A message can carry several: the CLI delivers a
// small set of files individually (so images stay previewable) and only
// packages a large set or a directory as one zip.
type HumanMessageAttachment struct {
	ID          int64
	MessageID   int64
	Seq         int
	Filename    string
	ContentType string
	SizeBytes   int64
	StoragePath string
}

// Attachment returns the message's first published file, or nil when it has
// none — the single-artifact view older surfaces still render.
func (m *HumanMessage) Attachment() *HumanMessageAttachment {
	if len(m.Attachments) == 0 {
		return nil
	}
	return m.Attachments[0]
}

// IsRead reports whether the message has been marked read.
func (m *HumanMessage) IsRead() bool { return !m.ReadAt.IsZero() }

// InsertHumanMessage records one human-facing message and returns its
// new id. CreatedAt defaults to now when the caller leaves it zero.
func InsertHumanMessage(m *HumanMessage) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	return insertHumanMessage(d, m)
}

type humanMessageExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insertHumanMessage(exec humanMessageExecer, m *HumanMessage) (int64, error) {
	created := m.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	var readAt any
	if !m.ReadAt.IsZero() {
		readAt = dbTime(m.ReadAt)
	}
	// Dual-write the stable sender ref (JOH-321 F2): from_agent is DERIVED from
	// from_conv via agent_conversations (agentForConvExpr), the same boundary the
	// v81 backfill used, so existing and freshly-inserted rows agree. A non-actor
	// / empty sender (the human-initiated path) resolves to ''. Any FromAgent
	// preset on the struct is intentionally ignored — from_conv is the source of
	// truth, so the denormalised ref can never drift from it.
	res, err := exec.Exec(`
		INSERT INTO human_messages
			(from_conv, from_agent, from_title, group_name, subject, body, created_at, read_at,
			 process_run_id, process_node_id, process_command_id, options, recommended, action, option_attachments)
		VALUES (?, `+agentForConvExpr+`, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.FromConv, m.FromConv, m.FromTitle, m.GroupName, m.Subject, m.Body,
		dbTime(created), readAt, m.ProcessRunID, m.ProcessNodeID, m.ProcessCommandID,
		encodeHumanMessageOptions(m.Options), m.Recommended, m.Action, encodeOptionAttachments(m.OptionAttachments))
	if err != nil {
		return 0, fmt.Errorf("insert human message: %w", err)
	}
	return res.LastInsertId()
}

// InsertHumanMessageWithAttachments commits the message and every attachment's
// metadata together, in the given order. The caller must have already written
// each StoragePath and removes them if this transaction fails; a committed
// message can therefore never be visible without its attachment rows.
func InsertHumanMessageWithAttachments(m *HumanMessage, attachments []*HumanMessageAttachment) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	id, err := insertHumanMessage(tx, m)
	if err != nil {
		return 0, err
	}
	for i, a := range attachments {
		a.MessageID = id
		a.Seq = i
		if err := insertHumanMessageAttachment(tx, a); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit human message attachment: %w", err)
	}
	return id, nil
}

func insertHumanMessageAttachment(exec humanMessageExecer, a *HumanMessageAttachment) error {
	res, err := exec.Exec(`INSERT INTO human_message_attachments
		(message_id, seq, filename, content_type, size_bytes, storage_path)
		VALUES (?, ?, ?, ?, ?, ?)`,
		a.MessageID, a.Seq, a.Filename, a.ContentType, a.SizeBytes, a.StoragePath)
	if err != nil {
		return fmt.Errorf("insert human message attachment: %w", err)
	}
	a.ID, _ = res.LastInsertId()
	return nil
}

// ListHumanMessageAttachments returns every persisted artifact reference for
// filesystem reconciliation and quota accounting.
func ListHumanMessageAttachments() ([]*HumanMessageAttachment, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(rows rowScanner) (*HumanMessageAttachment, error) {
		var a HumanMessageAttachment
		if err := rows.Scan(&a.ID, &a.MessageID, &a.Seq, &a.Filename, &a.ContentType,
			&a.SizeBytes, &a.StoragePath); err != nil {
			return nil, err
		}
		return &a, nil
	}, `SELECT id, message_id, seq, filename, content_type, size_bytes, storage_path
		FROM human_message_attachments`)
}

// HumanMessageAttachmentUsage reports stored bytes and row counts globally and
// for one stable agent (falling back to a conversation id for legacy/non-agent
// senders). Count quotas prevent zero/tiny files from exhausting DB rows/inodes.
func HumanMessageAttachmentUsage(agentID, convID string) (totalBytes, senderBytes int64, totalCount, senderCount int, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if err := d.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0), COUNT(*) FROM human_message_attachments`).
		Scan(&totalBytes, &totalCount); err != nil {
		return 0, 0, 0, 0, err
	}
	if agentID != "" {
		err = d.QueryRow(`SELECT COALESCE(SUM(a.size_bytes), 0), COUNT(*)
			FROM human_message_attachments a JOIN human_messages m ON m.id = a.message_id
			WHERE m.from_agent = ?`, agentID).Scan(&senderBytes, &senderCount)
	} else {
		err = d.QueryRow(`SELECT COALESCE(SUM(a.size_bytes), 0), COUNT(*)
			FROM human_message_attachments a JOIN human_messages m ON m.id = a.message_id
			WHERE m.from_conv = ?`, convID).Scan(&senderBytes, &senderCount)
	}
	return totalBytes, senderBytes, totalCount, senderCount, err
}

// DeleteHumanMessageAttachment removes one attachment's stale metadata by its
// own id, preserving the human message itself (which remains readable without
// that download card) and its other attachments.
func DeleteHumanMessageAttachment(attachmentID int64) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM human_message_attachments WHERE id = ?`, attachmentID)
	return err
}

// GetHumanMessageAttachment returns one attachment of a message by its id, or
// (nil, nil) when the pair does not exist. The message id is part of the lookup
// so a download URL can only reach the attachment it names.
func GetHumanMessageAttachment(messageID, attachmentID int64) (*HumanMessageAttachment, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	var a HumanMessageAttachment
	err = d.QueryRow(`SELECT id, message_id, seq, filename, content_type, size_bytes, storage_path
		FROM human_message_attachments WHERE message_id = ? AND id = ?`, messageID, attachmentID).
		Scan(&a.ID, &a.MessageID, &a.Seq, &a.Filename, &a.ContentType, &a.SizeBytes, &a.StoragePath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// ListHumanMessageAttachmentsFor returns one message's attachments in
// publication order.
func ListHumanMessageAttachmentsFor(messageID int64) ([]*HumanMessageAttachment, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(rows rowScanner) (*HumanMessageAttachment, error) {
		var a HumanMessageAttachment
		if err := rows.Scan(&a.ID, &a.MessageID, &a.Seq, &a.Filename, &a.ContentType,
			&a.SizeBytes, &a.StoragePath); err != nil {
			return nil, err
		}
		return &a, nil
	}, `SELECT id, message_id, seq, filename, content_type, size_bytes, storage_path
		FROM human_message_attachments WHERE message_id = ? ORDER BY seq, id`, messageID)
}

func attachHumanMessageArtifacts(d *sql.DB, messages []*HumanMessage) error {
	if len(messages) == 0 {
		return nil
	}
	byID := make(map[int64]*HumanMessage, len(messages))
	for _, m := range messages {
		byID[m.ID] = m
	}
	// A bounded slice reads only its own attachments; the full history reads
	// the whole (smaller) attachment table rather than binding thousands of ids.
	query := `SELECT id, message_id, seq, filename, content_type, size_bytes, storage_path
		FROM human_message_attachments`
	var args []any
	if len(messages) <= 500 {
		query += ` WHERE message_id IN (?` + strings.Repeat(",?", len(messages)-1) + `)`
		for _, m := range messages {
			args = append(args, m.ID)
		}
	}
	rows, err := d.Query(query+` ORDER BY message_id, seq, id`, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a HumanMessageAttachment
		if err := rows.Scan(&a.ID, &a.MessageID, &a.Seq, &a.Filename, &a.ContentType,
			&a.SizeBytes, &a.StoragePath); err != nil {
			return err
		}
		if m := byID[a.MessageID]; m != nil {
			m.Attachments = append(m.Attachments, &a)
		}
	}
	return rows.Err()
}

// MaxHumanMessagesPage bounds every human-message listing. There is no
// unbounded read of this history: callers page through it with
// ListHumanMessagesPage, so a growing table never grows a single query.
const MaxHumanMessagesPage = 500

// HumanMessageFilter narrows a human-message listing in SQL. Sender matches
// the stable agent id, or for a legacy row without one, its conversation (or
// any conversation that agent owns). Query is a case-insensitive substring
// over sender title/agent/conv, group, subject and body. Unread keeps only
// unread rows; SenderlessGroupPrefix keeps rows with no local sender whose
// group name starts with the prefix (remote operator mail).
type HumanMessageFilter struct {
	Sender                string
	Query                 string
	Unread                bool
	SenderlessGroupPrefix string
	// BeforeID is a keyset cursor: only rows older than it (id < BeforeID).
	// Zero means no cursor. Callers counting a folder's total leave it unset.
	BeforeID int64
}

// humanMessageEffectiveAgent is a row's stable sender id, healing a legacy
// row that only recorded its conversation.
const humanMessageEffectiveAgent = `COALESCE(NULLIF(from_agent, ''),
	(SELECT ac.agent_id FROM agent_conversations ac WHERE ac.conv_id = human_messages.from_conv), '')`

// humanMessageEffectiveTitle is the sender title the dashboard shows: the
// stored snapshot, or for a row stored before the sender had one, its actor's
// spawn-time pending name.
const humanMessageEffectiveTitle = `COALESCE(NULLIF(from_title, ''),
	(SELECT a.pending_name FROM agents a WHERE a.agent_id = ` + humanMessageEffectiveAgent + `), '')`

func (f HumanMessageFilter) where() (string, []any) {
	var clauses []string
	var args []any
	if f.Sender != "" {
		clauses = append(clauses, `(from_agent = ? OR (from_agent = '' AND (from_conv = ? OR `+humanMessageEffectiveAgent+` = ?)))`)
		args = append(args, f.Sender, f.Sender, f.Sender)
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		var ors []string
		for _, col := range []string{humanMessageEffectiveTitle, humanMessageEffectiveAgent, "from_conv", "group_name", "subject", "body"} {
			ors = append(ors, `instr(lower(`+col+`), ?) > 0`)
			args = append(args, q)
		}
		clauses = append(clauses, "("+strings.Join(ors, " OR ")+")")
	}
	if f.Unread {
		clauses = append(clauses, `read_at IS NULL`)
	}
	if f.SenderlessGroupPrefix != "" {
		clauses = append(clauses, `from_conv = '' AND substr(group_name, 1, ?) = ?`)
		args = append(args, len(f.SenderlessGroupPrefix), f.SenderlessGroupPrefix)
	}
	if f.BeforeID > 0 {
		clauses = append(clauses, `id < ?`)
		args = append(args, f.BeforeID)
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func clampHumanMessagesLimit(limit int) int {
	return max(1, min(limit, MaxHumanMessagesPage))
}

// ListHumanMessagesPage returns one newest-first page of the filtered human
// messages. limit is clamped to [1, MaxHumanMessagesPage].
func ListHumanMessagesPage(f HumanMessageFilter, offset, limit int) ([]*HumanMessage, error) {
	where, args := f.where()
	args = append(args, clampHumanMessagesLimit(limit), max(offset, 0))
	return queryHumanMessages(where+` ORDER BY id DESC LIMIT ? OFFSET ?`, args...)
}

// CountHumanMessages counts the filtered human messages.
func CountHumanMessages(f HumanMessageFilter) (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	where, args := f.where()
	var n int
	err = d.QueryRow(`SELECT COUNT(*) FROM human_messages `+where, args...).Scan(&n)
	return n, err
}

// HumanMessagePosition reports a message's zero-based index in the filtered,
// newest-first listing, or -1 when it is not in it.
func HumanMessagePosition(f HumanMessageFilter, id int64) (int, error) {
	d, err := Open()
	if err != nil {
		return -1, err
	}
	where, args := f.where()
	scope := where
	if scope == "" {
		scope = "WHERE 1"
	}
	var present, newer int
	err = d.QueryRow(`SELECT
		COALESCE(SUM(CASE WHEN id = ? THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN id > ? THEN 1 ELSE 0 END), 0)
		FROM human_messages `+scope+` AND id >= ?`, append([]any{id, id}, append(args, id)...)...).Scan(&present, &newer)
	if err != nil || present == 0 {
		return -1, err
	}
	return newer, nil
}

// ListUnreadAndRecentHumanMessages returns, newest first, every unread human
// message plus the newest `recent` ones, capped at limit rows. It is the
// bounded slice the polled dashboard snapshot carries; the full history is
// paged through the mailbox endpoint.
func ListUnreadAndRecentHumanMessages(recent, limit int) ([]*HumanMessage, error) {
	return queryHumanMessages(`WHERE read_at IS NULL
		   OR id IN (SELECT id FROM human_messages ORDER BY id DESC LIMIT ?)
		ORDER BY id DESC LIMIT ?`, recent, clampHumanMessagesLimit(limit))
}

// HumanMessageStats summarizes the human-message history without loading it:
// the row count, the unread count and the newest created_at (zero when empty).
func HumanMessageStats() (total, unread int, lastAt time.Time, err error) {
	d, err := Open()
	if err != nil {
		return 0, 0, time.Time{}, err
	}
	var last dbTimestamp
	err = d.QueryRow(`SELECT COUNT(*), COUNT(*) - COUNT(read_at),
		(SELECT created_at FROM human_messages ORDER BY id DESC LIMIT 1)
		FROM human_messages`).Scan(&total, &unread, &last)
	return total, unread, last.Time(), err
}

// humanMessageCols is the column list scanHumanMessage reads, in order.
const humanMessageCols = `id, from_conv, from_agent, from_title, group_name, subject, body, created_at, read_at,
		       process_run_id, process_node_id, process_command_id, options, recommended, decision, decided_at, action,
		       dismissed_at, dismissed_by, dismiss_reason, option_attachments, file_links`

func scanHumanMessage(row interface{ Scan(...any) error }) (*HumanMessage, error) {
	var m HumanMessage
	var created, readAt, decidedAt, dismissedAt dbTimestamp
	var options, optionAttachments, fileLinks string
	if err := row.Scan(&m.ID, &m.FromConv, &m.FromAgent, &m.FromTitle, &m.GroupName,
		&m.Subject, &m.Body, &created, &readAt, &m.ProcessRunID, &m.ProcessNodeID, &m.ProcessCommandID,
		&options, &m.Recommended, &m.Decision, &decidedAt, &m.Action,
		&dismissedAt, &m.DismissedBy, &m.DismissReason, &optionAttachments, &fileLinks); err != nil {
		return nil, err
	}
	m.CreatedAt = created.Time()
	m.ReadAt = readAt.Time()
	m.DecidedAt = decidedAt.Time()
	m.DismissedAt = dismissedAt.Time()
	if options != "" {
		_ = json.Unmarshal([]byte(options), &m.Options)
	}
	if optionAttachments != "" {
		_ = json.Unmarshal([]byte(optionAttachments), &m.OptionAttachments)
	}
	if fileLinks != "" {
		_ = json.Unmarshal([]byte(fileLinks), &m.FileLinks)
	}
	return &m, nil
}

// encodeOptionAttachments stores the pairs, or an empty string when no option has a picture.
func encodeOptionAttachments(pairs []int) string {
	if !slices.ContainsFunc(pairs, func(at int) bool { return at > 0 }) {
		return ""
	}
	b, _ := json.Marshal(pairs)
	return string(b)
}

func encodeHumanMessageOptions(options []string) string {
	if len(options) == 0 {
		return ""
	}
	b, _ := json.Marshal(options)
	return string(b)
}

// DecideHumanMessage records the operator's pick on a decision and marks
// the message read. Only the first decision counts: it returns false when
// the message is already decided (or is not a decision).
func DecideHumanMessage(id int64, decision string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	now := dbTime(time.Now())
	res, err := d.Exec(`
		UPDATE human_messages
		SET decision = ?, decided_at = ?, read_at = COALESCE(read_at, ?)
		WHERE id = ? AND options != '' AND decision = '' AND dismissed_at IS NULL`, decision, now, now, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Who dismissed a decision.
const (
	HumanDismissedByOperator = "operator"
	HumanDismissedByAgent    = "agent"
)

// IsOpenDecision reports whether m is a decision still waiting on the
// operator: neither answered nor dismissed.
func (m *HumanMessage) IsOpenDecision() bool {
	return m != nil && len(m.Options) > 0 && m.Decision == "" && m.DismissedAt.IsZero()
}

// DismissHumanMessage withdraws an open decision without an answer and marks
// it read. Like an answer, only the first counts: it returns false when the
// message is already answered or dismissed, or is not a decision.
func DismissHumanMessage(id int64, by, reason string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	now := dbTime(time.Now())
	res, err := d.Exec(`UPDATE human_messages
		SET dismissed_at = ?, dismissed_by = ?, dismiss_reason = ?, read_at = COALESCE(read_at, ?)
		WHERE id = ? AND options != '' AND decision = '' AND dismissed_at IS NULL`, now, by, reason, now, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ListOpenDecisionsFrom returns the open decisions agentID put to the
// operator, oldest first. A row from before senders were recorded by agent
// matches on convID.
func ListOpenDecisionsFrom(agentID, convID string) ([]*HumanMessage, error) {
	return queryHumanMessages(`WHERE options != '' AND decision = '' AND dismissed_at IS NULL
		AND ((from_agent != '' AND from_agent = ?) OR (from_agent = '' AND from_conv != '' AND from_conv = ?))
		ORDER BY id`, agentID, convID)
}

// UndecideHumanMessage releases a decision whose pick could not be
// delivered, so the operator can answer again.
func UndecideHumanMessage(id int64) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE human_messages SET decision = '', decided_at = NULL WHERE id = ?`, id)
	return err
}

// ListUndecidedHumanMessages returns the newest decisions still waiting on
// the operator, at most limit.
func ListUndecidedHumanMessages(limit int) ([]*HumanMessage, error) {
	return queryHumanMessages(`WHERE options != '' AND decision = '' AND dismissed_at IS NULL ORDER BY id DESC LIMIT ?`, limit)
}

func queryHumanMessages(tail string, args ...any) ([]*HumanMessage, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`
		SELECT `+humanMessageCols+`
		FROM human_messages
		`+tail, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []*HumanMessage
	for rows.Next() {
		m, err := scanHumanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := attachHumanMessageArtifacts(d, out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetHumanMessage loads one human message by id, or (nil, nil) when no
// row matches — the caller distinguishes "not found" from an error. Used
// by the dashboard reply path to resolve, authoritatively, WHICH agent a
// notification came from (rather than trusting a target the browser
// passes), so a reply can only ever route back to the real sender.
func GetHumanMessage(id int64) (*HumanMessage, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	row := d.QueryRow(`
		SELECT `+humanMessageCols+`
		FROM human_messages
		WHERE id = ?`, id)
	m, err := scanHumanMessage(row)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	}
	m.Attachments, err = ListHumanMessageAttachmentsFor(m.ID)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// CountUnreadHumanMessages returns how many human messages are unread —
// what the dashboard renders as the Messages tab badge.
func CountUnreadHumanMessages() (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM human_messages WHERE read_at IS NULL`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// MarkHumanMessageRead stamps read_at on one message if it is currently
// unread. Idempotent: re-marking an already-read message is a no-op and
// leaves the original read timestamp intact. A non-existent id is also
// a no-op. Returns whether a row was actually transitioned.
func MarkHumanMessageRead(id int64) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(
		`UPDATE human_messages SET read_at = ? WHERE id = ? AND read_at IS NULL`,
		dbTime(time.Now()), id)
	if err != nil {
		return false, fmt.Errorf("mark human message read: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkHumanMessageUnread clears read_at on one message if it is currently
// read — the reader's "mark unread" toggle, the opt-out complement to the
// auto-mark-on-open. Idempotent: re-marking an already-unread message is a
// no-op, and a non-existent id is also a no-op. Returns whether a row was
// actually transitioned.
func MarkHumanMessageUnread(id int64) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(
		`UPDATE human_messages SET read_at = NULL WHERE id = ? AND read_at IS NOT NULL`, id)
	if err != nil {
		return false, fmt.Errorf("mark human message unread: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// MarkAllHumanMessagesRead stamps read_at on every currently-unread
// message and returns how many were transitioned.
func MarkAllHumanMessagesRead() (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(
		`UPDATE human_messages SET read_at = ? WHERE read_at IS NULL`,
		dbTime(time.Now()))
	if err != nil {
		return 0, fmt.Errorf("mark all human messages read: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteReadHumanMessages hard-deletes every message that has been
// marked read — the manual "clear read messages" control on the tab.
// Unread messages and decisions still waiting on the operator are left
// untouched: reading a decision does not answer it. Returns how many rows
// were removed.
func DeleteReadHumanMessages() (int, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(`DELETE FROM human_messages WHERE read_at IS NOT NULL AND NOT (options != '' AND decision = '' AND dismissed_at IS NULL)`)
	if err != nil {
		return 0, fmt.Errorf("delete read human messages: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteReadHumanMessagesWithAttachments atomically captures the exact files
// owned by the rows it deletes. This closes the list/delete race for the
// dashboard clear-read action; filesystem removal happens after commit and an
// agentd reconciler retries any failed removal.
func DeleteReadHumanMessagesWithAttachments() (int, []string, error) {
	return deleteHumanMessagesWithAttachments(
		"read_at IS NOT NULL AND NOT (options != '' AND decision = '' AND dismissed_at IS NULL)",
		"m.read_at IS NOT NULL AND NOT (m.options != '' AND m.decision = '' AND m.dismissed_at IS NULL)", nil)
}

// DeleteHumanMessage hard-deletes a single message by id, regardless of
// its read state — the per-message delete control on the tab, distinct
// from the bulk "clear read" sweep. A non-existent id is a no-op, not an
// error. Returns whether a row was actually removed.
func DeleteHumanMessage(id int64) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`DELETE FROM human_messages WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete human message: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DeleteHumanMessagesWithAttachments is the attachment-aware dashboard delete.
// It returns paths captured in the same transaction as the message deletion.
func DeleteHumanMessagesWithAttachments(ids []int64) (int, []string, error) {
	if len(ids) == 0 {
		return 0, nil, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	idList := "(" + strings.Join(placeholders, ",") + ")"
	return deleteHumanMessagesWithAttachments("id IN "+idList, "m.id IN "+idList, args)
}

// deleteHumanMessagesWithAttachments deletes the human_messages rows matching
// where and returns the storage paths its attachments owned. joinWhere is the
// same predicate written against the `m` alias — human_message_attachments has
// an `id` column of its own, so the attachment join needs the qualified form.
func deleteHumanMessagesWithAttachments(where, joinWhere string, args []any) (int, []string, error) {
	d, err := Open()
	if err != nil {
		return 0, nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(`SELECT a.storage_path
		FROM human_message_attachments a
		JOIN human_messages m ON m.id = a.message_id
		WHERE `+joinWhere, args...)
	if err != nil {
		return 0, nil, fmt.Errorf("list deleted human message attachments: %w", err)
	}
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			_ = rows.Close()
			return 0, nil, err
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, nil, err
	}
	if err := rows.Close(); err != nil {
		return 0, nil, err
	}
	res, err := tx.Exec(`DELETE FROM human_messages WHERE `+where, args...)
	if err != nil {
		return 0, nil, fmt.Errorf("delete human messages with attachments: %w", err)
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, nil, fmt.Errorf("commit delete human messages with attachments: %w", err)
	}
	return int(n), paths, nil
}

// HasHumanMessageForProcessNode reports whether the operator already has a
// message about one step of a process run.
func HasHumanMessageForProcessNode(runID, nodeID string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var n int
	err = d.QueryRow(`SELECT COUNT(*) FROM human_messages WHERE process_run_id = ? AND process_node_id = ?`, runID, nodeID).Scan(&n)
	return n > 0, err
}
