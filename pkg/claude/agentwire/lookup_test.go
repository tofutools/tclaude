package agentwire

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestCurrentConvIDViaDaemonUsesBoundedNoRetryProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	previous := DaemonRequestImpl
	t.Cleanup(func() { DaemonRequestImpl = previous })

	const peerDerived = "dddddddd-1111-2222-3333-444444444444"
	calls := 0
	DaemonRequestImpl = func(method, path string, in, out any, opts DaemonOpts) error {
		calls++
		assert.Equal(t, http.MethodGet, method)
		assert.Equal(t, "/v1/whoami", path)
		assert.Nil(t, in)
		assert.Equal(t, whoamiLookupTimeout, opts.Timeout)
		assert.True(t, opts.NoRetry)
		assert.NotNil(t, opts.RetryOutput)
		resp, ok := out.(*daemonWhoamiResp)
		require.True(t, ok)
		resp.ConvID = peerDerived
		return nil
	}

	assert.Equal(t, peerDerived, currentConvIDViaDaemon())
	assert.Equal(t, 1, calls)
}

// TestShortAgentID covers the narrow-table form and the conv-id fallback.
func TestShortAgentID(t *testing.T) {
	assert.Equal(t, "agt_01234567", ShortAgentID("agt_0123456789abcdef0123456789abcdef", "convconv"),
		"agt_ + first 8 hex")
	assert.Equal(t, "convconv", ShortAgentID("", "convconv0000"),
		"no agent_id → conv-id prefix fallback")
	assert.Equal(t, "agt_short", ShortAgentID("agt_short", "conv"),
		"an agent_id shorter than 12 chars is returned as-is")
}
