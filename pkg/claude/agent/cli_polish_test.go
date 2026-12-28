package agent

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

// A scoped grant shows its scope in the effective list.
func TestPermissionsGrantShowsTheScope(t *testing.T) {
	prevAvail, prevReq := DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { DaemonAvailableImpl, agentwire.DaemonRequestImpl = prevAvail, prevReq })
	DaemonAvailableImpl = func() bool { return true }
	agentwire.DaemonRequestImpl = func(_, _ string, _, out any, _ agentwire.DaemonOpts) error {
		*out.(*permissionsMutateResp) = permissionsMutateResp{Target: "opsbot", Slug: "taskboard.read",
			Scope: permissionScope{"group": {"crew"}}, Effective: []string{"taskboard.read", "self.rename"}}
		return nil
	}
	var stdout, stderr bytes.Buffer
	rc := runPermissionsMutate("/v1/permissions/grant", "Granted", "opsbot", "taskboard.read",
		[]string{"group=crew"}, "adds", "", &stdout, &stderr)
	require.Equal(t, rcOK, rc, stderr.String())
	assert.Contains(t, stdout.String(), "Effective: self.rename, taskboard.read [group=crew]")
}
