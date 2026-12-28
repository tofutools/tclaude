package processes

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The peer view of a run is an allowlist: a field it does not list, now or
// added later, never reaches a peer, and a blocked reason is replaced.
func TestRedactPeerRunViewIsAnAllowlist(t *testing.T) {
	doc := map[string]any{
		"id": "run_1", "status": "blocked", "programAuthorizations": []any{"safe"},
		"programBounds":   map[string]any{"n": map[string]any{"cwd": "/home/op"}},
		"someFutureField": "secret",
		"commands":        []any{map[string]any{"nodeId": "n", "program": "deploy.sh", "state": "executing"}},
		"blocked":         []any{map[string]any{"nodeId": "n", "attempt": 2.0, "reason": "fork/exec /home/op/bin/deploy.sh"}},
		"checkpoint": map[string]any{"status": "blocked", "commands": []any{map[string]any{"agent": map[string]any{"prompt": "x"}}},
			"blocked": []any{map[string]any{"nodeId": "n", "reason": "/home/op"}}, "futureCheckpointField": 1.0},
	}
	redactPeerRunView(doc)
	require.Equal(t, map[string]any{
		"id": "run_1", "status": "blocked",
		"commands": []any{map[string]any{"nodeId": "n", "state": "executing"}},
		"blocked":  []any{map[string]any{"nodeId": "n", "attempt": 2.0, "reason": peerBlockedReason}},
		"checkpoint": map[string]any{"status": "blocked",
			"blocked": []any{map[string]any{"nodeId": "n", "reason": peerBlockedReason}}},
	}, doc)

	events := map[string]any{"events": []any{map[string]any{"sequence": 1.0, "kind": "program_prepared", "payload": map[string]any{"argv": "x"}, "extra": 1.0}}, "next": 0.0}
	redactPeerRunEvents(events)
	require.Equal(t, []any{map[string]any{"sequence": 1.0, "kind": "program_prepared"}}, events["events"])
}

func TestProcessOwnerMayTask_NotAPeer(t *testing.T) {
	for _, owner := range []string{"peer:x", "peer:x/agent:agt_x"} {
		require.False(t, processOwnerMayTask(owner, processPerformerCandidate{AgentID: "agt_x"}), "a peer owner tasks no one outside its scope")
	}
}
