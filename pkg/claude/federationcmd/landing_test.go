package federationcmd

import (
	"bytes"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"testing"
)

func TestOfferImportLandingCLI(t *testing.T) {
	oldAvailable, oldRequest := agent.DaemonAvailableImpl, agentwire.DaemonRequestImpl
	t.Cleanup(func() { agent.DaemonAvailableImpl, agentwire.DaemonRequestImpl = oldAvailable, oldRequest })
	agent.DaemonAvailableImpl = func() bool { return true }
	agentwire.DaemonRequestImpl = func(method, path string, in, out any, opts agentwire.DaemonOpts) error {
		require.Equal(t, "POST", method)
		require.Contains(t, path, "/v1/federation/bundle-offers/offer/import")
		body := in.(map[string]any)
		require.Equal(t, "group_default", body["landing"])
		require.Equal(t, "", body["cwd"])
		require.Equal(t, false, body["apply"])
		return json.Unmarshal([]byte(`{"cwd":"/receiver/project","landing":{"cwd":"/receiver/project","reason":"group_default","candidates":[{"id":"group_default","cwd":"/receiver/project"}]}}`), out)
	}
	var stdout, stderr bytes.Buffer
	require.Zero(t, runOfferImport(&offerImportParams{ID: "offer", Peer: "peer", Landing: "group_default"}, &stdout, &stderr), stderr.String())
	require.Contains(t, stdout.String(), "Will start in /receiver/project (group_default)")
	require.Contains(t, stdout.String(), "Preview only")
}
