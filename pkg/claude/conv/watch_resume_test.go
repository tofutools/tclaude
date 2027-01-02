package conv

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// JOH-217 — the watch-mode resume (createSessionForConv) used to hardcode
// `claude --resume <id>`, so selecting a Codex conv in `conv ls -w` spawned
// `claude --resume <codex-id>`, which Claude Code can't resume → broken. These
// pin resumeLaunchCmd, the seam createSessionForConv now routes through: it must
// resolve the conv's recorded harness and build the launch command via that
// harness's Spawner, the same way the web-dashboard / agentd resume path does.

const (
	resumeConvClaude = "abcd1234-0000-0000-0000-000000000001"
	resumeConvCodex  = "019ec004-4250-79b1-9ade-ebaea4135453"
)

// A Codex conv must resume with Codex's `resume <id>` SUBCOMMAND form, never
// the Claude `--resume` flag — the exact regression JOH-217 fixes.
func TestResumeLaunchCmd_Codex(t *testing.T) {
	setupTestDB(t)
	cmd, _, h, err := resumeLaunchCmd("codex", resumeConvCodex[:8], resumeConvCodex, nil)
	require.NoError(t, err)
	require.NotNil(t, h)

	assert.Equal(t, "codex", h.Name, "resolved harness drives the saved SessionState.Harness")
	assert.Contains(t, cmd, "codex resume "+resumeConvCodex, "Codex resume uses the `codex resume <id>` subcommand")
	assert.NotContains(t, cmd, "claude --resume", "the old hardcoded Claude form must be gone for a Codex conv")
	assert.Contains(t, cmd, "TCLAUDE_SESSION_ID="+resumeConvCodex[:8], "identity env still carried, like the spawn path")
	assert.Contains(t, cmd, "--ask-for-approval never", "a legacy row is pinned to the daemon-safe default")
}

func TestResumeLaunchCmd_PreservesRecordedApprovalPosture(t *testing.T) {
	setupTestDB(t)
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: "resume-approval-source", ConvID: resumeConvCodex, Harness: harness.CodexName,
		ApprovalPolicy: harness.ApprovalOnRequest, ApprovalAutoReview: true,
	}))

	cmd, _, h, err := resumeLaunchCmd(harness.CodexName, resumeConvCodex[:8], resumeConvCodex, nil)
	require.NoError(t, err)
	assert.Contains(t, cmd, "--ask-for-approval on-request")
	assert.Contains(t, cmd, `approvals_reviewer="auto_review"`)

	state, err := resumeApprovalState(h, resumeConvCodex)
	require.NoError(t, err)
	assert.Equal(t, harness.ApprovalOnRequest, state.Policy)
	assert.True(t, state.AutoReview)
	assert.False(t, state.Reresolved, "a recorded posture is reproduced, not re-resolved")
}

func TestResumeLaunchCmd_PreservesUnmanagedPostureAfterSessionPrune(t *testing.T) {
	setupTestDB(t)
	// Exercise a Codex that accepts the saved policy, independent of PATH.
	bin := testutil.CanonicalTempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	const cwd = "/tmp/plain-codex-resume"
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: "plain-codex-pruned", ConvID: resumeConvCodex, Cwd: cwd,
		Harness: harness.CodexName, HarnessBuiltinMode: harness.SandboxReadOnly,
		ApprovalPolicy: harness.ApprovalUntrusted, ApprovalAutoReview: true,
	}))
	require.NoError(t, db.DeleteSession("plain-codex-pruned"))

	cmd, _, h, err := resumeLaunchCmd(harness.CodexName, resumeConvCodex[:8], resumeConvCodex, nil)
	require.NoError(t, err)
	assert.Contains(t, cmd, "--sandbox read-only")
	assert.Contains(t, cmd, "--ask-for-approval untrusted")
	assert.Contains(t, cmd, `approvals_reviewer="auto_review"`)
	mode, gotCwd := resumeSandboxState(resumeConvCodex)
	assert.Equal(t, harness.SandboxReadOnly, mode)
	assert.Equal(t, cwd, gotCwd)
	state, err := resumeApprovalState(h, resumeConvCodex)
	require.NoError(t, err)
	assert.Equal(t, harness.ApprovalUntrusted, state.Policy)
	assert.True(t, state.AutoReview)
}

// A Claude conv keeps its existing `claude --resume <id>` launch unchanged.
func TestResumeLaunchCmd_Claude(t *testing.T) {
	setupTestDB(t)
	cmd, _, h, err := resumeLaunchCmd("claude", resumeConvClaude[:8], resumeConvClaude, nil)
	require.NoError(t, err)
	require.NotNil(t, h)

	assert.Equal(t, "claude", h.Name)
	assert.Contains(t, cmd, "claude --resume "+resumeConvClaude)
	assert.NotContains(t, cmd, "codex resume")
	assert.Contains(t, cmd, "TCLAUDE_SESSION_ID="+resumeConvClaude[:8])
}

// An empty harness tag (a fresh-parse conv the DB layer would coalesce to
// "claude") resolves to the default harness, so legacy untagged convs keep
// working exactly as before.
func TestResumeLaunchCmd_EmptyHarnessDefaultsToClaude(t *testing.T) {
	setupTestDB(t)
	cmd, _, h, err := resumeLaunchCmd("", resumeConvClaude[:8], resumeConvClaude, nil)
	require.NoError(t, err)
	require.NotNil(t, h)

	assert.Equal(t, "claude", h.Name)
	assert.Contains(t, cmd, "claude --resume "+resumeConvClaude)
}

// An unknown / unspawnable harness tag fails with a clear error instead of
// silently spawning a broken `claude --resume` against a foreign conv id.
func TestResumeLaunchCmd_UnknownHarnessErrors(t *testing.T) {
	setupTestDB(t)
	cmd, _, h, err := resumeLaunchCmd("nope", resumeConvCodex[:8], resumeConvCodex, nil)
	require.Error(t, err)
	assert.Nil(t, h)
	assert.Empty(t, cmd)
	assert.Contains(t, err.Error(), resumeConvCodex, "the error names the conv that couldn't be resumed")
}

func TestResumeHarnessBuiltinModeForImplementationMapsOpenCodeTclaudeLayer(t *testing.T) {
	opencode, err := harness.Resolve(harness.OpenCodeName)
	require.NoError(t, err)

	got, err := resumeHarnessBuiltinModeForImplementation(
		opencode,
		harness.OpenCodeSandboxAccessControl,
		sandboxpolicy.ImplementationTclaudeLayer,
	)
	require.NoError(t, err)
	assert.Equal(t, harness.OpenCodeSandboxTclaudeLayer, got)
}

// Passthrough args (everything after `--`) ride SpawnSpec.ExtraArgs so the
// harness Spawner shell-quotes them — including for Codex, where they land
// after the `resume <id>` subcommand.
func TestResumeLaunchCmd_ExtraArgsPassthrough(t *testing.T) {
	setupTestDB(t)
	cmd, _, _, err := resumeLaunchCmd("codex", resumeConvCodex[:8], resumeConvCodex, []string{"--foo", "a b"})
	require.NoError(t, err)

	assert.Contains(t, cmd, "codex resume "+resumeConvCodex)
	assert.Contains(t, cmd, "--foo")
	assert.Contains(t, cmd, "'a b'", "an arg with a space is shell-quoted by the Spawner")
}

func TestResumeLaunchCmd_CodexRefusesUnsupportedRecordedApproval(t *testing.T) {
	setupTestDB(t)
	bin := testutil.CanonicalTempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "codex"), []byte(`#!/bin/sh
[ "$*" = "resume --ask-for-approval untrusted --help" ] || exit 1
echo "error: invalid value 'untrusted' for '--ask-for-approval <APPROVAL_POLICY>'" >&2
exit 2
`), 0700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID: "old-policy", ConvID: resumeConvCodex, Harness: harness.CodexName, ApprovalPolicy: harness.ApprovalUntrusted,
	}))
	cmd, _, _, err := resumeLaunchCmd(harness.CodexName, resumeConvCodex[:8], resumeConvCodex, nil)
	require.ErrorContains(t, err, "--ask-for-approval untrusted")
	require.Empty(t, cmd)
	state, err := resumeApprovalState(harness.MustGet(harness.CodexName), resumeConvCodex)
	require.NoError(t, err)
	require.Equal(t, harness.ApprovalUntrusted, state.Policy)
}
