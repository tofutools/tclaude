package harness

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestOpenCode2SeparateLaunch(t *testing.T) {
	v1 := MustGet(OpenCodeName)
	h, err := ResolveSpawnable(OpenCode2Name)
	require.NoError(t, err)
	dir := testutil.CanonicalTempDir(t)
	t.Setenv("PATH", dir)
	binary := filepath.Join(dir, h.Spawn.Binary())
	require.NoError(t, os.WriteFile(filepath.Join(dir, v1.Spawn.Binary()), []byte("#!/bin/sh\necho 1.19.6\n"), 0755))
	require.True(t, Installed(v1))
	require.False(t, Installed(h))
	for _, version := range []string{"1.19.6", "opencode v3.0.0", "2.invalid", "opencode v2.7.0"} {
		require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\necho "+version+"\n"), 0755))
		err = h.CheckVersion(binary)
		if version == "opencode v2.7.0" {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
	require.True(t, Installed(h))
	require.Error(t, ValidateLaunchExtraArgs(h, []string{"--continue"}))
	id := h.FreshLaunchID("d543fd02-c14f-4519-b4ea-37583c5cb459")
	require.True(t, h.AcceptsServerID(id))
	require.False(t, v1.AcceptsServerID(id))
	require.False(t, h.AcceptsServerID("ses_abc"))
	require.True(t, v1.AcceptsServerID("ses_abc"))
	require.NoError(t, os.WriteFile(binary, []byte(`#!/bin/sh
[ "$XDG_CONFIG_HOME" = /test/config ] && [ "$XDG_CACHE_HOME" = /test/cache ] && [ -z "$OPENCODE_DB" ] || exit 3
if [ "$1" = session ]; then
 [ "$2" = export ] && [ "$3" = --standalone ] && [ "$4" = "$EXISTS" ]
 exit $?
fi
printf '%s\n' "$XDG_DATA_HOME" "$@"
`), 0755))
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", "/test/config")
	t.Setenv("XDG_CACHE_HOME", "/test/cache")
	t.Setenv("OPENCODE_DB", "/test/v1")
	s := SpawnSpec{ExecutablePath: binary, SessionID: id, InitialPrompt: "--dash ' $(exit 4)\nnext"}
	run := func() (string, error) {
		out, err := exec.Command("/bin/sh", "-c", h.Spawn.BuildCommand(s)).Output()
		return string(out), err
	}
	want := dir + "/.local/share/tclaude-opencode2\n--standalone\n--session\n" + id + "\n--prompt=" + s.InitialPrompt + "\n"
	got, err := run()
	require.NoError(t, err)
	require.Equal(t, want, got)
	s.SessionID, s.ResumeID = "", id
	got, err = run()
	require.Error(t, err)
	require.Empty(t, got)
	t.Setenv("EXISTS", id)
	got, err = run()
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestOpenCode2PrivateServer(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires zsh as shipped on macOS")
	}
	dir := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", dir)
	t.Setenv("OPENCODE_PASSWORD", "inherited")
	binary := filepath.Join(dir, "OpenCode 2")
	require.NoError(t, os.WriteFile(binary, []byte(`#!/bin/sh
set -eu
[ "${#OPENCODE_PASSWORD}" -eq 64 ]
case "$1" in
 serve)
  test "$*" = "serve --stdio --hostname 127.0.0.1 --port 49152"
  printf '%s\n' '{"url":"http://127.0.0.1:'"${READY_PORT:-49152}"'"}'
  cat >/dev/null
  ;;
 session)
  test "$*" = "session export --server http://127.0.0.1:49152 ses_existing"
  exit "${EXPORT_EXIT:-0}"
  ;;
 *)
  test "$#" -eq 5
  printf '%s\n' "$@"
  ;;
esac
`), 0700))
	spec := SpawnSpec{ExecutablePath: binary, ResumeID: "ses_existing", InitialPrompt: "hello ' $(exit 2)", OpenCode2PrivatePort: 49152}
	command := MustGet(OpenCode2Name).Spawn.BuildCommand(spec)
	run := func() (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", strings.Replace(command, "/bin/zsh", zsh, 1))
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run()
	require.NoError(t, err, out)
	require.Equal(t, "--session\nses_existing\n--prompt="+spec.InitialPrompt+"\n--server\nhttp://127.0.0.1:49152\n", out)
	t.Setenv("EXPORT_EXIT", "1")
	out, err = run()
	require.Error(t, err)
	require.Empty(t, out)
	t.Setenv("EXPORT_EXIT", "0")
	t.Setenv("READY_PORT", "49153")
	out, err = run()
	require.Error(t, err)
	require.Contains(t, out, "assigned port")
}
