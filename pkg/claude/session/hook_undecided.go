package session

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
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

// undecidedReplayTimeout bounds one replay. A replay takes the session's
// hook lock, which a wrapped agent can hold on purpose (the lock file is not
// in a protected root), so it never waits unbounded; the broker bounds live
// hooks the same way.
const undecidedReplayTimeout = 15 * time.Second

type undecidedHook struct {
	input        HookCallbackInput
	envSessionID string
	amb          HookAmbient
	at           time.Time
}

type undecidedKey struct{ sessionID, convID string }

// undecidedHooks holds the latest undecided hook per session and conv, so an
// unrelated undecided hook (a one-shot run from the pane, say) never pushes
// out a rotation's.
var undecidedHooks = struct {
	sync.Mutex
	held map[undecidedKey]undecidedHook
}{held: map[undecidedKey]undecidedHook{}}

// holdUndecidedHook keeps input as the latest undecided hook for its session
// and conv.
func holdUndecidedHook(sessionID string, input HookCallbackInput, envSessionID string, amb HookAmbient) {
	if amb.afterReply == nil {
		return // not in the daemon: nothing would ever replay it
	}
	now := time.Now()
	undecidedHooks.Lock()
	pruneUndecidedHooksLocked(now)
	undecidedHooks.held[undecidedKey{sessionID, input.ConvID}] = undecidedHook{input: input, envSessionID: envSessionID, amb: amb, at: now}
	undecidedHooks.Unlock()
	// The follower may have recorded the facts, and replayed what was
	// held, between this hook's facts read and the hold above. Look again
	// (a database read), so this hook is not stranded until the next fold.
	if facts, err := db.GetConvTranscriptFacts(input.ConvID); err == nil && facts != nil {
		replayUndecidedHooks(input.ConvID)
	}
}

// forgetUndecidedHook drops the hook held for sessionID on convID: a newer
// hook on that conv was admitted.
func forgetUndecidedHook(sessionID, convID string) {
	undecidedHooks.Lock()
	delete(undecidedHooks.held, undecidedKey{sessionID, convID})
	undecidedHooks.Unlock()
}

func pruneUndecidedHooksLocked(now time.Time) {
	for k, h := range undecidedHooks.held {
		if now.Sub(h.at) > undecidedHookTTL {
			delete(undecidedHooks.held, k)
		}
	}
}

// replayUndecidedHooks replays the hooks held on convID now that the
// follower has recorded its facts. Each replay runs where its ambient leaves
// follow-up work (the daemon's tracked goroutines), never on the caller's:
// the caller is the follower, and a replay waiting on a session's hook lock
// must not stall it for every other conversation.
func replayUndecidedHooks(convID string) {
	var due []undecidedHook
	undecidedHooks.Lock()
	pruneUndecidedHooksLocked(time.Now())
	for k, h := range undecidedHooks.held {
		if k.convID == convID {
			due = append(due, h)
			delete(undecidedHooks.held, k)
		}
	}
	undecidedHooks.Unlock()
	for _, h := range due {
		h.amb.runAfterReply(func() { replayUndecidedHook(h) })
	}
}

func replayUndecidedHook(h undecidedHook) {
	slog.Info("replaying a hook held until its conversation's facts were recorded",
		"event", h.input.HookEventName, "conv_id", h.input.ConvID, "held_for", time.Since(h.at), "module", "hooks")
	ctx, cancel := context.WithTimeout(context.Background(), undecidedReplayTimeout)
	defer cancel()
	resp, err := PrepareHookEvent(ctx, h.input, h.envSessionID, h.amb)
	resp.Release()
	if err != nil {
		slog.Warn("replaying a held hook failed", "event", h.input.HookEventName, "conv_id", h.input.ConvID, "error", err, "module", "hooks")
	}
}

// TranscriptFactsRecorded is what agentd runs when its transcript follower
// has recorded new facts for convID: it settles held compactions and replays
// held hooks that were waiting on them.
func TranscriptFactsRecorded(convID string) {
	SettleHeldReinjectionsFromFacts(convID)
	replayUndecidedHooks(convID)
}
