package db

import (
	"fmt"
	"time"
)

const (
	IdempotencyPending   = "pending"
	IdempotencyCompleted = "completed"
)

// abandonedOwner owns a pending record whose operation nobody runs any more: its
// daemon is gone, or its handler panicked. What it did is unknown.
const abandonedOwner = ""

// AgentdIdempotencyRecord is one durable mutating-request outcome.
type AgentdIdempotencyRecord struct {
	RequestKey   string
	Fingerprint  string
	OwnerID      string
	State        string
	Status       int
	HeadersJSON  string
	ResponseBody []byte
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

// ClaimAgentdRequest reserves requestKey for one daemon instance. Claimed is
// true only for the caller that inserted the pending row; all other callers
// receive the existing record and must replay, wait, or report ambiguity.
//
// It also drops expired records, but never a pending one of this same daemon:
// that request still runs, however long it takes. Without its record the answer
// would be lost, and a retry would run the operation again. One that an earlier
// daemon left pending is kept until expiresAt, counted from now, so that a retry
// learns that the outcome is unknown, also when the operation began long ago.
func ClaimAgentdRequest(requestKey, fingerprint, ownerID string, now, expiresAt time.Time) (record AgentdIdempotencyRecord, claimed bool, err error) {
	if requestKey == "" || fingerprint == "" || ownerID == "" {
		return record, false, fmt.Errorf("idempotency key, fingerprint, and owner are required")
	}
	d, err := Open()
	if err != nil {
		return record, false, err
	}
	tx, err := d.Begin()
	if err != nil {
		return record, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE agentd_idempotency SET owner_id = ?, expires_at = ?
		WHERE state = 'pending' AND owner_id NOT IN (?, ?)`,
		abandonedOwner, dbTime(expiresAt), ownerID, abandonedOwner); err != nil {
		return record, false, err
	}
	if _, err := tx.Exec(`DELETE FROM agentd_idempotency
		WHERE expires_at <= ? AND NOT (state = 'pending' AND owner_id = ?)`, dbTime(now), ownerID); err != nil {
		return record, false, err
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO agentd_idempotency
		(request_key, fingerprint, owner_id, state, created_at, expires_at)
		VALUES (?, ?, ?, 'pending', ?, ?)`,
		requestKey, fingerprint, ownerID, dbTime(now), dbTime(expiresAt))
	if err != nil {
		return record, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return record, false, err
	}
	record, err = scanAgentdIdempotency(tx.QueryRow(`SELECT request_key, fingerprint, owner_id,
		state, status, headers_json, response_body, created_at, expires_at
		FROM agentd_idempotency WHERE request_key = ?`, requestKey))
	if err != nil {
		return record, false, err
	}
	if err := tx.Commit(); err != nil {
		return record, false, err
	}
	return record, n == 1, nil
}

// GetAgentdRequest returns a reservation or completed response by key.
func GetAgentdRequest(requestKey string) (AgentdIdempotencyRecord, error) {
	d, err := Open()
	if err != nil {
		return AgentdIdempotencyRecord{}, err
	}
	return scanAgentdIdempotency(d.QueryRow(`SELECT request_key, fingerprint, owner_id,
		state, status, headers_json, response_body, created_at, expires_at
		FROM agentd_idempotency WHERE request_key = ?`, requestKey))
}

// CompleteAgentdRequest atomically turns this daemon instance's pending claim
// into a replayable response, kept until expiresAt. It also takes a claim that
// was declared abandoned meanwhile: the operation did end, and only the request
// that made the claim knows its key and completes it.
func CompleteAgentdRequest(requestKey, ownerID string, status int, headersJSON string, body []byte, expiresAt time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	res, err := d.Exec(`UPDATE agentd_idempotency
		SET state = 'completed', status = ?, headers_json = ?, response_body = ?, expires_at = ?
		WHERE request_key = ? AND owner_id IN (?, ?) AND state = 'pending'`,
		status, headersJSON, body, dbTime(expiresAt), requestKey, ownerID, abandonedOwner)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("idempotency request %q is no longer owned by this daemon", requestKey)
	}
	return nil
}

// AbandonAgentdRequest gives up this daemon's pending claim: the operation ended
// without an answer. Until expiresAt a retry learns that the outcome is unknown.
func AbandonAgentdRequest(requestKey, ownerID string, expiresAt time.Time) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE agentd_idempotency SET owner_id = ?, expires_at = ?
		WHERE request_key = ? AND owner_id = ? AND state = 'pending'`,
		abandonedOwner, dbTime(expiresAt), requestKey, ownerID)
	return err
}

func scanAgentdIdempotency(row rowScanner) (AgentdIdempotencyRecord, error) {
	var record AgentdIdempotencyRecord
	var createdAt, expiresAt dbTimestamp
	if err := row.Scan(&record.RequestKey, &record.Fingerprint, &record.OwnerID,
		&record.State, &record.Status, &record.HeadersJSON, &record.ResponseBody,
		&createdAt, &expiresAt); err != nil {
		return AgentdIdempotencyRecord{}, err
	}
	record.CreatedAt = createdAt.Time()
	record.ExpiresAt = expiresAt.Time()
	return record, nil
}
