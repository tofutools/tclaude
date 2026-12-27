package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/process/model"
)

// Amending a run (tk_e2fa2bd0 3c): the run gets its own copy of its template,
// changed only where the run has not been yet.
//
// A node of the template's own graph has STARTED once any prepared node of it
// (its compound stages, gate votes and subprocess body included) has left
// pending. An amendment may add, remove, change and reroute steps that have
// not started, reroute a started step none of whose ways out has settled yet
// (insert a step after the one being worked on), and change template-level
// settings. Every started step otherwise stays exactly as it was, which is
// what lets the checkpoint carry over by node id. To change a started step, send the run back to
// before it or park it first.
//
// An amendment never adds or changes a program step or a subprocess: host
// programs run under the profiles the run was started with, and a subprocess
// pulls in another template.

// ErrAmendmentRefused refuses an amendment the run cannot take.
var ErrAmendmentRefused = errors.New("process run amendment refused")

// AmendSummary is an amendment's change to the run's template, by authored
// step id, sorted.
type AmendSummary struct {
	Added    []string `json:"added,omitempty"`
	Removed  []string `json:"removed,omitempty"`
	Changed  []string `json:"changed,omitempty"`
	Rerouted []string `json:"rerouted,omitempty"`
	Settings bool     `json:"settings,omitempty"`
	// Workers are the prepared nodes whose spawned performer the amendment decides
	// (decidedWorkers).
	Workers []string `json:"workers,omitempty"`
}

// Empty reports whether the amendment changes nothing.
func (s AmendSummary) Empty() bool {
	return len(s.Added)+len(s.Removed)+len(s.Changed)+len(s.Rerouted) == 0 && !s.Settings
}

// sameJSON compares two values by their JSON form, so an empty list or map
// and an absent one (as a YAML round trip may give) count as the same.
func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	empty := func(raw []byte) bool { v := string(raw); return v == "null" || v == "{}" || v == "[]" }
	return errX == nil && errY == nil && (string(x) == string(y) || (empty(x) && empty(y)))
}

// DiffTemplates summarises how amended differs from current, by step.
func DiffTemplates(current, amended *model.Template) AmendSummary {
	var s AmendSummary
	for id, node := range amended.Nodes {
		old, ok := current.Nodes[id]
		switch {
		case !ok:
			s.Added = append(s.Added, id)
		default:
			oldNext, newNext := old.Next, node.Next
			old.Next, node.Next = nil, nil
			if !sameJSON(old, node) {
				s.Changed = append(s.Changed, id)
			}
			if !sameJSON(oldNext, newNext) {
				s.Rerouted = append(s.Rerouted, id)
			}
		}
	}
	for id := range current.Nodes {
		if _, ok := amended.Nodes[id]; !ok {
			s.Removed = append(s.Removed, id)
		}
	}
	// Where the editor drew the steps is not a change to the run.
	a, b := *current, *amended
	a.Nodes, b.Nodes = nil, nil
	a.Layout, b.Layout = nil, nil
	s.Settings = !sameJSON(a, b)
	for _, list := range [][]string{s.Added, s.Removed, s.Changed, s.Rerouted} {
		slices.Sort(list)
	}
	return s
}

// authoredSteps maps every prepared node to the authored step it belongs to: a stage to its
// task, a vote and the tally to their gate, the body of a subprocess to the subprocess. Ids do
// not say it, as an authored one may have dots too.
func (d *Definition) authoredSteps() map[string]string {
	gateOf := map[int]string{}
	for id, tally := range d.gates {
		gateOf[tally] = id
		for _, voter := range d.nodes[tally].voters {
			gateOf[voter] = id
		}
	}
	out := make(map[string]string, len(d.nodes))
	for index, node := range d.nodes {
		for d.nodes[index].parent >= 0 || d.nodes[index].scope >= 0 {
			if d.nodes[index].parent >= 0 {
				index = d.nodes[index].parent
			} else {
				index = d.nodes[index].scope
			}
		}
		out[node.id] = d.nodes[index].id
		if gate, ok := gateOf[index]; ok {
			out[node.id] = gate
		}
	}
	return out
}

// SpawnProfiles is the spawn profile of every agent step that may have a performer spawned, by
// prepared node id; "" is the default profile of the run's group.
func (d *Definition) SpawnProfiles() map[string]string {
	out := map[string]string{}
	for id, agent := range d.SpawningSteps() {
		_, out[id] = agent.Fallback()
	}
	return out
}

// SpawningSteps is every agent step that may have a performer spawned, by prepared node id.
func (d *Definition) SpawningSteps() map[string]*AgentCommand {
	out := map[string]*AgentCommand{}
	for _, node := range d.nodes {
		agent := node.agent
		if node.check != nil {
			agent = node.check.agent
		}
		if agent == nil {
			continue
		}
		if action, _ := agent.Fallback(); action == model.FallbackSpawn {
			out[node.id] = agent
		}
	}
	return out
}

// decidedWorkers are the nodes of newDef whose spawned performer the amendment decides: those of
// the steps it adds or changes, and those that it gives another fallback by the settings.
func decidedWorkers(s AmendSummary, oldDef, newDef *Definition) []string {
	var out []string
	was, steps := oldDef.SpawnProfiles(), newDef.authoredSteps()
	for id, profile := range newDef.SpawnProfiles() {
		old, had := was[id]
		if !had || old != profile || slices.Contains(s.Added, steps[id]) || slices.Contains(s.Changed, steps[id]) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// StartedSteps are the authored steps of a run that have started.
func (d *Definition) StartedSteps(checkpoint Checkpoint) map[string]bool {
	started, steps := map[string]bool{}, d.authoredSteps()
	for id, status := range checkpoint.Nodes {
		if status != NodePending {
			started[steps[id]] = true
		}
	}
	return started
}

// ReroutableSteps are the started steps an amendment may still reroute: none
// of their ways out has settled yet.
func (d *Definition) ReroutableSteps(checkpoint Checkpoint) map[string]bool {
	out, steps := map[string]bool{}, d.authoredSteps()
	settled := map[string]bool{}
	for from, outcomes := range checkpoint.Edges {
		for _, disposition := range outcomes {
			if disposition != EdgeUnresolved {
				settled[steps[from]] = true
			}
		}
	}
	for id := range d.StartedSteps(checkpoint) {
		if !settled[id] {
			out[id] = true
		}
	}
	return out
}

// Amend carries a running run's checkpoint over to its amended template. It
// returns the new checkpoint and what changed, or ErrAmendmentRefused saying
// why the run cannot take the amendment.
func Amend(checkpoint Checkpoint, oldDef *Definition, current, amended *model.Template, newDef *Definition) (Checkpoint, AmendSummary, error) {
	refuse := func(format string, args ...any) (Checkpoint, AmendSummary, error) {
		return Checkpoint{}, AmendSummary{}, fmt.Errorf("%w: %s", ErrAmendmentRefused, fmt.Sprintf(format, args...))
	}
	if checkpoint.Status != RunRunning || doomed(checkpoint) {
		return refuse("the run is not running")
	}
	if amended.ID != current.ID || amended.Start != current.Start {
		return refuse("an amendment keeps the template's id and start")
	}
	if !sameJSON(amended.Params, current.Params) {
		return refuse("an amendment keeps the run's params")
	}
	summary := DiffTemplates(current, amended)
	if summary.Empty() {
		return refuse("the amendment changes nothing")
	}
	started, steps := oldDef.StartedSteps(checkpoint), oldDef.authoredSteps()
	// A step that ran before (and was reset by a send-back or a new loop
	// round) keeps its attempt numbers: removing it would lose them, and
	// adding it back would reuse attempt ids already handed out.
	ran := map[string]bool{}
	for id := range checkpoint.Attempts {
		ran[steps[id]] = true
	}
	for _, id := range summary.Removed {
		if ran[id] {
			return refuse("step %s has run before in this run, so it cannot be removed; reroute around it instead", id)
		}
	}
	for _, id := range slices.Concat(summary.Changed, summary.Removed) {
		if started[id] {
			return refuse("step %s has started, so it stays as it is; send the run back to before it, or park it, and amend again", id)
		}
	}
	// A started step may still be rerouted while none of its ways out has
	// settled: where it goes next is not decided until it finishes.
	for _, id := range summary.Rerouted {
		if !started[id] {
			continue
		}
		for from, outcomes := range checkpoint.Edges {
			if steps[from] != id {
				continue
			}
			for _, disposition := range outcomes {
				if disposition != EdgeUnresolved {
					return refuse("step %s has already gone on, so where it leads stays as it is; send the run back to it and amend again", id)
				}
			}
		}
	}
	summary.Workers = decidedWorkers(summary, oldDef, newDef)
	for _, id := range slices.Concat(summary.Added, summary.Changed) {
		node := amended.Nodes[id]
		if node.Type == model.NodeTypeSubprocess || node.Subprocess != nil {
			return refuse("step %s is a subprocess, which an amendment cannot add or change", id)
		}
		if raw, err := json.Marshal(node); err != nil || strings.Contains(string(raw), `"kind":"program"`) {
			return refuse("step %s runs a program, which an amendment cannot add or change: programs run under the profiles the run was started with", id)
		}
	}

	// A rule reads what the run recorded of a step; a step that already ran
	// with nothing recording it has no record for a new rule to read.
	for _, node := range newDef.nodes {
		if !node.recorded {
			continue
		}
		if index, ok := oldDef.index[node.id]; ok && oldDef.nodes[index].recorded {
			continue
		}
		if checkpoint.Attempts[node.id] > 0 {
			return refuse("a rule would read step %s, which has already run with nothing recording it; send the run back to before it and amend again", steps[node.id])
		}
	}

	oldTargets := map[string]map[string]string{}
	for _, edge := range oldDef.edges {
		if oldTargets[edge.from] == nil {
			oldTargets[edge.from] = map[string]string{}
		}
		oldTargets[edge.from][edge.outcome] = edge.to
	}
	next := Checkpoint{
		Version: checkpoint.Version, RunID: checkpoint.RunID, Status: checkpoint.Status,
		Nodes:             make(map[string]NodeStatus, len(newDef.nodes)),
		Edges:             make(map[string]map[string]EdgeDisposition),
		AwaitingDecisions: slices.Clone(checkpoint.AwaitingDecisions),
		Commands:          slices.Clone(checkpoint.Commands),
		Blocked:           slices.Clone(checkpoint.Blocked),
		Canceled:          checkpoint.Canceled,
		WaitChecks:        maps.Clone(checkpoint.WaitChecks),
	}
	for _, node := range newDef.nodes {
		status, ok := checkpoint.Nodes[node.id]
		if !ok {
			status = NodePending
		}
		next.Nodes[node.id] = status
		if n, ok := checkpoint.Attempts[node.id]; ok {
			if next.Attempts == nil {
				next.Attempts = map[string]int{}
			}
			next.Attempts[node.id] = n
		}
		if n, ok := checkpoint.AttemptCeilings[node.id]; ok && n > node.maxAttempts {
			if next.AttemptCeilings == nil {
				next.AttemptCeilings = map[string]int{}
			}
			next.AttemptCeilings[node.id] = n
		}
	}
	for _, edge := range newDef.edges {
		if next.Edges[edge.from] == nil {
			next.Edges[edge.from] = map[string]EdgeDisposition{}
		}
		disposition := EdgeUnresolved
		if oldTargets[edge.from][edge.outcome] == edge.to {
			if d, ok := checkpoint.Edges[edge.from][edge.outcome]; ok {
				disposition = d
			}
		}
		next.Edges[edge.from][edge.outcome] = disposition
	}
	for _, loop := range newDef.loops {
		from := newDef.nodes[loop.from].id
		if n, ok := checkpoint.Iterations[from][loop.outcome]; ok {
			if next.Iterations == nil {
				next.Iterations = map[string]map[string]int{}
			}
			if next.Iterations[from] == nil {
				next.Iterations[from] = map[string]int{}
			}
			next.Iterations[from][loop.outcome] = n
		}
	}
	// A step that has not started must still have something to wait on: an
	// edge into it that is not settled yet. One whose every way in is already
	// settled would never move.
	for index, node := range newDef.nodes {
		if index == 0 || node.parent >= 0 || node.scope >= 0 || next.Nodes[node.id] != NodePending {
			continue
		}
		// A decision-first loop's body step waits on its decision instead.
		if len(node.incoming) == 0 && dormantLoopNode(newDef, index) {
			continue
		}
		waiting := false
		for _, edgeIndex := range candidateEdges(next, newDef, index) {
			edge := newDef.edges[edgeIndex]
			if next.Edges[edge.from][edge.outcome] == EdgeUnresolved {
				waiting = true
				break
			}
		}
		if !waiting {
			return refuse("step %s would have nothing left to wait on: every way into it is already settled", node.id)
		}
	}
	if err := ValidateCheckpoint(next, newDef); err != nil {
		return refuse("the run's state does not carry over: %v", err)
	}
	return next, summary, nil
}
