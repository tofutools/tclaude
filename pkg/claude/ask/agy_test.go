package ask

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestAskAntigravity(t *testing.T) {
	setupAskTestDB(t)
	dir := testutil.CanonicalTempDir(t)
	bin := filepath.Join(dir, "agy")
	t.Setenv("PATH", dir)
	const id = "a1234567-0000-4000-8000-0123456789ab"
	const result = `{"conversation_id":"` + id + `","response":"ok\n","status":"SUCCESS","usage":{"total_tokens":27}}`
	f := &fakeRun{started: true, answer: result}
	f.install(t)
	in := ttyInput("term", dir, "--leading")
	in.ExplicitHarness = "agy"
	in.Model = "sonnet"
	in.ExplicitModel = "gemini-4-carbon"
	aio, out, _ := io2buf()
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho 1.6.6\n"), 0755))
	require.ErrorContains(t, runAsk(in, aio), "1.6.7")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho 1.6.7\n"), 0755))
	in.ForceInteractive = true
	require.ErrorContains(t, runAsk(in, aio), "print mode only")
	in.ForceInteractive = false
	in.ExplicitEffort = "high"
	require.ErrorContains(t, runAsk(in, aio), "effort")
	in.ExplicitEffort = ""
	require.Empty(t, f.plans)
	for _, invalid := range []string{"garbage", `{"status":"ERROR","error":"timeout"}`, `{"status":"SUCCESS","response":"oops"}`, result + result} {
		f.answer = invalid
		require.Error(t, runAsk(in, aio))
		require.Empty(t, out.String())
	}
	f.answer = result
	f.err = context.Canceled
	require.ErrorIs(t, runAsk(in, aio), context.Canceled)
	thread, err := db.GetAskThread(in.TermKey, dir)
	require.NoError(t, err)
	require.Nil(t, thread)
	f.err = nil
	require.NoError(t, runAsk(in, aio))
	args := f.last().Argv
	require.Equal(t, "ok\n", out.String())
	require.Contains(t, args, "--print=--leading")
	require.Contains(t, args, "--print-timeout=5m")
	require.Contains(t, args, "gemini-4-carbon")
	settings, ok := argvValue(args, "--settings")
	require.True(t, ok)
	for _, rule := range []string{"read_file", "write_file", "command", "mcp", "read_url", "execute_url", "unsandboxed"} {
		require.Contains(t, settings, rule+"(*)")
	}
	in.ExplicitHarness = "codex"
	require.ErrorContains(t, runAsk(in, aio), "--new")
	in.ExplicitHarness, in.ExplicitModel = "", ""
	out.Reset()
	f.answer = `{"conversation_id":"b1234567-0000-4000-8000-0123456789ab","response":"wrong","status":"SUCCESS"}`
	require.Error(t, runAsk(in, aio))
	require.Empty(t, out.String())
	f.answer = result
	require.NoError(t, runAsk(in, aio))
	resume, ok := argvValue(f.last().Argv, "--conversation")
	require.True(t, ok)
	require.Equal(t, id, resume)
	require.NotContains(t, f.last().Argv, "--model")
	require.Equal(t, "ok\n", out.String())
	h, err := harness.ResolveAsk("agy")
	require.NoError(t, err)
	require.Empty(t, h.Ask.BuildAskArgv(harness.AskSpec{Print: true, Ephemeral: true}))
	require.Empty(t, h.Ask.BuildAskArgv(harness.AskSpec{Print: true, LaunchPosture: &harness.SpawnSpec{}}))
}

func TestAskExplicitClaudeKeepsBuiltins(t *testing.T) {
	setupAskTestDB(t)
	f := &fakeRun{started: true, answer: "ok"}
	f.install(t)
	in := ttyInput("term", testutil.CanonicalTempDir(t), "q")
	in.Harness, in.Model, in.ExplicitHarness = "vibe", "other", "claude"
	aio, _, _ := io2buf()
	require.NoError(t, runAsk(in, aio))
	require.Contains(t, f.last().Argv, "sonnet")
	require.Contains(t, f.last().Argv, "medium")
}

func TestAskAgyClosedPipeKeepsThread(t *testing.T) {
	setupAskTestDB(t)
	dir := testutil.CanonicalTempDir(t)
	t.Setenv("PATH", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\necho 1.6.7\n"), 0755))
	f := &fakeRun{started: true, answer: `{"conversation_id":"b1234567-0000-4000-8000-0123456789ab","response":"ok","status":"SUCCESS"}`}
	f.install(t)
	in := ttyInput("term", dir, "q")
	in.ExplicitHarness = "agy"
	aio, _, _ := io2buf()
	reader, writer := io.Pipe()
	require.NoError(t, reader.Close())
	aio.Stdout = writer
	require.ErrorIs(t, runAsk(in, aio), io.ErrClosedPipe)
	thread, err := db.GetAskThread(in.TermKey, dir)
	require.NoError(t, err)
	require.NotNil(t, thread)
	require.Equal(t, "b1234567-0000-4000-8000-0123456789ab", thread.ConvID)
}
