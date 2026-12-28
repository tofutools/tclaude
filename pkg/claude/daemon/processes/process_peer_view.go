package processes

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/strictjson"
)

// What a linked machine is told of a run, and whether a run can have a worker spawned.

// processRunCanSpawn reports whether any agent step of the run's template
// (subprocess bodies and compound stages included) may fall back to spawning
// a performer: its own fallback, the template's default one, or the legacy
// spawn: allowed. A snapshot that does not decode counts as one that can.
func processRunCanSpawn(run *db.ProcessRun) bool {
	var tmpl model.Template
	if err := strictjson.Decode(run.TemplateSnapshotJSON, &tmpl); err != nil {
		return true
	}
	spawns := false
	templateDefault := tmpl.Fallback != nil && tmpl.Fallback.Action == model.FallbackSpawn
	check := func(p *model.Performer) {
		if p == nil || p.Kind != model.PerformerAgent {
			return
		}
		switch {
		case p.Fallback != nil:
			spawns = spawns || p.Fallback.Action == model.FallbackSpawn
		case p.Spawn == model.SpawnAllowed || templateDefault:
			spawns = true
		}
	}
	model.WalkNodes(&tmpl, func(_ string, node model.Node) {
		check(node.Performer)
		if node.Plan != nil {
			check(&node.Plan.Performer)
		}
		for i := range node.Checks {
			check(&node.Checks[i].Performer)
		}
		if node.Review != nil {
			check(&node.Review.Performer)
		}
		if node.Wait != nil && node.Wait.Check != nil {
			check(node.Wait.Check.Performer)
		}
	})
	return spawns
}

// The peer view of a run is built from an allowlist, so a field added to the
// operator's view later stays the operator's until it is listed here. Left
// out: programAuthorizations, programBounds (directories and sandboxes), a
// command's program argv and bound agent prompt (the template's own text,
// which only process.templates.read shows), and a blocked branch's reason (it carries the
// observation's error, which can name host paths).
var (
	peerRunViewKeys = []string{"id", "templateRef", "params", "status", "stateVersion", "checkpoint", "action",
		"needsReconcile", "awaitingDecision", "awaitingDecisions", "commands", "blocked", "scope", "performers",
		"paused", "loops", "createdAt", "updatedAt"}
	peerRunCheckpointKeys = []string{"version", "runId", "status", "nodes", "attempts", "edges",
		"awaitingDecisions", "blocked", "attemptCeilings", "iterations"}
	peerRunCommandKeys = []string{"commandId", "nodeId", "kind", "attempt", "round", "rounds", "profile", "state", "performer"}
	peerRunBlockedKeys = []string{"nodeId", "attempt"}
)

// peerBlockedReason stands in for a blocked branch's reason.
const peerBlockedReason = "parked on this node's operator (the reason stays on that node)"

func keepEach(v any, keys []string, fill map[string]any) any {
	if v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		return []any{} // not what a run's view has: nothing of it goes out
	}
	out := make([]any, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		kept := core.KeepKeys(m, keys)
		for k, val := range fill {
			kept[k] = val
		}
		out = append(out, kept)
	}
	return out
}

// redactPeerRunView reduces a run view, in place, to peerRunViewKeys.
func redactPeerRunView(doc map[string]any) {
	kept := core.KeepKeys(doc, peerRunViewKeys)
	blocked := map[string]any{"reason": peerBlockedReason}
	kept["commands"] = keepEach(kept["commands"], peerRunCommandKeys, nil)
	if _, ok := kept["blocked"]; ok {
		kept["blocked"] = keepEach(kept["blocked"], peerRunBlockedKeys, blocked)
	}
	if cp, ok := kept["checkpoint"].(map[string]any); ok {
		cp = core.KeepKeys(cp, peerRunCheckpointKeys)
		if _, ok := cp["blocked"]; ok {
			cp["blocked"] = keepEach(cp["blocked"], peerRunBlockedKeys, blocked)
		}
		kept["checkpoint"] = cp
	}
	for k := range doc {
		delete(doc, k)
	}
	for k, v := range kept {
		doc[k] = v
	}
}

// redactPeerRunEvents keeps each event's sequence, time, node, kind and
// actor; the payload, which can hold program commands, output and bounds,
// stays this node's.
func redactPeerRunEvents(doc map[string]any) {
	if events, ok := doc["events"]; ok {
		doc["events"] = keepEach(events, []string{"sequence", "occurredAt", "nodeId", "kind", "actor"}, nil)
	}
}
