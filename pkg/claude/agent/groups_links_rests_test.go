package agent

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenderLinks_SaysWhyALinkRests(t *testing.T) {
	var out bytes.Buffer
	links := []linkEntry{{ID: "xlink_a", From: "plans@laptop", To: "web", Rests: "web isn't shared with laptop"}, {ID: "xlink_b", From: "web", To: "plans@laptop"}}
	require.Equal(t, rcOK, renderLinks(links, false, &out))
	require.Contains(t, out.String(), "\nxlink_a rests, it carries nothing: web isn't shared with laptop\n")
	require.NotContains(t, out.String(), "xlink_b rests")
}
