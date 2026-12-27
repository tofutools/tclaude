package db

import (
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

// about brings that to the agents that this import made. What this machine would not take
// from an agent is left out, and stops no import.
func (c *importCtx) about() error {
	for _, in := range c.exp.About {
		agentID, err := c.rcToAgent(in.ConvID)
		if err != nil {
			return fmt.Errorf("import: about %s: %w", in.ConvID, err)
		}
		if !c.createdActors[agentID] {
			continue
		}
		var picture *aboutpic.Pictures
		if len(in.Picture) > 0 {
			if cut, err := aboutpic.Cut(in.Picture); err == nil {
				picture = &cut
			}
		}
		said := &About{Participant: agentID, Text: in.Text, Emoji: in.Emoji, Color: in.Color}
		if said.clean() != nil {
			continue
		}
		if _, err := changeAboutTx(c.tx, agentID, picture, func(a *About) { a.Text, a.Emoji, a.Color = said.Text, said.Emoji, said.Color }); err != nil {
			return fmt.Errorf("import: about %s: %w", in.ConvID, err)
		}
	}
	return nil
}
