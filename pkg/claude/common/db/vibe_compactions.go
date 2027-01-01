package db

import "fmt"

// NoteVibeCompactions records that a Vibe conversation has been compacted
// count times so far and reports whether that is more than when it was last
// noted. Of several callers with the same news only one hears true. The first
// note of a conversation is only where counting starts: what it went through
// before, as a copy or in a pane without tclaude, is not news. Several
// compactions between two notes are one piece of news. The highest count stays,
// so a hook that comes late with an older one changes nothing.
func NoteVibeCompactions(convID string, count int) (bool, error) {
	if count < 0 {
		return false, fmt.Errorf("vibe conversation %s: %d compactions", convID, count)
	}
	d, err := Open()
	if err != nil {
		return false, err
	}
	changed := func(query string, args ...any) (bool, error) {
		res, err := d.Exec(query, args...)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		return n > 0, err
	}
	if first, err := changed(`INSERT INTO vibe_compactions (conv_id, seen) VALUES (?, ?) ON CONFLICT (conv_id) DO NOTHING`, convID, count); err != nil || first {
		return false, err
	}
	return changed(`UPDATE vibe_compactions SET seen = ? WHERE conv_id = ? AND seen < ?`, count, convID, count)
}
