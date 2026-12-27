package federationcmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStandingLinks_WhatTheOperatorReads(t *testing.T) {
	all, mail := linkCarriage{Messages: true, Channels: true}, linkCarriage{Messages: true}
	unshared, unconfirmed, off := linkCarriage{Why: "unshared"}, linkCarriage{Why: "unconfirmed"}, linkCarriage{Why: "off"}
	links := []standingLink{
		{ID: "xlink_a", Group: "web shop", RemoteGroup: "plans", Direction: "in", Restricted: all, Unrestricted: all},
		{ID: "xlink_b", Group: "web shop", RemoteGroup: "plans", Direction: "out", Restricted: all, Unrestricted: all},
		{ID: "xlink_c", Group: "db", RemoteGroup: "plans", Direction: "in", Restricted: mail, Unrestricted: mail},
		{ID: "xlink_d", Group: "ops", RemoteGroup: "plans", Direction: "in", Restricted: unshared, Unrestricted: all},
		{ID: "xlink_e", Group: "ops", RemoteGroup: "plans", Direction: "out", Restricted: unconfirmed, Unrestricted: unconfirmed},
		{ID: "xlink_f", Group: "ops", RemoteGroup: "plans", Direction: "in", Restricted: unshared, Unrestricted: off},
	}
	var again, kept strings.Builder
	printLinksAgain(&again, links, "restricted")
	assert.Equal(t, `This machine was trusted before, and these links between groups are still there. When you trust it, they carry:
  its group "plans" into "web shop": messages, and the open chat channels of "web shop"
    remove it:     tclaude agent groups link rm 'web shop' xlink_a
    messages only: tclaude agent groups link set 'web shop' xlink_a --channels off
  "web shop" into its group "plans": messages, and that group's open chat channels
    remove it:     tclaude agent groups link rm 'web shop' xlink_b
    messages only: tclaude agent groups link set 'web shop' xlink_b --channels off
  its group "plans" into "db": messages only
    remove it:     tclaude agent groups link rm db xlink_c
  its group "plans" into "ops": nothing until you share "ops" with it, then messages, and the open chat channels of "ops"
    remove it:     tclaude agent groups link rm ops xlink_d
    messages only: tclaude agent groups link set ops xlink_d --channels off
  "ops" into its group "plans": nothing until that machine confirms the link
    remove it:     tclaude agent groups link rm ops xlink_e
  its group "plans" into "ops": nothing until you share "ops" with it, then nothing, its messages are turned off here
    remove it:     tclaude agent groups link rm ops xlink_f
`, again.String())
	again.Reset()
	printLinksAgain(&again, links[3:4], "unrestricted")
	assert.Contains(t, again.String(), `into "ops": messages, and the open chat channels of "ops"`)

	printLinksKept(&kept, links)
	assert.Equal(t, `These links between groups stay as they were set, and still open chat channels here to it:
  its group "plans" into "web shop": messages, and the open chat channels of "web shop"
    messages only: tclaude agent groups link set 'web shop' xlink_a --channels off
These carry nothing from now on, messages neither, until you share the group with it:
  its group "plans" into "ops", then messages, and the open chat channels of "ops"
`, kept.String())
	kept.Reset()
	printLinksKept(&kept, links[1:3])
	assert.Empty(t, kept.String(), "nothing opens here and nothing ends, so nothing to say")

	require.NoError(t, canAskAboutLinks(true, false))
	require.NoError(t, canAskAboutLinks(false, true))
	require.ErrorContains(t, canAskAboutLinks(false, false), "nothing was changed")
	require.ErrorContains(t, canAskAboutLinks(false, false), "--yes")
}

func TestStandingLinks_WhichWorkAgain(t *testing.T) {
	var said strings.Builder
	printLinksWorkIn(&said, []byte(`{"ok":true,"links_again":[
		{"id":"xlink_a","machine":"laptop","group":"web","remote_group":"plans","direction":"in","messages":true,"channels":true},
		{"id":"xlink_b","machine":"laptop","group":"web","remote_group":"plans","direction":"out","messages":true,"channels":false}]}`))
	assert.Equal(t, `Old links between groups work again with this:
  laptop: its group "plans" into "web": messages, and the open chat channels of "web"
    remove it:     tclaude agent groups link rm web xlink_a
    messages only: tclaude agent groups link set web xlink_a --channels off
  laptop: "web" into its group "plans": messages only
    remove it:     tclaude agent groups link rm web xlink_b
`, said.String())
	said.Reset()
	printLinksWorkIn(&said, []byte(`{"ok":true}`))
	printLinksWorkIn(&said, []byte(`null`))
	assert.Empty(t, said.String())
}
