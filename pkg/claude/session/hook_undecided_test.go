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
	undecidedHooks.bySession = map[string]undecidedHook{}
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
	h := undecidedHooks.bySession["und-sess"]
	h.at = time.Now().Add(-undecidedHookTTL - time.Second)
	undecidedHooks.bySession["und-sess"] = h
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
