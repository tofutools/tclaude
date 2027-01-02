package harness

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
)

// On macOS a list of hosts applies to every harness without a chosen engine.
// A profile without such rules must leave the network alone.
func TestDarwinNetworkListAppliesToEveryHarness(t *testing.T) {
	host := []sandboxpolicy.NetworkAllowEntry{{Host: "example.com", Ports: []int{443}}}
	predict := func(t *testing.T, name string, rules sandboxpolicy.NetworkRules) PredictedAccessEnforcement {
		t.Helper()
		got, err := PredictAccessEnforcement(MustGet(name), sandboxpolicy.ImplementationTclaudeLayer,
			sandboxpolicy.ResolvedAxes{Network: rules}, "", "darwin")
		require.NoError(t, err)
		return got
	}
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			list := predict(t, name, sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeList, Allow: host})
			assert.Equal(t, sandboxpolicy.NetworkEngineProxy, list.NetworkEngine)
			if name == AgyName {
				assert.Equal(t, EnforceNone, list.NetworkList)
				assert.Equal(t, AgyMacProxyRefusal, list.NetworkListRefusal)
			} else {
				assert.Equal(t, EnforcePartial, list.NetworkList)
				assert.NotContains(t, list.NetworkEngineDetail, ProxyEngineNotActivatedNotice)
				if proxyEngineActivated(name, "darwin") {
					assert.NotContains(t, list.NetworkEngineDetail, ProxyEngineUntestedHarnessNotice)
				} else {
					assert.Contains(t, list.NetworkEngineDetail, ProxyEngineUntestedHarnessNotice)
				}
			}
			deny := predict(t, name, sandboxpolicy.NetworkRules{Mode: sandboxpolicy.AccessModeOpen, Deny: host})
			assert.Equal(t, sandboxpolicy.NetworkEngineProxy, deny.NetworkEngine)

			packet := predict(t, name, sandboxpolicy.NetworkRules{
				Mode: sandboxpolicy.AccessModeList, Allow: host, Engine: sandboxpolicy.NetworkEnginePacket})
			assert.Equal(t, EnforceNone, packet.NetworkList)
			assert.Equal(t, DarwinNetworkListRefusal, packet.NetworkListRefusal)

			for label, rules := range map[string]sandboxpolicy.NetworkRules{
				"no rules":             {},
				"open":                 {Mode: sandboxpolicy.AccessModeOpen},
				"open, empty fields":   {Mode: sandboxpolicy.AccessModeOpen, Allow: []sandboxpolicy.NetworkAllowEntry{}, Deny: []sandboxpolicy.NetworkAllowEntry{}},
				"open, proxy chosen":   {Mode: sandboxpolicy.AccessModeOpen, Engine: sandboxpolicy.NetworkEngineProxy},
				"closed":               {Mode: sandboxpolicy.AccessModeClosed},
				"closed, deny entries": {Mode: sandboxpolicy.AccessModeClosed, Deny: host},
				"list of nothing":      {Mode: sandboxpolicy.AccessModeList},
			} {
				got := predict(t, name, rules)
				assert.Equalf(t, sandboxpolicy.NetworkEngineUnset, got.NetworkEngine, "%s: no engine is deployed", label)
				assert.Equalf(t, EnforceFull, got.NetworkClosed, "%s: closed stays enforced", label)
			}
		})
	}
}

func TestAgyDarwinProxyPreview(t *testing.T) {
	host := []sandboxpolicy.NetworkAllowEntry{{Host: "example.com", Ports: []int{443}}}
	for _, rules := range []sandboxpolicy.NetworkRules{
		{Mode: sandboxpolicy.AccessModeOpen, Deny: host},
		{Mode: sandboxpolicy.AccessModeList, Allow: host},
	} {
		axes := sandboxpolicy.ResolvedAxes{Network: rules}
		got, err := PredictAccessEnforcement(MustGet(AgyName), sandboxpolicy.ImplementationTclaudeLayer, axes, "", "darwin")
		require.NoError(t, err)
		pred := DescribePredictedAccess(axes, got)
		assert.Equal(t, AccessPredictionRefused, pred.Network.Outcome)
		assert.Equal(t, AgyMacProxyRefusal, pred.Network.Detail)
		for _, row := range DescribePredictedNetworkDenyEntries(rules.Deny, got) {
			assert.Equal(t, AccessPredictionRefused, row.Outcome)
		}
	}
}
