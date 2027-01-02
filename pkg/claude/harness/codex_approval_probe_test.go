package harness

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestCodexApprovalProbeNeedsExplicitRejection(t *testing.T) {
	bin := testutil.CanonicalTempDir(t)
	exe := filepath.Join(bin, "codex")
	t.Setenv("PATH", bin)
	t.Setenv("TCLAUDE_HUMAN_TOKEN", "test-only")
	spec := SpawnSpec{ApprovalPolicy: ApprovalUntrusted, ExecutablePath: exe}
	check := codexApproval{}.CheckPaneApproval
	require.NoError(t, check(spec))
	for _, tc := range []struct {
		stderr   string
		code     string
		rejected bool
	}{
		{"error: invalid value 'untrusted' for '--ask-for-approval <APPROVAL_POLICY>'", "2", true},
		{"error: invalid value 'untrusted' for '--ask-for-approval <APPROVAL_POLICY>'", "1", false},
		{"error: invalid value 'on-failure' for '--ask-for-approval <APPROVAL_POLICY>'", "2", false},
		{"error: invalid value 'untrusted' for '--sandbox <MODE>'", "2", false},
		{"unrecognized option", "2", false},
	} {
		script := `#!/bin/sh
[ -z "$TCLAUDE_HUMAN_TOKEN" ] && [ "$CODEX_HOME" = "$HOME" ] && [ "$PWD" -ef "$HOME" ] || exit 1
echo warning >&2
echo "` + tc.stderr + `" >&2
exit ` + tc.code + "\n"
		require.NoError(t, os.WriteFile(exe, []byte(script), 0700))
		err := check(spec)
		if tc.rejected {
			require.ErrorContains(t, err, "--ask-for-approval untrusted")
		} else {
			require.NoError(t, err)
		}
	}
}

func TestCodexApprovalProbeSkipsOtherPoliciesAndCustomCommands(t *testing.T) {
	bin := testutil.CanonicalTempDir(t)
	marker := filepath.Join(bin, "called")
	exe := filepath.Join(bin, "codex")
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\n: > \""+marker+"\"\n"), 0700))
	t.Setenv("PATH", bin)
	for _, spec := range []SpawnSpec{
		{}, {ApprovalPolicy: ApprovalOnRequest}, {ApprovalPolicy: ApprovalNever},
		{ApprovalPolicy: ApprovalUntrusted, PreLaunchScript: "echo setup"},
		{ApprovalPolicy: ApprovalOnFailure, ShellEnvironment: map[string]string{"PATH": bin}},
	} {
		require.NoError(t, codexApproval{}.CheckPaneApproval(spec))
	}
	require.NoFileExists(t, marker)
}
