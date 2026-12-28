package testharness

import (
	"context"
	_ "embed"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/session"
)

// claudeForkHead is the head of a real Claude Code 2.1.332 /fork transcript,
// scrubbed to its structure, with {{PARENT}} and {{FORK}} for the two
// conv-ids: the fork's preamble, its `derived-from` record (via
// "background"), the <fork-source> notice, then history copied from the
// parent, whose entries keep session_id=<parent> next to sessionId=<fork>.
//
//go:embed testdata/claude-fork/fork-head.jsonl.tmpl
var claudeForkHead string

// Fork models Claude Code's /fork (2.1.212+): the conversation is copied
// into a NEW background session, a separate process the Claude Code daemon
// hosts, while this session keeps going. The fork's transcript lands beside
// this one, and its hooks fire as a fresh session (SessionStart
// source=fork, then its own turn).
//
// The fork inherits the environment of the process that spawned its
// daemon-hosted spare, so its hooks carry envSessionID: this session's own
// TCLAUDE_SESSION_ID when it spawned the daemon, or another agent's when
// that agent's daemon hosts the spare (both observed). amb is where the hooks
// fired from; HookAmbient{} is an unknown harness pid, which is what a native
// Claude Code install (an executable named after its version) reports.
//
// Returns the fork's conv-id, or "" if its transcript could not be written.
func (c *CCSim) Fork(envSessionID string, amb session.HookAmbient) string {
	c.mu.Lock()
	parent, cwd, dir := c.ConvID, c.Cwd, filepath.Dir(c.JsonlPath)
	c.mu.Unlock()

	fork := generateConvID()
	transcript := filepath.Join(dir, fork+".jsonl")
	head := strings.NewReplacer("{{PARENT}}", parent, "{{FORK}}", fork).Replace(claudeForkHead)
	if err := os.WriteFile(transcript, []byte(head), 0o600); err != nil {
		return ""
	}
	// agentd's transcript follower folds the new file before its next hook
	// can rely on it; model it having caught up.
	_ = convops.FollowAndUpsertFile(transcript)
	for _, ev := range []session.HookCallbackInput{
		{HookEventName: "SessionStart", Source: "fork"},
		{HookEventName: "UserPromptSubmit"},
		{HookEventName: "Stop"},
	} {
		ev.ConvID, ev.Cwd, ev.TranscriptPath = fork, cwd, transcript
		_ = session.DispatchHookEvent(context.Background(), ev, envSessionID, amb, io.Discard)
	}
	return fork
}

// Branch models Claude Code's /branch: the SAME process switches to a copy
// of the conversation under a new conv-id (formerly named /fork; hooks report
// it as SessionStart source=fork). amb is the hook's harness process, which
// for /branch is this session's own.
func (c *CCSim) Branch(amb session.HookAmbient) string {
	return c.rotateInProcess("fork", amb)
}

// RemoteControlHandoff models Claude Code's /remote-control bridge handoff:
// the same process rotates to a fresh conv-id holding a copy of the history,
// announced only by SessionStart(source=startup).
func (c *CCSim) RemoteControlHandoff() string {
	return c.rotateInProcess("startup", session.HookAmbient{})
}

// rotateInProcess moves this session onto a fresh conv-id whose transcript
// copies the old conv's history, then fires SessionStart(source) and a turn
// on it from amb.
func (c *CCSim) rotateInProcess(source string, amb session.HookAmbient) string {
	c.mu.Lock()
	oldConv, cwd, sessionID := c.ConvID, c.Cwd, c.SessionID
	newConv := generateConvID()
	c.ConvID = newConv
	c.JsonlPath = filepath.Join(filepath.Dir(c.JsonlPath), newConv+".jsonl")
	c.mu.Unlock()

	_ = c.AppendTurn(map[string]any{
		"type": "user", "message": map[string]any{"role": "user", "content": "earlier turn"},
		"session_id": oldConv, "sessionId": newConv, "timestamp": now(),
	})
	// The follower catches up with the copied history (see Fork).
	_ = convops.FollowAndUpsertFile(c.JsonlPath)
	for _, ev := range []session.HookCallbackInput{
		{HookEventName: "SessionStart", Source: source},
		{HookEventName: "UserPromptSubmit"},
	} {
		ev.ConvID, ev.Cwd, ev.TranscriptPath = newConv, cwd, c.JsonlPath
		_ = session.DispatchHookEvent(context.Background(), ev, sessionID, amb, io.Discard)
	}
	return newConv
}
