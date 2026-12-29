package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Federation state (schema v230). See migrateV229toV230 and
// pkg/claude/agentd/federation*.go.

// FederationPeer is a remote instance the operator trusts.
const (
	FederationTrustRestricted   = "restricted"
	FederationTrustUnrestricted = "unrestricted"
)

type FederationPeer struct {
	TrustLevel string
	InstanceID string
	PubKey     []byte
	Label      string
	Name       string
	TrustedAt  time.Time
}

// TrustFederationPeer inserts or updates a trusted peer. Re-trusting with a
// different key for the same id is impossible by construction (ids derive
// from keys), so an upsert only refreshes label and name.
func TrustFederationPeer(p FederationPeer) error {
	_, err := TrustFederationPeerPausing(p)
	return err
}

// TrustFederationPeerPausing is TrustFederationPeer, and lists what was paused because it lowered
// the trust.
func TrustFederationPeerPausing(p FederationPeer) ([]PeerSetup, error) {
	if p.TrustLevel == "" {
		p.TrustLevel = FederationTrustRestricted
	}
	if p.TrustLevel != FederationTrustRestricted && p.TrustLevel != FederationTrustUnrestricted {
		return nil, fmt.Errorf("invalid trust level %q", p.TrustLevel)
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	paused, err := lowerPeerTrustTx(tx, p.InstanceID, p.TrustLevel)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO federation_peers(instance_id, pubkey, label, name, trusted_at, trust_level)
 SELECT ?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM federation_identity_rotations WHERE old_instance=? AND state IN ('accepted','revoked','conflict','recovered'))
 ON CONFLICT(instance_id) DO UPDATE SET label=excluded.label, name=excluded.name, trust_level=excluded.trust_level`,
		p.InstanceID, p.PubKey, p.Label, p.Name, dbTime(time.Now()), p.TrustLevel, p.InstanceID)
	if err == nil {
		count, e := res.RowsAffected()
		if e != nil {
			return nil, e
		}
		if count == 0 {
			return nil, fmt.Errorf("identity %s is retired, revoked or conflicted; explicit recovery required", p.InstanceID)
		}
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return nil, fmt.Errorf("label %q is already used by another peer", p.Label)
	}
	if err != nil {
		return nil, err
	}
	return paused, tx.Commit()
}

// UntrustFederationPeer removes a peer, its grants and cached catalog. Returns false when the peer was not trusted.
func UntrustFederationPeer(instanceID string) (bool, error) {
	was, _, err := UntrustFederationPeerPausing(instanceID)
	return was, err
}

// UntrustFederationPeerPausing is UntrustFederationPeer, and lists what of the machine's was
// paused.
func UntrustFederationPeerPausing(instanceID string) (was bool, paused []PeerSetup, err error) {
	d, err := Open()
	if err != nil {
		return false, nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE federation_identity_rotations SET state='revoked',reason='peer untrusted during rotation' WHERE old_instance=? AND state IN ('pending','conflict')`, instanceID); err != nil {
		return false, nil, err
	}
	res, err := tx.Exec(`DELETE FROM federation_peers WHERE instance_id=?`, instanceID)
	if err != nil {
		return false, nil, err
	}
	n, _ := res.RowsAffected()
	// The cron jobs it scheduled here go with it.
	if err := deletePeerCronJobsTx(tx, instanceID); err != nil {
		return false, nil, err
	}
	// What it set up as this node's operator is paused, and what waits to start never does.
	if paused, err = pausePeerSetupsTx(tx, instanceID, true); err != nil {
		return false, nil, err
	}
	for _, q := range []string{
		`DELETE FROM federation_peer_grants WHERE peer=?`,
		`DELETE FROM federation_catalogs WHERE peer=?`,
		`DELETE FROM chat_mutes_there WHERE peer=?`,
		`DELETE FROM chat_mutes_over WHERE peer=?`,
		`UPDATE model_proxy_leases SET revoked=1 WHERE peer=?`,
	} {
		if _, err := tx.Exec(q, instanceID); err != nil {
			return false, nil, err
		}
	}
	if _, err := tx.Exec(`UPDATE federation_enrollments SET retired=1 WHERE peer=?`, instanceID); err != nil {
		return false, nil, err
	}
	if _, err := tx.Exec(`UPDATE model_proxy_launches SET revoked=1 WHERE reference LIKE ?`, "%@"+instanceID); err != nil {
		return false, nil, err
	}
	// Nothing more goes to an untrusted instance.
	if _, err := tx.Exec(`UPDATE federation_outbox SET state=?, last_error=?, updated_at=?
		WHERE to_instance=? AND state IN (?, ?)`,
		FedOutboxRefused, "peer untrusted locally", dbTime(time.Now()), instanceID, FedOutboxQueued, FedOutboxSent); err != nil {
		return false, nil, err
	}
	return n > 0, paused, tx.Commit()
}

// ListFederationPeers returns every trusted peer.
func ListFederationPeers() ([]FederationPeer, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(rows rowScanner) (FederationPeer, error) {
		var p FederationPeer
		var at dbTimestamp
		if err := rows.Scan(&p.InstanceID, &p.PubKey, &p.Label, &p.Name, &at, &p.TrustLevel); err != nil {
			return FederationPeer{}, err
		}
		p.TrustedAt = at.Time()
		return p, nil
	}, `SELECT instance_id, pubkey, label, name, trusted_at, trust_level FROM federation_peers ORDER BY label, instance_id`)
}

// GetFederationPeer returns a trusted peer or nil.
func GetFederationPeer(instanceID string) (*FederationPeer, error) {
	all, err := ListFederationPeers()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].InstanceID == instanceID {
			return &all[i], nil
		}
	}
	return nil, nil
}

// FederationPeerUnrestricted reads local authority afresh at every gate.
func FederationPeerUnrestricted(id string) bool {
	p, err := GetFederationPeer(id)
	return err == nil && p != nil && p.TrustLevel == FederationTrustUnrestricted
}

// PutFederationCatalog caches the latest catalog a peer sent us.
func PutFederationCatalog(peer, payload string, at time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO federation_catalogs(peer, payload, received_at) VALUES(?,?,?)
		ON CONFLICT(peer) DO UPDATE SET payload=excluded.payload, received_at=excluded.received_at`,
		peer, payload, dbTime(at))
	return err
}

// GetFederationCatalog returns the cached catalog payload for peer.
func GetFederationCatalog(peer string) (payload string, receivedAt time.Time, err error) {
	d, err := Open()
	if err != nil {
		return "", time.Time{}, err
	}
	var at dbTimestamp
	err = d.QueryRow(`SELECT payload, received_at FROM federation_catalogs WHERE peer=?`, peer).Scan(&payload, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, nil
	}
	return payload, at.Time(), err
}

// Outbox states.
const (
	FedOutboxQueued   = "queued"   // waiting to be handed to the hub
	FedOutboxSent     = "sent"     // routed by the hub, awaiting the peer's ack
	FedOutboxAccepted = "accepted" // peer acked: delivered to the recipient's inbox
	FedOutboxRefused  = "refused"  // peer acked with a refusal
	FedOutboxExpired  = "expired"  // never acked before expires_at
)

// FederationOutboxRow is one outbound envelope.
type FederationOutboxRow struct {
	EnvelopeID    string
	Kind          string
	ToInstance    string
	ToAgent       string
	ToLabel       string
	FromConv      string
	FromAgent     string
	InReplyTo     string
	Subject       string
	BodyPreview   string
	Sealed        []byte
	State         string
	Attempts      int
	NextAttemptAt time.Time
	LastError     string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	UpdatedAt     time.Time
}

// InsertFederationOutbox queues an envelope.
func InsertFederationOutbox(r FederationOutboxRow, linkIDs ...string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	var tx *sql.Tx
	exec := d.Exec
	if len(linkIDs) > 0 && linkIDs[0] != "" {
		tx, err = d.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		exec = tx.Exec
	}
	now := time.Now()
	_, err = exec(`INSERT INTO federation_outbox(envelope_id, kind, to_instance, to_agent, to_label, from_conv, from_agent,
		in_reply_to, subject, body_preview, sealed, state, attempts, next_attempt_at, last_error, created_at, expires_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,0,?,'',?,?,?)`,
		r.EnvelopeID, r.Kind, r.ToInstance, r.ToAgent, r.ToLabel, r.FromConv, r.FromAgent,
		r.InReplyTo, r.Subject, r.BodyPreview, r.Sealed, FedOutboxQueued, dbTime(now), dbTime(now), dbTime(r.ExpiresAt), dbTime(now))
	if err != nil {
		return err
	}
	if tx != nil {
		if _, err = tx.Exec(`INSERT INTO federation_link_mail(envelope_id,link_id) VALUES(?,?)`, r.EnvelopeID, linkIDs[0]); err != nil {
			return err
		}
		return tx.Commit()
	}
	return nil
}

const fedOutboxCols = `envelope_id, kind, to_instance, to_agent, to_label, from_conv, from_agent, in_reply_to, subject, body_preview,
	sealed, state, attempts, next_attempt_at, last_error, created_at, expires_at, updated_at`

func scanFedOutbox(rows *sql.Rows) ([]FederationOutboxRow, error) {
	defer func() { _ = rows.Close() }()
	var out []FederationOutboxRow
	for rows.Next() {
		var r FederationOutboxRow
		var next, created, exp, upd dbTimestamp
		if err := rows.Scan(&r.EnvelopeID, &r.Kind, &r.ToInstance, &r.ToAgent, &r.ToLabel, &r.FromConv, &r.FromAgent,
			&r.InReplyTo, &r.Subject, &r.BodyPreview, &r.Sealed, &r.State, &r.Attempts, &next, &r.LastError,
			&created, &exp, &upd); err != nil {
			return nil, err
		}
		r.NextAttemptAt, r.CreatedAt, r.ExpiresAt, r.UpdatedAt = next.Time(), created.Time(), exp.Time(), upd.Time()
		out = append(out, r)
	}
	return out, rows.Err()
}

// DueFederationOutbox returns queued/sent rows whose next attempt is due.
func DueFederationOutbox(now time.Time, limit int) ([]FederationOutboxRow, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+fedOutboxCols+` FROM federation_outbox
		WHERE state IN (?, ?) AND next_attempt_at <= ? ORDER BY created_at LIMIT ?`,
		FedOutboxQueued, FedOutboxSent, dbTime(now), limit)
	if err != nil {
		return nil, err
	}
	return scanFedOutbox(rows)
}

// ListFederationOutbox returns the newest rows first.
func ListFederationOutbox(limit int) ([]FederationOutboxRow, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+fedOutboxCols+` FROM federation_outbox ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	return scanFedOutbox(rows)
}

// GetFederationOutbox returns one row or nil.
func GetFederationOutbox(envelopeID string) (*FederationOutboxRow, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT `+fedOutboxCols+` FROM federation_outbox WHERE envelope_id=?`, envelopeID)
	if err != nil {
		return nil, err
	}
	all, err := scanFedOutbox(rows)
	if err != nil || len(all) == 0 {
		return nil, err
	}
	return &all[0], nil
}

// UpdateFederationOutbox records an attempt outcome. attemptInc adds to
// the attempt counter. A late send result or retryable ack must not overwrite
// a settled outcome; updating an already settled row is a successful no-op.
func UpdateFederationOutbox(envelopeID, state string, next time.Time, lastError string, attemptInc int) error {
	if next.IsZero() {
		next = time.Now()
	}
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE federation_outbox SET state=?, next_attempt_at=?, last_error=?, attempts=attempts+?, updated_at=?
		WHERE envelope_id=? AND state IN (?, ?)`, state, dbTime(next), lastError, attemptInc, dbTime(time.Now()), envelopeID, FedOutboxQueued, FedOutboxSent)
	return err
}

// SettleFederationOutbox moves a row to a final state only if it is still
// pending (queued or sent), so a late duplicate ack cannot flip an outcome.
func SettleFederationOutbox(envelopeID, state, lastError string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE federation_outbox SET state=?, last_error=?, updated_at=?
		WHERE envelope_id=? AND state IN (?, ?)`, state, lastError, dbTime(time.Now()), envelopeID, FedOutboxQueued, FedOutboxSent)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// FederationInbound marks an agent_messages row as received from a remote
// instance.
type FederationInbound struct {
	MessageID    int64
	EnvelopeID   string
	FromInstance string
	FromAgent    string
	FromName     string
	ReceivedAt   time.Time
}

// ErrFederationDuplicate is returned when an envelope was already accepted.
var ErrFederationDuplicate = errors.New("federation envelope already delivered")

// FederationEnvelopeSeen reports whether a mail envelope from fromInstance
// was already accepted.
func FederationEnvelopeSeen(fromInstance, envelopeID string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	var n int
	err = d.QueryRow(`SELECT COUNT(*) FROM federation_seen WHERE from_instance=? AND envelope_id=?`, fromInstance, envelopeID).Scan(&n)
	return n > 0, err
}

// InsertFederationInboundMessage atomically records the envelope as seen,
// inserts m bounded like a regular send, and marks it remote. A repeated
// (sender, envelope id) returns ErrFederationDuplicate and writes nothing;
// a full backlog returns *AgentMessageQueueFullError and writes nothing.
func InsertFederationInboundMessage(m *AgentMessage, in FederationInbound, expiresAt time.Time, limit int, attachments []AgentMessageAttachment) (int64, error) {
	return insertFederationInboundMessage(m, in, expiresAt, limit, attachments, 0)
}

// InsertPeerCronMessage delivers one run of a linked peer's cron job as that
// peer's inbound mail. Like local cron it keeps only the latest pending tick
// per recipient: the run replaces the job's earlier still-unread one, so a
// recurring job never fills the recipient's regular backlog by itself.
func InsertPeerCronMessage(m *AgentMessage, in FederationInbound, expiresAt time.Time, limit int, cronJobID int64) (int64, error) {
	if cronJobID <= 0 || m == nil || m.ToConv == "" {
		return 0, fmt.Errorf("invalid peer cron message")
	}
	return insertFederationInboundMessage(m, in, expiresAt, limit, nil, cronJobID)
}

func insertFederationInboundMessage(m *AgentMessage, in FederationInbound, expiresAt time.Time, limit int, attachments []AgentMessageAttachment, cronJobID int64) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if m.ToAgent != "" {
		fenced, err := federationMailFencedTx(tx, m.ToAgent)
		if err != nil {
			return 0, err
		}
		if fenced {
			return 0, ErrFederationMailMoving
		}
		res, err := tx.Exec(`INSERT OR IGNORE INTO federation_agent_mail_deliveries(agent_id,sender_instance,envelope_id,expires_at) VALUES(?,?,?,?)`, m.ToAgent, in.FromInstance, in.EnvelopeID, dbTime(expiresAt))
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrFederationDuplicate
		}
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO federation_seen(from_instance, envelope_id, expires_at) VALUES(?,?,?)`,
		in.FromInstance, in.EnvelopeID, dbTime(expiresAt))
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrFederationDuplicate
	}
	m.RegularSend = true
	if cronJobID > 0 {
		// A peer's tick is a regular send, so an offline member's flush
		// discards its nudge (stamping delivered_at) while it stays unread in
		// the inbox: that one is still pending and is replaced too.
		if _, err := tx.Exec(`DELETE FROM agent_messages
			WHERE id IN (
				SELECT am.id FROM agent_messages am
				JOIN agent_cron_messages cm ON cm.message_id = am.id
				WHERE cm.cron_job_id = ? AND am.to_conv = ?
				  AND (am.delivered_at IS NULL OR am.nudge_discarded_at IS NOT NULL) AND am.read_at IS NULL
				  AND am.nudge_claimed_at IS NULL AND am.nudge_cancelled_at IS NULL
			)`, cronJobID, m.ToConv); err != nil {
			return 0, err
		}
	}
	if limit > 0 {
		pending, err := countUnprocessedRegularMessageBacklog(tx, m)
		if err != nil {
			return 0, err
		}
		if pending >= limit {
			return 0, &AgentMessageQueueFullError{Pending: pending, Limit: limit}
		}
	}
	id, err := insertAgentMessage(tx, m)
	if err != nil {
		return 0, err
	}
	if m.OperatorAuthored {
		if _, err := tx.Exec(`INSERT INTO operator_agent_messages(message_id) VALUES(?)`, id); err != nil {
			return 0, err
		}
	}
	if err := insertAgentMessageAttachments(tx, id, attachments); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT INTO federation_inbound(message_id, envelope_id, from_instance, from_agent, from_name, received_at)
		VALUES(?,?,?,?,?,?)`, id, in.EnvelopeID, in.FromInstance, in.FromAgent, in.FromName, dbTime(time.Now())); err != nil {
		return 0, err
	}
	if cronJobID > 0 {
		if _, err := tx.Exec(`INSERT INTO agent_cron_messages (message_id, cron_job_id) VALUES (?, ?)`, id, cronJobID); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// InsertFederationInboundGroupMessages records one group_mail envelope as
// seen and inserts one message per recipient, atomically. A recipient whose
// regular backlog is at limit is skipped (its id is 0) rather than failing
// the others; if every recipient is skipped nothing is written (not even
// the seen mark, so a resend can still deliver) and the result is
// *AgentMessageQueueFullError. A repeated envelope returns
// ErrFederationDuplicate.
func InsertFederationInboundGroupMessages(msgs []*AgentMessage, in FederationInbound, expiresAt time.Time, limit int) ([]int64, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`INSERT OR IGNORE INTO federation_seen(from_instance, envelope_id, expires_at) VALUES(?,?,?)`,
		in.FromInstance, in.EnvelopeID, dbTime(expiresAt))
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrFederationDuplicate
	}
	ids := make([]int64, len(msgs))
	inserted := 0
	var full *AgentMessageQueueFullError
	for i, m := range msgs {
		m.RegularSend = true
		if limit > 0 {
			pending, err := countUnprocessedRegularMessageBacklog(tx, m)
			if err != nil {
				return nil, err
			}
			if pending >= limit {
				full = &AgentMessageQueueFullError{Pending: pending, Limit: limit}
				continue
			}
		}
		inserted++
		id, err := insertAgentMessage(tx, m)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`INSERT INTO federation_inbound(message_id, envelope_id, from_instance, from_agent, from_name, received_at)
			VALUES(?,?,?,?,?,?)`, id, in.EnvelopeID, in.FromInstance, in.FromAgent, in.FromName, dbTime(time.Now())); err != nil {
			return nil, err
		}
		ids[i] = id
	}
	if inserted == 0 && full != nil {
		return nil, full
	}
	return ids, tx.Commit()
}

// FederationHumanGroup is the group_name snapshot stored on human_messages
// rows that came from a remote operator: it marks the row as remote and
// names the sending instance, which bounds that peer's unread backlog.
func FederationHumanGroup(instanceID string) string { return "federation:" + instanceID }

// InsertFederationInboundHumanMessage atomically records the envelope as
// seen and inserts m into the operator's Messages inbox. m.GroupName must be
// FederationHumanGroup(fromInstance). A repeated (sender, envelope id)
// returns ErrFederationDuplicate; more than unreadLimit unread messages from
// that instance returns *AgentMessageQueueFullError. Either writes nothing.
func InsertFederationInboundHumanMessage(m *HumanMessage, fromInstance, envelopeID string, expiresAt time.Time, unreadLimit int) (int64, error) {
	if m.GroupName != FederationHumanGroup(fromInstance) {
		return 0, errors.New("remote operator message must be filed under its instance")
	}
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`INSERT OR IGNORE INTO federation_seen(from_instance, envelope_id, expires_at) VALUES(?,?,?)`,
		fromInstance, envelopeID, dbTime(expiresAt))
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrFederationDuplicate
	}
	if unreadLimit > 0 {
		var pending int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM human_messages WHERE group_name=? AND from_conv='' AND read_at IS NULL`, m.GroupName).Scan(&pending); err != nil {
			return 0, err
		}
		if pending >= unreadLimit {
			return 0, &AgentMessageQueueFullError{Pending: pending, Limit: unreadLimit}
		}
	}
	id, err := insertHumanMessage(tx, m)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// PruneFederationSeen drops replay-guard rows whose envelopes have expired.
func PruneFederationSeen(now time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"federation_seen", "federation_agent_mail_deliveries", "federation_agent_mail_fences"} {
		if _, err = tx.Exec(`DELETE FROM `+table+` WHERE expires_at < ?`, dbTime(now)); err != nil {
			return err
		}
	}
	// Keep settled results beyond their envelope TTL for duplicate handoffs and receipts.
	if _, err = tx.Exec(`DELETE FROM federation_mail_custody WHERE state IN ('accepted','refused','handoff') AND expires_at < ? AND updated_at < ?`, dbTime(now.Add(-7*24*time.Hour)), dbTime(now.Add(-7*24*time.Hour))); err != nil {
		return err
	}
	return tx.Commit()
}

func scanFedInbound(row *sql.Row) (*FederationInbound, error) {
	var in FederationInbound
	var at dbTimestamp
	err := row.Scan(&in.MessageID, &in.EnvelopeID, &in.FromInstance, &in.FromAgent, &in.FromName, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	in.ReceivedAt = at.Time()
	return &in, nil
}

// FederationInboundByEnvelope returns the inbound marker for a sender's
// envelope id, or nil (also when the message has since been deleted).
func FederationInboundByEnvelope(fromInstance, envelopeID string) (*FederationInbound, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return scanFedInbound(d.QueryRow(`SELECT message_id, envelope_id, from_instance, from_agent, from_name, received_at
		FROM federation_inbound WHERE from_instance=? AND envelope_id=?`, fromInstance, envelopeID))
}

// FederationInboundForMessage returns the inbound marker for a message id,
// or nil when the message is local.
func FederationInboundForMessage(messageID int64) (*FederationInbound, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return scanFedInbound(d.QueryRow(`SELECT message_id, envelope_id, from_instance, from_agent, from_name, received_at
		FROM federation_inbound WHERE message_id=?`, messageID))
}

// Federation spawn request statuses.
const (
	FedSpawnPending = "pending"
	// FedSpawnLaunching is held by one approve call while it spawns, so a
	// concurrent approve or deny cannot also act on the request.
	FedSpawnLaunching = "launching"
	FedSpawnApproved  = "approved"
	FedSpawnDenied    = "denied"
	// FedSpawnQueued waits in the capacity spawn queue. It holds no capacity
	// reservation and needs no decision until the queue promotes it to pending.
	FedSpawnQueued = "queued"
)

// FederationSpawnRequest is a spawn request a peer sent into an exported
// group, waiting for (or decided by) the local operator.
type FederationSpawnRequest struct {
	Profile          string
	Credentials      string
	ModelLease       string
	PlacementVersion int
	Requirements     string
	ID               int64
	FromInstance     string
	EnvelopeID       string
	FromAgent        string
	FromName         string
	GroupID          int64
	GroupName        string
	Name             string
	Role             string
	Brief            string
	Status           string
	ResultAgent      string
	Reason           string
	CreatedAt        time.Time
	ExpiresAt        time.Time
	DecidedAt        time.Time
	LaunchLabel      string
	LaunchStartedAt  time.Time
	Automatic        bool
	NoticeSent       bool
	ResultSent       bool
	// Overrides are the launch settings the requester chose (peer-view spawn);
	// the receiver checks them against the peer's grant on accept and launch.
	Overrides FederationSpawnOverrides
	// Chat is where the brief is to stand in the chat, nil for nowhere, and ChatResult what became
	// of that at the last launch, nil before one.
	Chat       *proto.SpawnChatPlace
	ChatResult *proto.SpawnChatResult
}

// FederationSpawnOverrides are requester-chosen launch settings carried by a
// remote spawn request. Empty fields leave the receiver's policy in charge.
type FederationSpawnOverrides struct {
	Cwd     string `json:"cwd,omitempty"`
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	// Roles replaces the launch's role set (profile and group defaults).
	Roles []string `json:"roles,omitempty"`
	// SandboxProfile adds an explicit sandbox profile tier.
	SandboxProfile string `json:"sandbox_profile,omitempty"`
	// Launch carries further spawn request settings by their wire key
	// (agentd's fedSpawnLaunchKeys), laid over the launch as sent.
	Launch map[string]json.RawMessage `json:"launch,omitempty"`
}

// Empty reports whether no override is set.
func (o FederationSpawnOverrides) Empty() bool {
	return o.Cwd == "" && o.Harness == "" && o.Model == "" && o.Effort == "" && len(o.Roles) == 0 && o.SandboxProfile == "" && len(o.Launch) == 0
}

func (o FederationSpawnOverrides) dbValue() string {
	if o.Empty() {
		return ""
	}
	raw, _ := json.Marshal(o)
	return string(raw)
}

// Expired reports whether a pending or queued request has passed its expiry.
func (r *FederationSpawnRequest) Expired(now time.Time) bool {
	return (r.Status == FedSpawnPending || r.Status == FedSpawnQueued) && now.After(r.ExpiresAt)
}

// InsertFederationSpawnRequest records a pending request. A repeated
// (sender, envelope id) returns ErrFederationDuplicate; more than
// pendingLimit live pending requests from the sender returns
// *AgentMessageQueueFullError. Either writes nothing.
func InsertFederationSpawnRequest(r *FederationSpawnRequest, pendingLimit int) (int64, error) {
	d, err := Open()
	if err != nil {
		return 0, err
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	id, err := insertFederationSpawnRequestTx(tx, r, FedSpawnPending, pendingLimit)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// insertFederationSpawnRequestTx is InsertFederationSpawnRequest's body,
// inserting with status. Queued requests count toward the sender's limit.
func insertFederationSpawnRequestTx(tx *sql.Tx, r *FederationSpawnRequest, status string, pendingLimit int) (int64, error) {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM federation_spawn_requests WHERE from_instance=? AND envelope_id=?`,
		r.FromInstance, r.EnvelopeID).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, ErrFederationDuplicate
	}
	if pendingLimit > 0 {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM federation_spawn_requests WHERE from_instance=? AND status IN (?,?) AND expires_at>=?`,
			r.FromInstance, FedSpawnPending, FedSpawnQueued, dbTime(time.Now())).Scan(&n); err != nil {
			return 0, err
		}
		if n >= pendingLimit {
			return 0, &AgentMessageQueueFullError{Pending: n, Limit: pendingLimit}
		}
	}
	chat, err := fedSpawnChatValue(r.Chat)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	res, err := tx.Exec(`INSERT INTO federation_spawn_requests
		(from_instance, envelope_id, from_agent, from_name, group_id, group_name, name, role, brief, status, created_at, expires_at, placement_version, requirements, credentials, model_lease, requested_profile, launch_overrides, chat)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.FromInstance, r.EnvelopeID, r.FromAgent, r.FromName, r.GroupID, r.GroupName, r.Name, r.Role, r.Brief,
		status, dbTime(now), dbTime(r.ExpiresAt), r.PlacementVersion, r.Requirements, r.Credentials, r.ModelLease, r.Profile, r.Overrides.dbValue(), chat)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// PromoteQueuedFederationSpawnRequest moves a queued request to pending, where
// it reserves capacity and waits for its (automatic or human) decision.
// False when it no longer waits in the queue.
func PromoteQueuedFederationSpawnRequest(id int64) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE federation_spawn_requests SET status=? WHERE id=? AND status=?`, FedSpawnPending, id, FedSpawnQueued)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

const fedSpawnColumns = `id, from_instance, envelope_id, from_agent, from_name, group_id, group_name, name, role, brief,
	status, result_agent, reason, created_at, expires_at, decided_at, launch_label, launch_started_at, automatic, notice_sent, result_sent, placement_version, requirements, credentials, model_lease, requested_profile, launch_overrides, chat, chat_result`

func scanFedSpawn(scan func(...any) error) (*FederationSpawnRequest, error) {
	var r FederationSpawnRequest
	var created, expires, decided, started dbTimestamp
	var overrides, chat, chatResult string
	if err := scan(&r.ID, &r.FromInstance, &r.EnvelopeID, &r.FromAgent, &r.FromName, &r.GroupID, &r.GroupName,
		&r.Name, &r.Role, &r.Brief, &r.Status, &r.ResultAgent, &r.Reason, &created, &expires, &decided, &r.LaunchLabel, &started, &r.Automatic, &r.NoticeSent, &r.ResultSent, &r.PlacementVersion, &r.Requirements, &r.Credentials, &r.ModelLease, &r.Profile, &overrides, &chat, &chatResult); err != nil {
		return nil, err
	}
	if overrides != "" {
		if err := json.Unmarshal([]byte(overrides), &r.Overrides); err != nil {
			return nil, fmt.Errorf("spawn request %d launch overrides: %w", r.ID, err)
		}
	}
	var err error
	if r.Chat, err = parseFedSpawnChat[proto.SpawnChatPlace](chat); err == nil {
		r.ChatResult, err = parseFedSpawnChat[proto.SpawnChatResult](chatResult)
	}
	if err != nil {
		return nil, fmt.Errorf("spawn request %d chat: %w", r.ID, err)
	}
	r.CreatedAt, r.ExpiresAt, r.DecidedAt = created.Time(), expires.Time(), decided.Time()
	r.LaunchStartedAt = started.Time()
	return &r, nil
}

func fedSpawnChatValue[T any](v *T) (string, error) {
	if v == nil {
		return "", nil
	}
	raw, err := json.Marshal(v)
	return string(raw), err
}

func parseFedSpawnChat[T any](stored string) (*T, error) {
	if stored == "" {
		return nil, nil
	}
	v := new(T)
	return v, json.Unmarshal([]byte(stored), v)
}

// SetFederationSpawnChatResult keeps what became of the thread that a request asked for.
func SetFederationSpawnChatResult(id int64, result proto.SpawnChatResult) error {
	stored, err := fedSpawnChatValue(&result)
	if err != nil {
		return err
	}
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE federation_spawn_requests SET chat_result=? WHERE id=?`, stored, id)
	return err
}

// GetFederationSpawnRequest returns one request, or nil.
func GetFederationSpawnRequest(id int64) (*FederationSpawnRequest, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	r, err := scanFedSpawn(d.QueryRow(`SELECT `+fedSpawnColumns+` FROM federation_spawn_requests WHERE id=?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// ListFederationSpawnRequests returns requests newest first.
func ListFederationSpawnRequests(limit int) ([]*FederationSpawnRequest, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(rows rowScanner) (*FederationSpawnRequest, error) {
		r, err := scanFedSpawn(rows.Scan)
		if err != nil {
			return nil, err
		}
		return r, nil
	}, `SELECT `+fedSpawnColumns+` FROM federation_spawn_requests ORDER BY id DESC LIMIT ?`, limit)
}

// DecideFederationSpawnRequest moves a request from status `from` to
// status. It reports false when the request was no longer in `from`, so two
// concurrent decisions cannot both win.
func DecideFederationSpawnRequest(id int64, from, status, resultAgent, reason string) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`UPDATE federation_spawn_requests SET status=?, result_agent=?, reason=?, decided_at=?, notice_sent=0
		WHERE id=? AND status=?`, status, resultAgent, reason, dbTime(time.Now()), id, from)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// MarkFederationEnvelopeSeen records (sender, envelope id) in the replay
// guard and reports whether it was new.
func MarkFederationEnvelopeSeen(fromInstance, envelopeID string, expiresAt time.Time) (bool, error) {
	d, err := Open()
	if err != nil {
		return false, err
	}
	res, err := d.Exec(`INSERT OR IGNORE INTO federation_seen(from_instance, envelope_id, expires_at) VALUES(?,?,?)`,
		fromInstance, envelopeID, dbTime(expiresAt))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SpawnQueuePeerUnlinked is why a spawn of a machine that was unlinked did not launch.
const SpawnQueuePeerUnlinked = "the requesting machine was unlinked while the spawn waited"

// SpawnQueuePeerRestricted is why a spawn of a machine whose trust was lowered did not launch.
const SpawnQueuePeerRestricted = "the requesting machine lost its unrestricted trust while the spawn waited"

// deletePeerCronJobsTx removes the cron jobs a linked peer scheduled here.
// A sparse database with no cron subsystem has none.
func deletePeerCronJobsTx(tx *sql.Tx, instanceID string) error {
	if ok, err := txTableExists(tx, "agent_cron_jobs"); err != nil || !ok {
		return err
	}
	_, err := tx.Exec(`DELETE FROM agent_cron_jobs WHERE owner_peer=?`, instanceID)
	return err
}
