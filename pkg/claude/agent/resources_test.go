package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

func TestResourcesLockSendsTheToggleAndRefusesAnUnknownKind(t *testing.T) {
	var calls []string
	var bodies []map[string]any
	prev := agentwire.DaemonRequestImpl
	t.Cleanup(func() { agentwire.DaemonRequestImpl = prev })
	agentwire.DaemonRequestImpl = func(method, path string, in, _ any, opts agentwire.DaemonOpts) error {
		calls = append(calls, method+" "+path)
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		bodies = append(bodies, body)
		assert.Equal(t, "30s", opts.AskHuman.String())
		return nil
	}
	var out bytes.Buffer
	rc := runResourcesLock(&resourcesLockParams{Kind: "drawing_board", ID: "plan", AskHuman: "30s"}, false, &out, &bytes.Buffer{})
	require.Equal(t, rcOK, rc)
	assert.Equal(t, []string{http.MethodPost + " /v1/resource-locks"}, calls)
	assert.Equal(t, map[string]any{"kind": "drawing_board", "id": "plan", "locked": false}, bodies[0])
	assert.Contains(t, out.String(), "Unlocked drawing board plan")

	rc = runResourcesLock(&resourcesLockParams{Kind: "group", ID: "x"}, true, &bytes.Buffer{}, &bytes.Buffer{})
	assert.Equal(t, rcInvalidArg, rc)
	assert.Len(t, calls, 1, "an unknown kind sends nothing")
}

// tcl-xrs9v5: holding the lock in a group does not reach a template pinned to
// another group too, and resources ls says which.
func TestResourcesLsNamesTheTemplatesTheGroupsLockDoesNotReach(t *testing.T) {
	var resp groupResourcesResp
	require.NoError(t, json.Unmarshal([]byte(`{"group":"crew","canLock":true,"processes":[
		{"templateId":"ship","name":"Ship","canLock":true},
		{"templateId":"shared","name":"Shared","canLock":false}]}`), &resp))
	var out bytes.Buffer
	printGroupResources(&out, resp)
	assert.Contains(t, out.String(), "You hold groups.resources.lock here")
	assert.Contains(t, out.String(), "Not process shared: also pinned to a group where you do not hold it.")
	assert.NotContains(t, out.String(), "Not process ship")

	resp.Processes[1].CanLock = true
	out.Reset()
	printGroupResources(&out, resp)
	assert.NotContains(t, out.String(), "Not process")

	resp.CanLock = false
	out.Reset()
	printGroupResources(&out, resp)
	assert.NotContains(t, out.String(), "groups.resources.lock")
}
