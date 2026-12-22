package session

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// A hook whose conversation differs from the row's is admitted only once the
// transcript follower has recorded that conversation's lineage (see
// admitHookConv). Until then it cannot be decided, and dropping it outright
// loses it: for an unannounced rotation (the /remote-control handoff) a
// dropped UserPromptSubmit leaves the agent idle for its whole turn.
//
// So the daemon keeps the latest undecided hook per session for a short while
// and replays it through the same admission once the follower records the
// facts: a continuation is then applied, anything else is dropped as before.
// The replay applies state only; its response is never delivered or
// committed, since the harness already has its reply. A newer hook that is
// admitted for the session supersedes the held one.
//
// Only brokered hooks are held: the follower runs in agentd, so only the
// daemon process ever learns the facts are in.

// undecidedHookTTL bounds how long a held hook waits for the follower,
// which records a new transcript's facts within about half a second
// (its write debounce) plus ~2 ms per MB.
const undecidedHookTTL = 30 * time.Second

type undecidedHook struct {
	input        HookCallbackInput
	envSessionID string
	amb          HookAmbient
	at           time.Time
}

var undecidedHooks = struct {
	sync.Mutex
	bySession map[string]undecidedHook
}{bySession: map[string]undecidedHook{}}

// holdUndecidedHook keeps input as sessionID's latest undecided hook.
func holdUndecidedHook(sessionID string, input HookCallbackInput, envSessionID string, amb HookAmbient) {
	if amb.afterReply == nil {
		return // not in the daemon: nothing would ever replay it
	}
	now := time.Now()
	undecidedHooks.Lock()
	defer undecidedHooks.Unlock()
	pruneUndecidedHooksLocked(now)
	undecidedHooks.bySession[sessionID] = undecidedHook{input: input, envSessionID: envSessionID, amb: amb, at: now}
}

// forgetUndecidedHook drops sessionID's held hook: a newer one was admitted.
func forgetUndecidedHook(sessionID string) {
	undecidedHooks.Lock()
	delete(undecidedHooks.bySession, sessionID)
	undecidedHooks.Unlock()
}

func pruneUndecidedHooksLocked(now time.Time) {
	for id, h := range undecidedHooks.bySession {
		if now.Sub(h.at) > undecidedHookTTL {
			delete(undecidedHooks.bySession, id)
		}
	}
}

// replayUndecidedHooks replays the held hooks on convID now that the
// follower has recorded its facts.
func replayUndecidedHooks(convID string) {
	var due []undecidedHook
	undecidedHooks.Lock()
	pruneUndecidedHooksLocked(time.Now())
	for id, h := range undecidedHooks.bySession {
		if h.input.ConvID == convID {
			due = append(due, h)
			delete(undecidedHooks.bySession, id)
		}
	}
	undecidedHooks.Unlock()
	for _, h := range due {
		slog.Info("replaying a hook held until its conversation's facts were recorded",
			"event", h.input.HookEventName, "conv_id", convID, "held_for", time.Since(h.at), "module", "hooks")
		resp, err := PrepareHookEvent(context.Background(), h.input, h.envSessionID, h.amb)
		resp.Release()
		if err != nil {
			slog.Warn("replaying a held hook failed", "event", h.input.HookEventName, "conv_id", convID, "error", err, "module", "hooks")
		}
	}
}

// TranscriptFactsRecorded is what agentd runs when its transcript follower
// has recorded new facts for convID: it settles held compactions and replays
// held hooks that were waiting on them.
func TranscriptFactsRecorded(convID string) {
	SettleHeldReinjectionsFromFacts(convID)
	replayUndecidedHooks(convID)
}
