package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/tofutools/tclaude/pkg/claude/common/aboutpic"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
)

// What a group's agents say of themselves goes with the group's export, but for their status.
// The operator's own never does: it is not of the group.

func collectAbout(d *sql.DB, convIDs []string) ([]groupexport.About, error) {
	clause, args := inClause(convIDs)
	out, err := queryRows(d, func(s rowScanner) (a groupexport.About, err error) {
		return a, s.Scan(&a.ConvID, &a.Text, &a.Emoji, &a.Color, &a.Picture)
	}, `SELECT ag.current_conv_id, a.about, a.emoji, a.color, i.png
		FROM participant_about a JOIN agents ag ON ag.agent_id = a.agent_id
		LEFT JOIN participant_pictures i ON i.participant = a.participant AND i.size = ?
		WHERE (a.about <> '' OR a.emoji <> '' OR a.picture <> '') AND ag.current_conv_id `+clause+` ORDER BY ag.current_conv_id`,
		append([]any{aboutpic.Large}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("collect about: %w", err)
	}
	return out, nil
}

// importedPictures draws the pictures of an export's agents anew, by conversation. It is done
// before the import holds the database.
func importedPictures(exp *groupexport.Export) map[string]*aboutpic.Pictures {
	out := map[string]*aboutpic.Pictures{}
	for _, in := range aboutInExport(exp) {
		if len(in.Picture) == 0 {
			continue
		}
		if cut, err := aboutpic.Again(context.Background(), in.Picture); err == nil {
			out[in.ConvID] = &cut
		}
	}
	return out
}

// aboutInExport is what the file says of its own members, once each.
func aboutInExport(exp *groupexport.Export) []groupexport.About {
	left := map[string]bool{}
	for _, m := range exp.Members {
		left[m.ConvID] = true
	}
	var out []groupexport.About
	for _, in := range exp.About {
		if left[in.ConvID] {
			left[in.ConvID] = false
			out = append(out, in)
		}
	}
	return out
}

// about brings that to the agents that this import made. What this machine would not take
// from an agent is left out, and stops no import.
func (c *importCtx) about() error {
	for _, in := range aboutInExport(c.exp) {
		agentID, err := c.rcToAgent(in.ConvID)
		if err != nil {
			return fmt.Errorf("import: about %s: %w", in.ConvID, err)
		}
		if !c.createdActors[agentID] {
			continue
		}
		said := &About{Participant: agentID, Text: in.Text, Emoji: in.Emoji, Color: in.Color}
		if said.clean() != nil {
			continue
		}
		if _, err := changeAboutTx(c.tx, agentID, c.pictures[in.ConvID], func(a *About) { a.Text, a.Emoji, a.Color = said.Text, said.Emoji, said.Color }); err != nil {
			return fmt.Errorf("import: about %s: %w", in.ConvID, err)
		}
	}
	return nil
}
