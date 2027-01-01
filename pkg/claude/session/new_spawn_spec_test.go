package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/common"
)

// Only a constructed-root tclaude-layer launch carries the agentd socket it
// selected into the launch shell; every other launch starts from the
// profile's environment alone.
func TestLaunchShellEnvironmentCarriesTheSelectedSocketOnlyBehindAConstructedRoot(t *testing.T) {
	env := map[string]string{agentipc.SocketEnv: "/run/agentd.sock"}

	got := launchShellEnvironment(nil, true, sandboxpolicy.RootConstructed, env)
	assert.Equal(t, map[string]string{agentipc.SocketEnv: "/run/agentd.sock"}, got)

	assert.Empty(t, launchShellEnvironment(nil, false, sandboxpolicy.RootConstructed, env), "no outer layer")
	assert.Empty(t, launchShellEnvironment(nil, true, sandboxpolicy.RootHostInherited, env), "host root")
	assert.Empty(t, launchShellEnvironment(nil, true, sandboxpolicy.RootConstructed, map[string]string{}), "no socket selected")
}

// pi's live-status extension: the spec points at it, a walled pi gets its own
// agent dir and the extension's dir as a read path, and behind a constructed
// root the extension reaches tclaude where the sandbox puts it. A harness
// without an extension is left as built.
func TestFinishHarnessSpawnSpec(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	// pi resolves its agent dir from this before HOME; a run inside a pi pane
	// must not reach the real one.
	t.Setenv(harness.PiAgentDirEnvVar, t.TempDir())

	claude := harness.MustGet(harness.DefaultName)
	spec := harness.SpawnSpec{SessionID: "conv-claude"}
	paths, err := FinishHarnessSpawnSpec(claude, &spec, "/managed",
		true, sandboxpolicy.RootConstructed, "", nil)
	require.NoError(t, err)
	assert.Empty(t, paths)
	assert.Equal(t, harness.SpawnSpec{SessionID: "conv-claude"}, spec, "claude registers nothing here")

	pi := harness.MustGet(harness.PiName)
	if pi.StatusExtension == nil {
		t.Skip("pi has no status extension in this build")
	}
	spec = harness.SpawnSpec{SessionID: "conv-pi", TclaudeExecutable: "/usr/bin/tclaude"}
	paths, err = FinishHarnessSpawnSpec(pi, &spec, "/managed",
		true, sandboxpolicy.RootConstructed, "", nil)
	require.NoError(t, err)
	assert.Equal(t, "/managed", spec.ManagedInstructionsRoot)
	assert.NotEmpty(t, spec.HarnessStateDir, "a walled pi runs against its own agent dir")
	require.NotEmpty(t, spec.StatusExtensionPath)
	assert.Equal(t, []string{filepath.Dir(spec.StatusExtensionPath)}, paths)
	assert.Equal(t, tclaudeLayerConstructedRootTclaudePath, spec.TclaudeExecutable)

	spec = harness.SpawnSpec{SessionID: "conv-pi-host", TclaudeExecutable: "/usr/bin/tclaude"}
	paths, err = FinishHarnessSpawnSpec(pi, &spec, "", false, sandboxpolicy.RootHostInherited, "", nil)
	require.NoError(t, err)
	assert.Empty(t, paths, "without tclaude's sandbox nothing needs mounting")
	assert.Empty(t, spec.HarnessStateDir)
	assert.Equal(t, "/usr/bin/tclaude", spec.TclaudeExecutable)
}

func TestPiToolsRequireGate(t *testing.T) {
	pi := *harness.MustGet(harness.PiName)
	pi.StatusExtension = func() (string, error) { return "", errors.New("cannot materialize gate") }
	for _, mode := range []string{"ask", "deny"} {
		spec := harness.SpawnSpec{ToolGovernance: mode}
		_, err := FinishHarnessSpawnSpec(&pi, &spec, "", false, sandboxpolicy.RootHostInherited, "", nil)
		require.ErrorContains(t, err, "cannot materialize gate")
	}
}

// The session's upload folder reaches the command line of the harnesses that
// take one, and only theirs.
func TestPrepareUploadDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, harness.EnsureGeminiDirTrustedForLaunch(nil, "", home))
	for name, want := range map[string]string{
		harness.PiName:      "export " + harness.PiUploadDirEnvVar + "=%s; ",
		harness.GeminiName:  " --include-directories=%s",
		harness.DefaultName: "",
	} {
		h := harness.MustGet(name)
		spec := harness.SpawnSpec{SessionID: "conv", StatusExtensionPath: "/x/ext"}
		created := PrepareUploadDir(h, &spec, "session-"+name, nil)
		assert.Equal(t, created, spec.UploadDir)
		assert.Empty(t, PrepareUploadDir(h, &spec, "session-"+name, nil), "only the call that made it may undo it")
		command := h.Spawn.BuildCommand(spec)
		if want == "" {
			assert.Empty(t, spec.UploadDir)
			continue
		}
		require.DirExists(t, spec.UploadDir)
		assert.Contains(t, command, fmt.Sprintf(want, spec.UploadDir))
	}
}

// Gemini asks about a folder added to its workspace, so without trust for it
// the folder is made but not named to Gemini.
func TestPrepareUploadDirLeavesGeminiUnasked(t *testing.T) {
	h := harness.MustGet(harness.GeminiName)
	named := func(overrides ...sandboxpolicy.EnvironmentEntry) bool {
		t.Helper()
		spec := harness.SpawnSpec{}
		PrepareUploadDir(h, &spec, "session", overrides)
		require.DirExists(t, common.SpawnAttachmentsPrivateDir("session"))
		return spec.UploadDir != ""
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	assert.False(t, named(), "nothing is trusted")
	project := filepath.Join(home, "project")
	require.NoError(t, os.MkdirAll(project, 0o700))
	require.NoError(t, prepareLaunchDirTrust(h, &NewParams{TrustDir: true}, nil, nil, project))
	assert.False(t, named(), "--trust-dir speaks of the launch directory only")
	require.NoError(t, harness.EnsureGeminiDirTrustedForLaunch(nil, "", common.SpawnAttachmentsPrivateBase()))
	assert.True(t, named(), "the person trusts the upload folders")
	assert.False(t, named(sandboxpolicy.EnvironmentEntry{Name: harness.GeminiHomeEnvVar, Value: filepath.Join(home, "other")}), "another home has its own rules")

	other := filepath.Join(home, "other", ".gemini")
	require.NoError(t, os.MkdirAll(other, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(other, "settings.json"), []byte(`{"security":{"folderTrust":{"enabled":false}}}`), 0o600))
	assert.True(t, named(sandboxpolicy.EnvironmentEntry{Name: harness.GeminiHomeEnvVar, Value: filepath.Join(home, "other")}), "folder trust is off")
}
