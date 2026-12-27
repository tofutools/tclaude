package federationcmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func TestPeerStops_WhatTheOperatorReads(t *testing.T) {
	items := []db.PeerSetup{
		{Kind: db.PeerSetupSchedule, ID: "4", Name: "standup", Act: db.PeerActMade},
		{Kind: db.PeerSetupTrigger, ID: "2", Name: "review", Act: db.PeerActChanged, Off: true},
		{Kind: db.PeerSetupRun, ID: "run_1", Name: "release@sha256:abc", Act: db.PeerActMade},
		{Kind: db.PeerSetupSpawn, ID: "7", Name: "waiter", Act: db.PeerActMade},
	}
	var before, none, after strings.Builder
	printPeerStops(&before, peerStops{Items: items})
	assert.Equal(t, `This stops what it set up here:
  schedule "standup"
  trigger "review", which it changed (off already)
  process run "release" (run_1)
  agent that waits in the queue "waiter"
It is paused, not deleted; agents that wait to start don't start any more. Agents that already run go on.
`, before.String())
	printPeerStops(&none, peerStops{Older: true})
	assert.Equal(t, `Nothing that goes on here is known to be set up by it.
What was set up before tclaude kept this names no machine. Look through your automations and runs yourself.
`, none.String())
	printPeerStopped(&after, nil)
	assert.Empty(t, after.String())
	printPeerStopped(&after, items[:1])
	assert.Contains(t, after.String(), "it is yours from then on")
}
