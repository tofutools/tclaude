package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

type TaskboardColumnView struct {
	Slug  string `json:"slug"`
	Label string `json:"label"`
	// State is hidden or cordoned; absent for shown (tk_bf5d2b02).
	State string `json:"state,omitempty"`
}

func TaskboardColumnViews(g *db.AgentGroup) ([]TaskboardColumnView, error) {
	cols, err := db.ListGroupTaskColumns(g.ID)
	if err != nil {
		return nil, err
	}
	states, err := db.ListGroupTaskColumnStates(g.ID)
	if err != nil {
		return nil, err
	}
	out := make([]TaskboardColumnView, 0, len(cols))
	for _, c := range cols {
		out = append(out, TaskboardColumnView{Slug: c.Slug, Label: c.Label, State: states[c.Slug]})
	}
	return out, nil
}
