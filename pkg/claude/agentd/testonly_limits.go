package agentd

import (
	"context"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// SpendInboundMailForTest uses up n of what a linked machine can send agents here in a minute.
func SpendInboundMailForTest(instanceID string, n int) bool {
	onlyInTests()
	return currentFederation().allowInboundN(instanceID, n)
}

// PeerViewBodyLimitForTest is how large a request of a linked machine to path may be.
func PeerViewBodyLimitForTest(path string) int {
	onlyInTests()
	return peerViewBodyLimit(path)
}

// HoldPeerViewTimeForTest takes the time limit off what peers ask here: a slow machine then only
// makes a test slow. Hold it before the federation starts.
func HoldPeerViewTimeForTest() func() {
	onlyInTests()
	before := fedPeerViewServing
	fedPeerViewServing = context.WithCancel
	return func() { fedPeerViewServing = before }
}

// HoldPerMinuteForTest stops the clock of what a machine may do in a minute: on a slow computer a
// test needs longer than that to use it up.
func HoldPerMinuteForTest() func() {
	onlyInTests()
	prev, now := core.PerMinuteNow, time.Now()
	core.PerMinuteNow = func() time.Time { return now }
	return func() { core.PerMinuteNow = prev }
}

// SetAttachmentLimitsForTest limits the bytes of stored files, and returns the
// restore.
func SetAttachmentLimitsForTest(perAgent, total int64) func() {
	onlyInTests()
	previous := humanMessageAttachmentLimits
	humanMessageAttachmentLimits[attachmentBytesPerAgent] = perAgent
	humanMessageAttachmentLimits[attachmentBytesTotal] = total
	return func() { humanMessageAttachmentLimits = previous }
}

// ResetAgentPeerViewLimitsForTest forgets every agent's peer view attempts.
func ResetAgentPeerViewLimitsForTest() {
	onlyInTests()
	agentPeerViewLimits.mu.Lock()
	defer agentPeerViewLimits.mu.Unlock()
	agentPeerViewLimits.attempts, agentPeerViewLimits.inFlight = map[string][]time.Time{}, map[string]int{}
}
