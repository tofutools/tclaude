package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/boardopts"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// TaskboardColumnSlugs are g's custom column slugs, in order.
func TaskboardColumnSlugs(groupID int64) ([]string, error) {
	cols, err := db.ListGroupTaskColumns(groupID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(cols))
	for _, c := range cols {
		out = append(out, c.Slug)
	}
	return out, nil
}

// TaskboardOptions reads a board's stored options, dropping what names a
// column the board no longer has. A document that does not parse (written
// by a newer tclaude, say) reads as no options, so the board falls back to
// the inherited behaviour rather than failing every read.
func TaskboardOptions(groupID int64) (db.GroupTaskboardOptions, boardopts.Options, []string, error) {
	row, err := db.GetGroupTaskboardOptions(groupID)
	if err != nil {
		return row, boardopts.Options{}, nil, err
	}
	cols, err := TaskboardColumnSlugs(groupID)
	if err != nil {
		return row, boardopts.Options{}, nil, err
	}
	o, err := boardopts.Parse(row.Options)
	if err != nil {
		return row, boardopts.Options{}, cols, nil
	}
	o.Prune(cols)
	return row, o, cols, nil
}
