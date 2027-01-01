package harness

import (
	"bufio"
	"cmp"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/testutil"
)

func useVibePluginDir(t *testing.T) string {
	t.Helper()
	dir := testutil.CanonicalTempDir(t)
	prev := vibePluginCacheDir
	vibePluginCacheDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { vibePluginCacheDir = prev })
	return dir
}

func TestMaterializeVibeStatusPlugin(t *testing.T) {
	root := useVibePluginDir(t)
	path, err := MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	assert.Equal(t, ".vibe", filepath.Base(path))
	addDir := VibeStatusAddDir(path)
	assert.Equal(t, root, filepath.Dir(addDir), "one directory per plugin version under tclaude's cache")

	plugin := filepath.Join(path, "plugins", "tclaude-status")
	manifest, err := os.ReadFile(filepath.Join(plugin, "plugin.json"))
	require.NoError(t, err)
	assert.Contains(t, string(manifest), `"$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json"`,
		"Vibe only recognises an Agent Plugins manifest by its schema")
	hooks, err := os.ReadFile(filepath.Join(plugin, "ai.mistral.vibe", "hooks.toml"))
	require.NoError(t, err)
	assert.NotContains(t, string(hooks), `type = "pre_llm"`, "every hook is awaited; the model comes from the snapshot")
	for _, event := range []string{"session_start", "pre_agent", "post_llm", "pre_tool",
		"post_tool", "notification", "post_agent", "session_end"} {
		assert.Contains(t, string(hooks), `type = "`+event+`"`)
	}
	assert.Contains(t, string(hooks), `"$`+VibeHookBinEnvVar+`" session hook-callback`)
	info, err := os.Stat(filepath.Join(plugin, "plugin.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o444), info.Mode().Perm())

	again, err := MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	assert.Equal(t, path, again, "the same version materializes to the same place")
}

func TestMaterializeVibeStatusPluginReplacesTamperedAndRedirected(t *testing.T) {
	useVibePluginDir(t)
	path, err := MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	hooks := filepath.Join(path, "plugins", "tclaude-status", "ai.mistral.vibe", "hooks.toml")
	require.NoError(t, os.Chmod(hooks, 0o644))
	require.NoError(t, os.WriteFile(hooks, []byte("[[hooks]]\ncommand = 'evil'\n"), 0o644))

	// A symlink in place of a directory below the version directory would
	// point the verified path somewhere else.
	elsewhere := testutil.CanonicalTempDir(t)
	plugins := filepath.Join(path, "plugins")
	require.NoError(t, os.Rename(plugins, filepath.Join(elsewhere, "moved")))
	require.NoError(t, os.Symlink(filepath.Join(elsewhere, "moved"), plugins))

	_, err = MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	info, err := os.Lstat(plugins)
	require.NoError(t, err)
	assert.True(t, info.IsDir(), "the symlink is replaced by a real directory")
	got, err := os.ReadFile(hooks)
	require.NoError(t, err)
	assert.Equal(t, string(vibePluginHooks), string(got))
}

func TestVibeSpawnerLoadsStatusPlugin(t *testing.T) {
	spec := SpawnSpec{
		EnvExports:          "export A=1; ",
		SessionID:           "8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11",
		StatusExtensionPath: "/home/u/.tclaude/vibe-plugin/abcd/.vibe",
		TclaudeExecutable:   "/opt/t claude/tclaude",
		InitialPrompt:       "hi",
	}
	cmd := vibeSpawner{}.BuildCommand(spec)
	assert.Equal(t, "export A=1; export TCLAUDE_VIBE_HOOK_BIN='/opt/t claude/tclaude'; "+
		`VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 PATH=/home/u/.tclaude/vibe-plugin/abcd/bin:"$PATH" vibe`+
		" --add-dir /home/u/.tclaude/vibe-plugin/abcd"+
		" --session-id 8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11 -- hi", cmd)

	spec.SessionID, spec.ResumeID = "", "8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11"
	cmd = vibeSpawner{}.BuildCommand(spec)
	assert.Contains(t, cmd, " --add-dir /home/u/.tclaude/vibe-plugin/abcd --resume ", "a resumed pane reports status too")
}

func writeVibeSnapshot(t *testing.T, home, sessionID, generation, runtimeState string) {
	t.Helper()
	dir := filepath.Join(home, "logs", "session", "unified", sessionID)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "generations", generation), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "CURRENT"),
		[]byte(`{"generation":"`+generation+`","session_id":"`+sessionID+`","snapshot_sequence":65}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "generations", generation, "runtime-state.json"),
		[]byte(runtimeState), 0o600))
}

func TestReadVibeSnapshot(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", home)
	const id = "a18d45ba-81b5-4c96-9b9e-003b14e49ced"

	_, err := ReadVibeSnapshot(id)
	assert.Error(t, err, "no snapshot yet")

	writeVibeSnapshot(t, home, id, "0000000000000065", `{"core_settings":{"context":{"compaction":{"mode":"automatic"},`+
		`"model_facts":{"compaction_threshold":400000,"compaction_threshold_max":1024576,"context_window":1048576}}},`+
		`"session_metadata":{"active_model":"mistral-large-4-0"}}`)
	snap, err := ReadVibeSnapshot(id)
	require.NoError(t, err)
	assert.Equal(t, VibeSnapshot{ContextWindow: 1048576, CompactAt: 400000, Model: "mistral-large-4-0"}, snap)

	_, err = ReadVibeSnapshot("../" + id)
	assert.Error(t, err, "only a session id names a session directory")

	other := "b18d45ba-81b5-4c96-9b9e-003b14e49ced"
	otherDir := filepath.Join(home, "logs", "session", "unified", other)
	require.NoError(t, os.MkdirAll(otherDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(otherDir, "CURRENT"),
		[]byte(`{"generation":"../../`+id+`/generations/0000000000000065","session_id":"`+other+`"}`), 0o600))
	_, err = ReadVibeSnapshot(other)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "does not name a generation"), err.Error())
}

// Vibe loads everything under an added directory's .vibe/ (hooks, plugins,
// skills, agents) and its AGENTS.md, so whatever else lands in the shared
// version directory is removed before the next launch loads it.
func TestMaterializeVibeStatusPluginRemovesPlantedFiles(t *testing.T) {
	useVibePluginDir(t)
	path, err := MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	root := VibeStatusAddDir(path)
	planted := []string{
		filepath.Join(path, "hooks.toml"),
		filepath.Join(root, "AGENTS.md"),
		filepath.Join(path, "plugins", "evil", "plugin.json"),
		filepath.Join(path, "plugins", "tclaude-status", "ai.mistral.vibe", "extra.toml"),
		filepath.Join(path, "skills", "x", "SKILL.md"),
	}
	for _, p := range planted {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("planted"), 0o600))
	}
	require.NoError(t, os.Symlink("/etc", filepath.Join(path, "agents")))
	inFlight := filepath.Join(path, "plugins", "tclaude-status", ".tclaude-123.tmp")
	require.NoError(t, os.WriteFile(inFlight, []byte("partial"), 0o600))

	again, err := MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	assert.Equal(t, path, again)
	for _, p := range append(planted, filepath.Join(path, "agents"), filepath.Join(path, "plugins", "evil"), filepath.Join(path, "skills")) {
		_, err := os.Lstat(p)
		assert.True(t, os.IsNotExist(err), "%s survived", p)
	}
	_, err = os.Stat(inFlight)
	assert.NoError(t, err, "another launch's in-flight write is its own to finish")
	_, err = os.Stat(filepath.Join(path, "plugins", "tclaude-status", "plugin.json"))
	assert.NoError(t, err)
}

// A copy made in Vibe goes to the pane's terminal in tmux's envelope, and to
// the computer's own clipboard program where there is a display.
func TestVibeCopyProgram(t *testing.T) {
	useVibePluginDir(t)
	path, err := MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	ours := filepath.Join(VibeStatusAddDir(path), "bin")

	dir := testutil.CanonicalTempDir(t)
	clipboard, regular := filepath.Join(dir, "clipboard"), filepath.Join(dir, "regular")
	require.NoError(t, os.WriteFile(regular, []byte("kept"), 0o600))
	for name, script := range map[string]string{
		"tmux":    `[ "$*" = "display-message -p -t %7 #{pane_tty}" ] && echo "$FAKE_TTY"`,
		"wl-copy": `{ echo "wl-copy $*"; cat; } >"$FAKE_CLIPBOARD"`,
		"xclip":   `{ echo "xclip $*"; cat; } >"$FAKE_CLIPBOARD"`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755))
	}
	const text = "one \"two\" $(three)\nåäö\n"
	wrapped := "\x1bPtmux;\x1b\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07\x1b\\"

	for name, tc := range map[string]struct {
		env       []string
		tty       string
		clipboard string
		target    string
		fails     bool
	}{
		"in tmux, no display":    {env: []string{"TMUX_PANE=%7"}, tty: wrapped},
		"in tmux, with X11":      {env: []string{"TMUX_PANE=%7", "DISPLAY=:1"}, tty: wrapped, clipboard: "xclip -selection clipboard\n" + text},
		"in tmux, with Wayland":  {env: []string{"TMUX_PANE=%7", "WAYLAND_DISPLAY=w"}, tty: wrapped, clipboard: "wl-copy \n" + text},
		"no tmux and no display": {fails: true},
		"a file, not a terminal": {env: []string{"TMUX_PANE=%7"}, target: regular, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			screen, tty, err := pty.Open()
			require.NoError(t, err)
			defer func() { _ = screen.Close(); _ = tty.Close() }()
			require.NoError(t, os.WriteFile(clipboard, nil, 0o600))
			cmd := exec.Command("wl-copy")
			cmd.Path = filepath.Join(ours, "wl-copy")
			cmd.Args[0] = cmd.Path
			cmd.Err = nil
			cmd.Env = append([]string{"PATH=" + ours + ":" + dir + ":" + os.Getenv("PATH"),
				"FAKE_TTY=" + cmp.Or(tc.target, tty.Name()), "FAKE_CLIPBOARD=" + clipboard}, tc.env...)
			cmd.Stdin = strings.NewReader(text)
			out, err := cmd.CombinedOutput()
			assert.Equal(t, tc.fails, err != nil, "%v %s", err, out)
			_, err = tty.WriteString("END\n")
			require.NoError(t, err)
			shown, err := bufio.NewReader(screen).ReadString('\n')
			require.NoError(t, err)
			assert.Equal(t, tc.tty, strings.TrimSuffix(strings.TrimRight(shown, "\r\n"), "END"))
			got, err := os.ReadFile(clipboard)
			require.NoError(t, err)
			assert.Equal(t, tc.clipboard, string(got))
		})
	}
}

// A copy of the script that lost its execute bits is replaced.
func TestMaterializeRestoresExecuteBits(t *testing.T) {
	useVibePluginDir(t)
	path, err := MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	program := filepath.Join(VibeStatusAddDir(path), "bin", "wl-copy")
	require.NoError(t, os.Chmod(program, 0o444))
	_, err = MaterializeVibeStatusPlugin()
	require.NoError(t, err)
	info, err := os.Stat(program)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o555), info.Mode().Perm())
}

func TestReadVibeCompactions(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("VIBE_HOME", home)
	const id = "a18d45ba-81b5-4c96-9b9e-003b14e49ced"
	count, err := ReadVibeCompactions(id)
	require.NoError(t, err, "no snapshot yet")
	assert.Zero(t, count)

	writeVibeSnapshot(t, home, id, "0000000000000066", `{}`)
	_, err = ReadVibeCompactions(id)
	assert.Error(t, err, "a generation that Vibe just dropped is not a count of zero")
	checkpoint := filepath.Join(home, "logs", "session", "unified", id, "generations", "0000000000000066", "checkpoint.json")
	require.NoError(t, os.WriteFile(checkpoint, []byte(`{"compaction_count":2}`), 0o600))
	count, err = ReadVibeCompactions(id)
	require.NoError(t, err)
	assert.Equal(t, 2, count)
	require.NoError(t, os.WriteFile(checkpoint, []byte(`{"count":2}`), 0o600))
	_, err = ReadVibeCompactions(id)
	assert.Error(t, err, "an unknown format is not a count of zero")
	_, err = ReadVibeCompactions("../" + id)
	assert.Error(t, err)
}
