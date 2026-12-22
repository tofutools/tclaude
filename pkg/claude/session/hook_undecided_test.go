package session

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// undecidedFixture tracks conv-old on an idle session and writes conv-new's
// transcript, which the follower has not folded yet.
func undecidedFixture(t *testing.T, transcriptLine string) (dir, transcript string) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("HOME", dir)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	undecidedHooks.Lock()
	undecidedHooks.held = map[undecidedKey]undecidedHook{}
	undecidedHooks.Unlock()
	require.NoError(t, SaveSessionState(&SessionState{ID: "und-sess", ConvID: "conv-old", Status: StatusIdle}))
	transcript = filepath.Join(dir, "conv-new.jsonl")
	require.NoError(t, os.WriteFile(transcript, []byte(transcriptLine+"\n"), 0o600))
	return dir, transcript
}

func brokeredPrompt(t *testing.T, dir, transcript string) {
	t.Helper()
	amb := BrokeredHookAmbient(BrokeredHookContext{AfterReply: func(f func()) { f() }})
	in := HookCallbackInput{HookEventName: "UserPromptSubmit", ConvID: "conv-new", Cwd: dir, TranscriptPath: transcript, Prompt: "hi"}
	require.NoError(t, DispatchHookEvent(context.Background(), in, "und-sess", amb, io.Discard))
}

func undecidedState(t *testing.T) (string, string) {
	t.Helper()
	st, err := LoadSessionState("und-sess")
	require.NoError(t, err)
	return st.ConvID, st.Status
}

// Facts that show the conv is not a continuation drop the held hook, as an
// unproven hook always was.
func TestUndecidedHook_ForeignOnceRecordedIsDropped(t *testing.T) {
	dir, transcript := undecidedFixture(t, `{"type":"user","message":{"role":"user","content":"x"},"session_id":"conv-new","sessionId":"conv-new"}`)
	brokeredPrompt(t, dir, transcript)
	recordFollowerFacts(t, "conv-new", transcript)
	TranscriptFactsRecorded("conv-new")

	conv, status := undecidedState(t)
	assert.Equal(t, "conv-old", conv)
	assert.Equal(t, StatusIdle, status)
}

// A held hook older than undecidedHookTTL is not replayed.
func TestUndecidedHook_ExpiredHoldIsNotReplayed(t *testing.T) {
	dir, transcript := undecidedFixture(t, `{"type":"user","message":{"role":"user","content":"x"},"session_id":"conv-old","sessionId":"conv-new"}`)
	brokeredPrompt(t, dir, transcript)
	undecidedHooks.Lock()
	key := undecidedKey{"und-sess", "conv-new"}
	h := undecidedHooks.held[key]
	h.at = time.Now().Add(-undecidedHookTTL - time.Second)
	undecidedHooks.held[key] = h
	undecidedHooks.Unlock()

	recordFollowerFacts(t, "conv-new", transcript)
	TranscriptFactsRecorded("conv-new")
	conv, _ := undecidedState(t)
	assert.Equal(t, "conv-old", conv)
}

// The continuation case, at the session level: held, then applied.
func TestUndecidedHook_ContinuationIsAppliedOnceRecorded(t *testing.T) {
	dir, transcript := undecidedFixture(t, `{"type":"user","message":{"role":"user","content":"x"},"session_id":"conv-old","sessionId":"conv-new"}`)
	brokeredPrompt(t, dir, transcript)
	conv, _ := undecidedState(t)
	require.Equal(t, "conv-old", conv)

	recordFollowerFacts(t, "conv-new", transcript)
	TranscriptFactsRecorded("conv-new")
	conv, status := undecidedState(t)
	assert.Equal(t, "conv-new", conv)
	assert.Equal(t, StatusWorking, status)
}

// The replay is handed to the daemon's background work, never run on the
// caller: the caller is the transcript follower, which must not wait on a
// session's hook lock (an agent can hold it on purpose).
func TestUndecidedHook_ReplayNeverRunsOnTheFollower(t *testing.T) {
	dir, transcript := undecidedFixture(t, `{"type":"user","message":{"role":"user","content":"x"},"session_id":"conv-old","sessionId":"conv-new"}`)
	var queued []func()
	amb := BrokeredHookAmbient(BrokeredHookContext{AfterReply: func(f func()) { queued = append(queued, f) }})
	in := HookCallbackInput{HookEventName: "UserPromptSubmit", ConvID: "conv-new", Cwd: dir, TranscriptPath: transcript, Prompt: "hi"}
	require.NoError(t, DispatchHookEvent(context.Background(), in, "und-sess", amb, io.Discard))
	queued = nil

	recordFollowerFacts(t, "conv-new", transcript)
	TranscriptFactsRecorded("conv-new")
	conv, _ := undecidedState(t)
	assert.Equal(t, "conv-old", conv, "nothing applied on the follower's goroutine")
	require.Len(t, queued, 1, "the replay was handed off")

	queued[0]()
	conv, status := undecidedState(t)
	assert.Equal(t, "conv-new", conv)
	assert.Equal(t, StatusWorking, status)
}

// A hook held just after the follower recorded the facts (and replayed
// what was held then) is replayed at once, not stranded until the next fold.
func TestUndecidedHook_HeldAfterTheFactsArrivedIsReplayed(t *testing.T) {
	dir, transcript := undecidedFixture(t, `{"type":"user","message":{"role":"user","content":"x"},"session_id":"conv-old","sessionId":"conv-new"}`)
	recordFollowerFacts(t, "conv-new", transcript)
	amb := BrokeredHookAmbient(BrokeredHookContext{AfterReply: func(f func()) { f() }})
	holdUndecidedHook("und-sess", HookCallbackInput{HookEventName: "UserPromptSubmit", ConvID: "conv-new", Cwd: dir, TranscriptPath: transcript, Prompt: "hi"}, "und-sess", amb)

	conv, status := undecidedState(t)
	assert.Equal(t, "conv-new", conv)
	assert.Equal(t, StatusWorking, status)
}
