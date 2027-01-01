package standingorders

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/hookevents"
)

func TestCapabilitySameContinuationOnHookHarnesses(t *testing.T) {
	for _, h := range []string{harness.DefaultName, harness.CodexName} {
		c := CapabilityFor(db.StandingTimingSameContinuation, db.StandingTriggerSessionStart, h)
		assert.Equal(t, StatusSupported, c.Status, h)
		assert.Equal(t, db.StandingTransportHookContext, c.Transport, h)
	}
}

func TestCapabilityHarnessHookSelectorsAreTaggedAndEventSpecific(t *testing.T) {
	order := &db.StandingOrder{
		TriggerEvent: db.StandingTriggerHookEvent,
		Timing:       db.StandingTimingNextTurn,
		HookSelectors: []hookevents.Selector{
			{Harness: hookevents.HarnessClaude, Event: "PreToolUse"},
			{Harness: hookevents.HarnessClaude, Event: "PostCompact"},
			{Harness: hookevents.HarnessOpenCode, Event: "session.compacted"},
		},
	}
	claude := CapabilityForOrder(order, hookevents.HarnessClaude)
	assert.Equal(t, StatusSupported, claude.Status)
	assert.Equal(t, db.StandingTransportMessage, claude.Transport,
		"aggregate reports the weakest transport among its OR branches")

	inline := CapabilityForOrderEvent(
		order, hookevents.HarnessClaude, "PreToolUse")
	assert.Equal(t, db.StandingTransportHookContext, inline.Transport)
	queued := CapabilityForOrderEvent(
		order, hookevents.HarnessClaude, "PostCompact")
	assert.Equal(t, db.StandingTransportMessage, queued.Transport)

	codex := CapabilityForOrder(order, hookevents.HarnessCodex)
	assert.Equal(t, StatusUnsupported, codex.Status,
		"a selector order cannot imply reach on an unselected harness")
}

// OpenCode's SSE projection has no response channel, so a same-continuation
// order is reported unsupported rather than quietly downgraded to a message.
func TestCapabilitySameContinuationUnsupportedOnOpenCode(t *testing.T) {
	c := CapabilityFor(db.StandingTimingSameContinuation, db.StandingTriggerSessionStart, harness.OpenCodeName)

	assert.Equal(t, StatusUnsupported, c.Status)
	assert.False(t, c.Supported())
	assert.Equal(t, db.StandingTransportNone, c.Transport)
	assert.Contains(t, c.Detail, "next-turn", "the detail must say how to fix it")
}

func TestCapabilityNextTurnReachesEveryHarness(t *testing.T) {
	for _, h := range KnownHarnesses {
		c := CapabilityFor(db.StandingTimingNextTurn, db.StandingTriggerSessionStart, h)
		assert.Equal(t, h != harness.ShellName, c.Supported(), h)
	}
}

func TestVibeOnlyQueuesPortableSessionStart(t *testing.T) {
	for _, event := range []string{db.StandingTriggerSessionStart, db.StandingTriggerUserPrompt, db.StandingTriggerToolBefore, db.StandingTriggerToolAfter, db.StandingTriggerHookEvent} {
		for _, timing := range []string{db.StandingTimingSameContinuation, db.StandingTimingNextTurn} {
			c := CapabilityFor(timing, event, harness.VibeName)
			if timing == db.StandingTimingNextTurn && event == db.StandingTriggerSessionStart {
				assert.Equal(t, StatusSupported, c.Status)
				assert.Equal(t, db.StandingTransportMessage, c.Transport)
			} else {
				assert.False(t, c.Supported(), "%s %s", timing, event)
				assert.Equal(t, db.StandingTransportNone, c.Transport)
			}
		}
	}
	native := &db.StandingOrder{Timing: db.StandingTimingNextTurn, TriggerEvent: db.StandingTriggerHookEvent,
		HookSelectors: []hookevents.Selector{{Harness: harness.VibeName, Event: "session_start"}}}
	assert.False(t, CapabilityForOrder(native, harness.VibeName).Supported())
}

// Getting the stronger channel than you asked for is not a degradation.
func TestCapabilityNextTurnOnHookHarnessIsNotDegraded(t *testing.T) {
	c := CapabilityFor(db.StandingTimingNextTurn, db.StandingTriggerSessionStart, harness.DefaultName)

	assert.Equal(t, StatusSupported, c.Status)
	assert.Equal(t, db.StandingTransportHookContext, c.Transport)
}

func TestCapabilityDebounceAlwaysUsesMessageTransport(t *testing.T) {
	for _, harnessName := range []string{harness.DefaultName, harness.CodexName} {
		order := &db.StandingOrder{
			Timing: db.StandingTimingNextTurn, TriggerEvent: db.StandingTriggerToolBefore,
			DebounceSeconds: 5,
		}
		c := CapabilityForOrder(order, harnessName)
		assert.Equal(t, StatusSupported, c.Status, harnessName)
		assert.Equal(t, db.StandingTransportMessage, c.Transport, harnessName)
	}

	toolOrder := &db.StandingOrder{
		Timing: db.StandingTimingNextTurn, TriggerEvent: db.StandingTriggerToolAfter,
		DebounceSeconds: 5,
	}
	assert.Equal(t, StatusSupported,
		CapabilityForOrder(toolOrder, harness.OpenCodeName).Status)
	assert.Equal(t, db.StandingTransportMessage,
		CapabilityForOrder(toolOrder, harness.OpenCodeName).Transport)

	promptOrder := *toolOrder
	promptOrder.TriggerEvent = db.StandingTriggerUserPrompt
	prompt := CapabilityForOrder(&promptOrder, harness.OpenCodeName)
	assert.Equal(t, StatusUnsupported, prompt.Status)
	assert.Equal(t, db.StandingTransportNone, prompt.Transport)
}

// An unknown harness is never assumed capable — guessing upward would promise
// a timing guarantee tclaude has never tested there.
func TestCapabilityUnknownHarnessIsMessageOnly(t *testing.T) {
	assert.Equal(t, StatusUnsupported,
		CapabilityFor(db.StandingTimingSameContinuation, db.StandingTriggerSessionStart, "somethingelse").Status)

	c := CapabilityFor(db.StandingTimingNextTurn, db.StandingTriggerSessionStart, "somethingelse")
	assert.Equal(t, db.StandingTransportMessage, c.Transport)
}

func TestCapabilityUnknownTriggerAndTiming(t *testing.T) {
	assert.Equal(t, StatusUnsupported,
		CapabilityFor(db.StandingTimingNextTurn, "unknown.event", harness.DefaultName).Status)
	assert.Equal(t, StatusUnsupported,
		CapabilityFor("whenever", db.StandingTriggerSessionStart, harness.DefaultName).Status)
}

func TestCapabilityActionTriggersByHarness(t *testing.T) {
	for _, event := range []string{
		db.StandingTriggerUserPrompt,
		db.StandingTriggerToolBefore,
		db.StandingTriggerToolAfter,
	} {
		for _, harnessName := range []string{harness.DefaultName, harness.CodexName} {
			c := CapabilityFor(db.StandingTimingSameContinuation, event, harnessName)
			assert.Equal(t, StatusSupported, c.Status)
			assert.Equal(t, db.StandingTransportHookContext, c.Transport)
		}
	}

	prompt := CapabilityFor(
		db.StandingTimingNextTurn, db.StandingTriggerUserPrompt, harness.OpenCodeName)
	assert.Equal(t, StatusUnsupported, prompt.Status)
	assert.Equal(t, db.StandingTransportNone, prompt.Transport)
	assert.Contains(t, prompt.Detail, "normalized prompt text")

	for _, event := range []string{
		db.StandingTriggerToolBefore,
		db.StandingTriggerToolAfter,
	} {
		next := CapabilityFor(db.StandingTimingNextTurn, event, harness.OpenCodeName)
		assert.Equal(t, StatusSupported, next.Status)
		assert.Equal(t, db.StandingTransportMessage, next.Transport)
		assert.Contains(t, next.Detail, "self-trigger")

		same := CapabilityFor(db.StandingTimingSameContinuation, event, harness.OpenCodeName)
		assert.Equal(t, StatusUnsupported, same.Status)
		assert.Equal(t, db.StandingTransportNone, same.Transport)
	}
}

// The rolled-up cell must report the worst case: the failure this feature has
// to avoid is an operator believing guidance reached agents it never reached.
func TestPlatformCapabilityReportsWorstCase(t *testing.T) {
	worst := PlatformCapability(db.StandingTimingSameContinuation, db.StandingTriggerSessionStart)
	assert.Equal(t, StatusUnsupported, worst.Status)
	assert.NotEmpty(t, worst.Detail)

	everywhere := PlatformCapability(db.StandingTimingNextTurn, db.StandingTriggerSessionStart)
	assert.Equal(t, StatusSupported, everywhere.Status)
	assert.Equal(t, StatusUnsupported, PlatformCapability(db.StandingTimingNextTurn, db.StandingTriggerUserPrompt).Status)
}

func TestCapabilityByHarnessCoversEveryKnownHarness(t *testing.T) {
	byH := CapabilityByHarness(db.StandingTimingSameContinuation, db.StandingTriggerSessionStart)

	assert.Len(t, byH, len(KnownHarnesses))
	assert.Equal(t, StatusSupported, byH[harness.DefaultName].Status)
	assert.Equal(t, StatusUnsupported, byH[harness.OpenCodeName].Status)
}

func TestOutcomeIsProblem(t *testing.T) {
	// Healthy states. Rate-control suppression is the order behaving exactly
	// as authored, so flagging it would mark a correctly working order as a
	// problem until its delivery window opens.
	for _, ok := range []string{
		db.StandingOutcomeDelivered,
		db.StandingOutcomeNoMatch,
		db.StandingOutcomeSuppressedCadence,
		db.StandingOutcomeSuppressedCooldown,
	} {
		assert.False(t, OutcomeIsProblem(ok), ok)
	}
	for _, bad := range []string{
		db.StandingOutcomeUnsupportedTiming,
		db.StandingOutcomeNotEvaluatedTrimmed,
		db.StandingOutcomeNotEvaluatedBusy,
		db.StandingOutcomeDegradedTransport,
		db.StandingOutcomeTransportUnimplemented,
		db.StandingOutcomeDeliveryFailed,
	} {
		assert.True(t, OutcomeIsProblem(bad), bad)
	}
}

// The distinction this pair of functions exists to preserve: a single-agent
// order is not "unsupported" merely because OpenCode exists somewhere.
func TestReduceCapabilityUsesOnlyReachableHarnesses(t *testing.T) {
	timing, event := db.StandingTimingSameContinuation, db.StandingTriggerSessionStart

	reachable := ReduceCapability(timing, event, []string{harness.DefaultName})
	assert.Equal(t, StatusSupported, reachable.Status,
		"a Claude-only target must not inherit OpenCode's limitation")

	assert.Equal(t, StatusUnsupported, PlatformCapability(timing, event).Status,
		"the platform-wide answer is still the worst case")
}

func TestReduceCapabilityMixedGroupTakesWorstCase(t *testing.T) {
	c := ReduceCapability(db.StandingTimingSameContinuation, db.StandingTriggerSessionStart,
		[]string{harness.DefaultName, harness.CodexName, harness.OpenCodeName})

	assert.Equal(t, StatusUnsupported, c.Status)
	assert.NotEmpty(t, c.Detail)
}

// Nothing reachable means nothing delivered — never "supported".
func TestReduceCapabilityEmptyListIsUnsupported(t *testing.T) {
	c := ReduceCapability(db.StandingTimingNextTurn, db.StandingTriggerSessionStart, nil)

	assert.Equal(t, StatusUnsupported, c.Status)
	assert.Equal(t, db.StandingTransportNone, c.Transport)
}

func TestPiDriveStandingOrderTiming(t *testing.T) {
	next := CapabilityFor(db.StandingTimingNextTurn, db.StandingTriggerSessionStart, harness.PiName)
	assert.True(t, next.Supported())
	assert.Equal(t, db.StandingTransportMessage, next.Transport)
	same := CapabilityFor(db.StandingTimingSameContinuation, db.StandingTriggerSessionStart, harness.PiName)
	assert.False(t, same.Supported())
}
