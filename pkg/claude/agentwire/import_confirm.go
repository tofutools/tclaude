package agentwire

import (
	"fmt"
	"io"
)

// importConfirm is a preview's confirm list, as the daemon reports it.
type importConfirm struct {
	Digest  string `json:"digest"`
	CanKeep bool   `json:"can_keep"`
	Items   []struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Label   string `json:"label"`
		Gives   string `json:"gives"`
		Default bool   `json:"default"`
	} `json:"items"`
	Warnings []string `json:"warnings"`
}

func (c *importConfirm) print(out io.Writer) {
	if c == nil || len(c.Items) == 0 {
		return
	}
	fmt.Fprintf(out, "\nElevated items in this file (* would start ticked in the dashboard):\n")
	for _, item := range c.Items {
		tick := " "
		if item.Default {
			tick = "*"
		}
		fmt.Fprintf(out, "  %s %s  (%s)\n      %s\n", tick, Shown(item.ID), Shown(item.Label), Shown(item.Gives))
	}
	if !c.CanKeep {
		fmt.Fprintln(out, "Only a human on this node can keep these; this caller keeps none.")
		return
	}
	fmt.Fprintf(out, "Keep them with --keep-defaults, --keep <id> or --keep-all, plus --keep-digest %s\n", c.Digest)
}

// ImportOutcome is what became of a file's elevated items.
type ImportOutcome struct {
	Kept    []string       `json:"kept,omitempty"`
	Dropped []string       `json:"dropped,omitempty"`
	Confirm *importConfirm `json:"confirm,omitempty"`
}

func (o ImportOutcome) Print(out io.Writer) {
	for _, item := range o.Kept {
		fmt.Fprintf(out, "  kept: %s\n", item)
	}
	for _, item := range o.Dropped {
		fmt.Fprintf(out, "  dropped: %s\n", item)
	}
}
