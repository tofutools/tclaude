package harness

import (
	"log/slog"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// syncColdConvIndex mirrors the listing into tclaude's conv_index cache and
// overlays the two tclaude-owned columns onto the returned entries: the archived flag and
// the custom title (Gemini has no title store, so a tclaude rename lives only
// here). Upsert-only, for the reason Copilot's sync gives: GEMINI_CLI_HOME can
// be repointed, and evicting rows the current home does not mention would
// destroy tclaude state for conversations under another home.
func syncColdConvIndex(harness string, entries []convops.SessionEntry) {
	if len(entries) == 0 {
		return
	}
	cached := map[string]*db.ConvIndexRow{}
	if rows, err := db.ListAllConvIndex(); err != nil {
		slog.Warn("conv_index unreadable; tclaude titles and archived state unavailable",
			"harness", harness, "error", err)
	} else {
		for _, row := range rows {
			if row.Harness == harness {
				cached[row.ConvID] = row
			}
		}
	}
	for i := range entries {
		row := cached[entries[i].SessionID]
		if row != nil {
			entries[i].CustomTitle = row.CustomTitle
			if !row.ArchivedAt.IsZero() {
				entries[i].ArchivedAt = row.ArchivedAt.UTC().Format(time.RFC3339)
			}
		}
		// The cold-scan upsert never writes custom_title or the branch
		// columns on an existing row: the title overlay is the ONLY copy of
		// a local title, and writing back the value read above would undo
		// a rename that landed in between. Branches are observed by hooks.
		if err := db.UpsertConvIndexColdScan(coldEntryDBRow(harness, entries[i])); err != nil {
			slog.Warn("conv_index upsert failed",
				"conv", entries[i].SessionID, "harness", harness, "error", err)
		}
	}
}

// coldEntryDBRow projects a listing entry onto the cache row. ArchivedAt is
// absent on purpose: SetConvIndexArchived owns that column.
func coldEntryDBRow(harness string, entry convops.SessionEntry) *db.ConvIndexRow {
	return &db.ConvIndexRow{
		ConvID:       entry.SessionID,
		ProjectDir:   entry.ProjectPath,
		FullPath:     entry.FullPath,
		FileMtime:    entry.FileMtime,
		FileSize:     entry.FileSize,
		FirstPrompt:  entry.FirstPrompt,
		Summary:      entry.Summary,
		CustomTitle:  entry.CustomTitle,
		MessageCount: entry.MessageCount,
		Created:      entry.Created,
		Modified:     entry.Modified,
		ProjectPath:  entry.ProjectPath,
		IndexedAt:    time.Now(),
		Harness:      harness,
	}
}
