package core

import (
	"github.com/tofutools/tclaude/pkg/claude/drawingboard"
)

// TaskboardDrawingRef is a drawing file's reference back to its board, as
// stored (db GroupTaskAttachment.Drawing) and on the wire.
type TaskboardDrawingRef struct {
	Board string `json:"board"`
	// Node is the linked node the board is on (its instance ID), empty for
	// this node's own.
	Node    string `json:"node,omitempty"`
	Version int64  `json:"version"`
	// Elements is the ids the export picked, when there are at most
	// taskboardDrawingRefMaxElements of them; a bigger pick keeps only its
	// count and digest, since the reference rides on every board view.
	Elements     []string `json:"elements,omitempty"`
	ElementCount int      `json:"element_count,omitempty"`
	// Selection is a digest of the picked ids, sorted: what tells two
	// exports of the same part apart from others.
	Selection string            `json:"selection,omitempty"`
	Region    *drawingboard.Box `json:"region,omitempty"`
	// Crop is the part of the board the image shows, for opening the board
	// there.
	Crop drawingboard.Box `json:"crop"`
}

// SameSelection says two references export the same part of the same board.
func (d TaskboardDrawingRef) SameSelection(o TaskboardDrawingRef) bool {
	if d.Board != o.Board || d.Node != o.Node || d.Selection != o.Selection {
		return false
	}
	switch {
	case d.Region == nil || o.Region == nil:
		return d.Region == nil && o.Region == nil
	default:
		return *d.Region == *o.Region
	}
}
