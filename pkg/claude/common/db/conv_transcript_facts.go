package db

import (
	"database/sql"
	"errors"
	"time"
)

// ConvTranscriptFacts is what the transcript follower learned from one
// conversation's transcript that hook handling needs. Hooks read these and
// never the transcript itself (see migrateV353toV354); a fact the follower
// has not recorded yet is simply absent.
type ConvTranscriptFacts struct {
	ConvID string
	// ContinuesFrom is the conv whose entries this transcript carries under
	// its own conv-id (an entry with session_id=<other> and
	// sessionId=<this>): an in-process conversation rotation, such as
	// Claude Code's /remote-control handoff or /branch. First one wins.
	ContinuesFrom string
	// DerivedFrom and DerivedBackground come from Claude Code's
	// `derived-from` record. DerivedBackground means the conversation was
	// copied into a separate background session (/fork), and DerivedFrom
	// names the conv it was copied from.
	DerivedFrom       string
	DerivedBackground bool
	// AgentName is the first `agent-name` record's name.
	AgentName string
	// CompactBoundaryOffset is the byte offset where the last main-thread
	// compact_boundary record starts, or -1 when there is none.
	CompactBoundaryOffset int64
	// FoldedOffset is how many bytes of the transcript the follower has
	// folded into these facts.
	FoldedOffset int64
	// LastRecordAt is the latest record timestamp folded so far.
	LastRecordAt time.Time
}

// UpsertConvTranscriptFacts records the follower's current facts for a
// conversation, replacing what it recorded before.
func UpsertConvTranscriptFacts(f ConvTranscriptFacts) error {
	if f.ConvID == "" {
		return nil
	}
	d, err := Open()
	if err != nil {
		return err
	}
	derivedBackground := 0
	if f.DerivedBackground {
		derivedBackground = 1
	}
	_, err = d.Exec(`INSERT INTO conv_transcript_facts
		(conv_id, continues_from, derived_from, derived_background, agent_name,
		 compact_boundary_offset, folded_offset, last_record_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(conv_id) DO UPDATE SET
			continues_from = excluded.continues_from,
			derived_from = excluded.derived_from,
			derived_background = excluded.derived_background,
			agent_name = excluded.agent_name,
			compact_boundary_offset = excluded.compact_boundary_offset,
			folded_offset = excluded.folded_offset,
			last_record_at = excluded.last_record_at,
			updated_at = excluded.updated_at`,
		f.ConvID, f.ContinuesFrom, f.DerivedFrom, derivedBackground, f.AgentName,
		f.CompactBoundaryOffset, f.FoldedOffset, unixNanoOrZero(f.LastRecordAt), time.Now().UnixNano())
	return err
}

// GetConvTranscriptFacts returns what the follower recorded for convID, or
// nil when it has recorded nothing yet.
func GetConvTranscriptFacts(convID string) (*ConvTranscriptFacts, error) {
	if convID == "" {
		return nil, nil
	}
	d, err := Open()
	if err != nil {
		return nil, err
	}
	f := ConvTranscriptFacts{ConvID: convID}
	var derivedBackground int
	var lastRecordAt int64
	err = d.QueryRow(`SELECT continues_from, derived_from, derived_background, agent_name,
		compact_boundary_offset, folded_offset, last_record_at
		FROM conv_transcript_facts WHERE conv_id = ?`, convID).Scan(
		&f.ContinuesFrom, &f.DerivedFrom, &derivedBackground, &f.AgentName,
		&f.CompactBoundaryOffset, &f.FoldedOffset, &lastRecordAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.DerivedBackground = derivedBackground == 1
	if lastRecordAt != 0 {
		f.LastRecordAt = time.Unix(0, lastRecordAt).UTC()
	}
	return &f, nil
}

// DeleteConvTranscriptFacts forgets a conversation's facts, as when its
// transcript is gone.
func DeleteConvTranscriptFacts(convID string) error {
	d, err := Open()
	if err != nil {
		return err
	}
	_, err = d.Exec(`DELETE FROM conv_transcript_facts WHERE conv_id = ?`, convID)
	return err
}

func unixNanoOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}
