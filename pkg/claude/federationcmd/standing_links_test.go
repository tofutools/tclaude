package federationcmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStandingLinks_WhatTheOperatorReads(t *testing.T) {
	on, off := true, false
	links := []standingLink{
		{ID: "xlink_a", Group: "web shop", RemoteGroup: "plans", Direction: "in", Messages: true, Channels: &on},
		{ID: "xlink_b", Group: "web shop", RemoteGroup: "plans", Direction: "out", Messages: true, Channels: &on},
		{ID: "xlink_c", Group: "db", RemoteGroup: "plans", Direction: "in", Messages: true, Channels: &off},
		{ID: "xlink_d", Group: "ops", RemoteGroup: "plans", Direction: "in", Messages: true},
	}
	var again, kept strings.Builder
	printLinksAgain(&again, links)
	assert.Equal(t, `This machine was trusted before. These links between groups are live again when you trust it:
  its group "plans" into "web shop": messages, and the open chat channels of "web shop"
    remove it:     tclaude agent groups link rm 'web shop' xlink_a
    messages only: tclaude agent groups link set 'web shop' xlink_a --channels off
  "web shop" into its group "plans": messages, and that group's open chat channels
    remove it:     tclaude agent groups link rm 'web shop' xlink_b
    messages only: tclaude agent groups link set 'web shop' xlink_b --channels off
  its group "plans" into "db": messages only
    remove it:     tclaude agent groups link rm db xlink_c
  its group "plans" into "ops": messages only
    remove it:     tclaude agent groups link rm ops xlink_d
`, again.String())

	printLinksKept(&kept, links)
	assert.Equal(t, `Its links between groups stay as they were set. These still open chat channels here to it:
  its group "plans" into "web shop": messages, and the open chat channels of "web shop"
    messages only: tclaude agent groups link set 'web shop' xlink_a --channels off
`, kept.String())
	require.NoError(t, canAskAboutLinks(true, false))
	require.NoError(t, canAskAboutLinks(false, true))
	require.ErrorContains(t, canAskAboutLinks(false, false), "nothing was changed")
	require.ErrorContains(t, canAskAboutLinks(false, false), "--yes")
	kept.Reset()
	printLinksKept(&kept, links[1:])
	assert.Empty(t, kept.String(), "nothing opens here, nothing to say")
}
