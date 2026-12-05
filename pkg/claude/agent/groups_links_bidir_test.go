package agent

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A new link is two-way unless the caller asks for one direction.
func TestGroupsLinkAdd_TwoWayByDefault(t *testing.T) {
	cmd := groupsLinkAddCmd()
	bidir := cmd.Flags().Lookup("bidir")
	require.NotNil(t, bidir)
	require.Equal(t, "true", bidir.DefValue, "--bidir defaults on")
	require.NotNil(t, cmd.Flags().Lookup("one-way"), "--one-way exists for a single direction")

	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"no flags", nil, true},
		{"--one-way", []string{"--one-way"}, false},
		{"--bidir=false", []string{"--bidir=false"}, false},
		{"--bidir", []string{"--bidir"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p groupsLinkAddParams
			c := groupsLinkAddCmd()
			require.NoError(t, c.Flags().Parse(tc.args))
			p.Bidir, _ = c.Flags().GetBool("bidir")
			p.OneWay, _ = c.Flags().GetBool("one-way")
			require.Equal(t, tc.want, p.wantsReverse())
		})
	}
}
