package db

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ConvTranscriptFacts is what the transcript follower learned from one
// conversation's transcript that hook handling needs. Hooks read these and
// never the transcript itself (see migrateV353toV354); a fact the follower
// has not recorded yet is simply absent.
type ConvTranscriptFacts struct {
	ConvID string
	// ContinuesFrom lists, space-separated in file order, the convs whose
	// entries this transcript carries under its own conv-id (an entry with
	// session_id=<other> and sessionId=<this>): in-process conversation
	// rotations, such as Claude Code's /remote-control handoff or /branch.
	// A chain A→B→C copies A's entries and B's into C, so C lists both, and
	// a session tracking B admits C. Capped at MaxContinuesFrom.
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
//
// Several followers can fold the same file (agentd's monitor, shared
// lookups, `tclaude conv watch` in another process), so an older fold can
// land after a newer one and move the offsets back briefly. That is benign:
// a hold may take a lower offset (at worst a spurious reminder) and a settle
// waits for the next fold.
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

// MaxContinuesFrom caps ConvTranscriptFacts.ContinuesFrom.
const MaxContinuesFrom = 64

// ContinuesFromConv reports whether this transcript carries entries copied
// from conv (ConvTranscriptFacts.ContinuesFrom).
func (f *ConvTranscriptFacts) ContinuesFromConv(conv string) bool {
	if conv == "" {
		return false
	}
	for _, c := range strings.Fields(f.ContinuesFrom) {
		if c == conv {
			return true
		}
	}
	return false
}

// AddContinuesFrom records conv in ContinuesFrom, once, up to the cap.
func (f *ConvTranscriptFacts) AddContinuesFrom(conv string) {
	if conv == "" || strings.ContainsAny(conv, " \t\n") || f.ContinuesFromConv(conv) {
		return
	}
	if strings.Count(f.ContinuesFrom, " ")+1 >= MaxContinuesFrom && f.ContinuesFrom != "" {
		return
	}
	if f.ContinuesFrom == "" {
		f.ContinuesFrom = conv
	} else {
		f.ContinuesFrom += " " + conv
	}
}
