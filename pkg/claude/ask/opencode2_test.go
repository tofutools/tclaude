package ask

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestAskOpenCode2Standalone(t *testing.T) {
	setupAskTestDB(t)
	dir := testutil.CanonicalTempDir(t)
	binary := filepath.Join(dir, "opencode2")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OPENCODE_DB", "legacy")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "legacy")
	t.Setenv("XDG_DATA_HOME", "legacy")
	f := &fakeRun{answer: "ok\n", started: true}
	f.install(t)
	in := ttyInput("term", dir, "--leading")
	in.Harness = harness.OpenCode2Name
	aio, out, _ := io2buf()
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\necho 1.0.0\n"), 0755))
	require.ErrorContains(t, runAsk(in, aio), "expected OpenCode 2")
	in.ForceInteractive = true
	require.ErrorContains(t, runAsk(in, aio), "print mode only")
	require.Empty(t, f.plans)
	in.ForceInteractive = false
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\necho 'opencode v2.7.0'\n"), 0755))
	require.NoError(t, runAsk(in, aio))
	require.Equal(t, "ok\n", out.String())
	thread, err := db.GetAskThread("term", dir)
	require.NoError(t, err)
	require.NotNil(t, thread)
	require.True(t, harness.IsPrefixedLaunchID(thread.ConvID))
	require.Equal(t, []string{binary, "run", "--standalone", "--session", thread.ConvID, "--agent", "plan", "--", "--leading"}, f.last().Argv)
	require.Contains(t, f.last().Env, "XDG_DATA_HOME="+filepath.Join(os.Getenv("HOME"), ".local/share/tclaude-opencode2"))
	require.Contains(t, f.last().Env, `OPENCODE_CONFIG_CONTENT={"agent":{"plan":{"permission":{"*":"deny","read":"allow","glob":"allow","grep":"allow"}}}}`)
	for _, e := range f.last().Env {
		require.False(t, strings.HasPrefix(e, "OPENCODE_DB=") || e == "OPENCODE_CONFIG_CONTENT=legacy" || e == "XDG_DATA_HOME=legacy")
	}
	forceConvExists(t, true)
	require.ErrorContains(t, runAsk(in, aio), "missing history")
	require.Len(t, f.plans, 1)
}
