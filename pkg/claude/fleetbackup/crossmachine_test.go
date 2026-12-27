package fleetbackup_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup/fleetbackuptest"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

// A Linux machine's backup, restored for another user in another home folder.
// OLD in a file's text stands for the old home folder.
func TestRestoreForAnotherUserOnAnotherMachine(t *testing.T) {
	eachStore(t, func(t *testing.T, cfg config.BackupConfig, store fleetbackup.Store) {
		top := testutil.CanonicalTempDir(t)
		// The new user's name starts with the old one's.
		old, home := filepath.Join(top, "home/al"), filepath.Join(top, "Users/alice")
		work, elsewhere := filepath.Join(old, "git/x.y"), filepath.Join(top, "data/repos/z")
		fleetbackuptest.IsolateHarnessDirs(t)
		require.NoError(t, os.MkdirAll(work, 0o700))
		t.Setenv("HOME", old)
		db.ResetForTest()
		t.Cleanup(db.ResetForTest)

		git := func(dir string, args ...string) {
			cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@b"}, args...)...)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
		}
		git(work, "init", "-q", "-b", "main")
		git(work, "commit", "-q", "--allow-empty", "-m", "x")
		git(work, "remote", "add", "origin", "https://al:hunter2@example.com/x.git")
		git(work, "worktree", "add", "-q", "-b", "feature", filepath.Join(old, "git/x-feature"))

		text := func(s string) string {
			return strings.NewReplacer("OLD", old, "ENC", convops.PathToProjectDir(work)).Replace(s)
		}
		said := `{"type":"user","cwd":"OLD/git/x.y","message":{"content":"look in OLD/git/x.y"},"input":{"cwd":"OLD/other"}}`
		codexLine := `{"type":"session_meta","payload":{"id":"c2","cwd":"OLD/git/x.y"}}`
		for rel, content := range map[string]string{
			".claude/projects/" + convops.PathToProjectDir(work) + "/conv-1.jsonl":          said + "\n" + `{"torn":"OLD/`,
			".claude/projects/" + convops.PathToProjectDir(old+"/git/unknown") + "/m.md":    "OLD",
			".claude/projects/" + convops.PathToProjectDir(top+"/home/al-ice") + "/n.jsonl": `{"cwd":"OLD-ice"}`,
			".claude/settings.json":                   `{"hooks":[{"command":"OLD/bin/h --in OLD/x"}], "a": "OLD-ice"}`,
			".codex/config.toml":                      "[projects.\"OLD/git/x.y\"]\ntrust_level = \"trusted\"\n",
			".codex/sessions/2026/r.jsonl":            codexLine,
			".copilot/session-state/s/workspace.yaml": "id: s\ncwd: OLD/git/x.y\nname: OLD is broken\n",
			".gemini/projects.json":                   `{"projects":{"OLD/git/x.y":"x"}}`,
			".gemini/tmp/x/.project_root":             "OLD/git/x.y",
			".pi/agent/sessions/" + harness.PiSessionDirName(work) + "/1_p.jsonl": `{"type":"session","cwd":"OLD/git/x.y"}`,
			".tclaude/data/config.json": `{"backup":{"extra_folders":["OLD/notes"]}}`,
		} {
			write(t, old, rel, text(content))
		}
		conv := filepath.Join(old, ".claude/projects", convops.PathToProjectDir(work), "conv-1.jsonl")
		then := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
		require.NoError(t, os.Chtimes(conv, then, then))
		require.NoError(t, os.MkdirAll(filepath.Join(old, ".claude/skills"), 0o700))
		require.NoError(t, os.Symlink(filepath.Join(old, ".claude/settings.json"), filepath.Join(old, ".claude/skills/link")))

		codex, err := sql.Open("sqlite", filepath.Join(old, ".codex/state_5.sqlite"))
		require.NoError(t, err)
		_, err = codex.Exec(text(`CREATE TABLE threads(id TEXT PRIMARY KEY, cwd TEXT, title TEXT, sandbox_policy TEXT);
			INSERT INTO threads VALUES('c2', 'OLD/git/x.y', 'see OLD/a', '{"writable_roots":["OLD/git"]}')`))
		require.NoError(t, err)
		require.NoError(t, codex.Close())

		d, err := db.Open()
		require.NoError(t, err)
		for _, q := range []string{
			"INSERT INTO agents(agent_id, current_conv_id, created_at, initial_spawn_config) VALUES('agt_1', 'conv-1', 1, '{\"cwd\":\"OLD/git/x.y\",\"initial_message\":\"OLD/git/x.y needs work\"}')",
			"INSERT INTO agents(agent_id, current_conv_id, created_at) VALUES('agt_2', 'conv-2', 1)",
			"INSERT INTO agent_groups(name, created_at, default_cwd) VALUES('team', 1, '" + elsewhere + "')",
			"INSERT INTO sessions(id, tmux_session, pid, cwd, conv_id, status, created_at, updated_at) VALUES('s1', 't1', 1, 'OLD/git/x.y', 'conv-1', 'working', 1, 1)",
			"INSERT INTO sessions(id, tmux_session, pid, cwd, conv_id, status, created_at, updated_at) VALUES('s2', 't2', 1, 'OLD/git/x-feature', 'conv-2', 'idle', 1, 1)",
			"INSERT INTO conv_index(conv_id, project_dir, full_path, project_path, file_mtime, file_size, indexed_at) VALUES('conv-1', 'OLD/.claude/projects/ENC', 'OLD/.claude/projects/ENC/conv-1.jsonl', 'OLD/git/x.y', 1, 1, 1)",
			"INSERT INTO sandbox_profiles(name, filesystem_json, environment_json, created_at, updated_at) VALUES('p', '[{\"path\":\"OLD/go\",\"access\":\"write\"},{\"path\":\"OLD-ice\",\"access\":\"deny\"}]', '[{\"name\":\"PATH\",\"value\":\"/bin:OLD/bin\"}]', 1, 1)",
			"INSERT INTO session_execution_boundaries(session_id, boundary_json) VALUES('s1', '{}')",
			"INSERT INTO process_runs(id, template_ref, template_snapshot_json, params_json, status, state_version, checkpoint_json, created_at, updated_at) VALUES('run_1', 'release@sha256:ab', '{}', '{\"dir\":\"OLD/x\"}', 'running', 1, '{}', 1, 1)",
			"INSERT INTO process_runs(id, template_ref, template_snapshot_json, params_json, status, state_version, checkpoint_json, created_at, updated_at) VALUES('run_2', 'release@sha256:ab', '{}', '{}', 'completed', 1, '{}', 1, 1)",
			"INSERT INTO audit_log(at, verb, detail) VALUES(1, 'x', 'OLD/git/x.y')",
		} {
			_, err := d.Exec(text(q))
			require.NoError(t, err, q)
		}
		// A file on a post in the chat.
		shot := ".tclaude/data/message-files/m1/artifact-1"
		write(t, old, shot, "a picture")
		team, err := db.GetAgentGroupByName("team")
		require.NoError(t, err)
		channel, err := db.ChatMainChannel(team.ID)
		require.NoError(t, err)
		post, _, err := db.AddChatPost(db.NewChatPost{ChannelID: channel.ID, Author: "agt_1", HasFiles: true,
			Files: []db.ChatFile{{Filename: "shot.png", ContentType: "image/png", SizeBytes: 9, StoragePath: filepath.Join(old, shot)}}})
		require.NoError(t, err)

		// The same file with a message to the operator: stored once, under both names.
		sent := ".tclaude/data/human-message-files/.incoming/artifact-2"
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(old, sent)), 0o700))
		require.NoError(t, os.Link(filepath.Join(old, shot), filepath.Join(old, sent)))
		_, err = db.InsertHumanMessageWithAttachments(&db.HumanMessage{FromConv: "conv-1", Body: "look"},
			[]*db.HumanMessageAttachment{{Filename: "shot.png", ContentType: "image/png", SizeBytes: 9, StoragePath: filepath.Join(old, sent)}})
		require.NoError(t, err)

		own, _, err := db.AddChatPost(db.NewChatPost{ChannelID: channel.ID, Author: db.ChatOperator, AuthorName: db.ChatOperator, Body: "mine"})
		require.NoError(t, err)

		mail, err := db.InsertAgentMessage(&db.AgentMessage{GroupID: team.ID, ToConv: "conv-1", Body: "ship it", OperatorAuthored: true})
		require.NoError(t, err)

		_, err = fleetbackup.Run(context.Background(), cfg, store)
		require.NoError(t, err)

		db.ResetForTest()
		t.Setenv("HOME", home)
		options := fleetbackup.RestoreOptions{Map: map[string]string{filepath.Join(top, "data"): filepath.Join(home, "data")}}
		options.Preview = true
		preview, err := fleetbackup.Restore(context.Background(), store, options)
		require.NoError(t, err)
		assert.NoDirExists(t, home, "a preview writes nothing")
		assert.Contains(t, preview.Changes, fleetbackup.Change{Where: "sessions.cwd", Count: 2})
		options.Preview = false
		report, err := fleetbackup.Restore(context.Background(), store, options)
		require.NoError(t, err)
		assert.Equal(t, preview.MissingFolders, report.MissingFolders)
		assert.Equal(t, []string{"run_1 (release)"}, report.OpenRuns)
		assert.Equal(t, report.OpenRuns, preview.OpenRuns)

		here := func(s string) string {
			return strings.NewReplacer("OLD", home, "ENC", convops.PathToProjectDir(home+"/git/x.y")).Replace(s)
		}
		read := func(rel string) string {
			raw, err := os.ReadFile(filepath.Join(home, rel))
			require.NoError(t, err)
			return string(raw)
		}
		assert.Equal(t, filepath.Join(home, shot), query[string](t, home, "SELECT storage_path FROM chat_post_files WHERE post_id = '"+post.ID+"'"))
		assert.Equal(t, "a picture", read(shot))
		assert.Equal(t, filepath.Join(home, sent), query[string](t, home, "SELECT storage_path FROM human_message_attachments"))
		assert.Equal(t, "a picture", read(sent))
		if _, isRestic := store.(*fleetbackup.Restic); isRestic {
			a, err := os.Stat(filepath.Join(home, shot))
			require.NoError(t, err)
			b, err := os.Stat(filepath.Join(home, sent))
			require.NoError(t, err)
			assert.True(t, os.SameFile(a, b), "it is still stored once")
		}
		assert.Equal(t, db.ChatOperator, query[string](t, home, "SELECT author FROM chat_posts WHERE id = '"+own.ID+"'"), "a restore is no import")
		assert.Equal(t, "", query[string](t, home, fmt.Sprintf("SELECT from_conv FROM agent_messages WHERE id = %d", mail)))
		assert.Equal(t, 1, query[int](t, home, fmt.Sprintf("SELECT COUNT(*) FROM operator_agent_messages WHERE message_id = %d", mail)))
		// The conversation is where Claude Code looks for it, with only its
		// working folder changed.
		newConv := here(".claude/projects/ENC/conv-1.jsonl")
		assert.Equal(t, strings.Replace(text(said+"\n"+`{"torn":"OLD/`), `"cwd":"`+old+"/git/x.y", `"cwd":"`+home+"/git/x.y", 1), read(newConv))
		info, err := os.Stat(filepath.Join(home, newConv))
		require.NoError(t, err)
		assert.True(t, info.ModTime().Equal(then), "conversations are sorted by time")
		assert.FileExists(t, filepath.Join(home, ".claude/projects", convops.PathToProjectDir(home+"/git/unknown"), "m.md"))
		assert.FileExists(t, filepath.Join(home, ".claude/projects", convops.PathToProjectDir(top+"/home/al-ice"), "n.jsonl"))
		assert.Equal(t, here(`{"hooks":[{"command":"OLD/bin/h --in OLD/x"}], "a": "`)+old+`-ice"}`, read(".claude/settings.json"))
		assert.Equal(t, here("[projects.\"OLD/git/x.y\"]\ntrust_level = \"trusted\"\n"), read(".codex/config.toml"))
		assert.Equal(t, here(codexLine), read(".codex/sessions/2026/r.jsonl"))
		assert.Equal(t, here("id: s\ncwd: OLD/git/x.y\n")+text("name: OLD is broken\n"), read(".copilot/session-state/s/workspace.yaml"))
		assert.Equal(t, here(`{"projects":{"OLD/git/x.y":"x"}}`), read(".gemini/projects.json"))
		assert.Equal(t, here("OLD/git/x.y"), read(".gemini/tmp/x/.project_root"))
		assert.Equal(t, here(`{"type":"session","cwd":"OLD/git/x.y"}`), read(".pi/agent/sessions/"+harness.PiSessionDirName(home+"/git/x.y")+"/1_p.jsonl"))
		assert.Contains(t, read(".tclaude/data/config.json"), here("OLD/notes"))
		link, err := os.Readlink(filepath.Join(home, ".claude/skills/link"))
		require.NoError(t, err)
		assert.Equal(t, here("OLD/.claude/settings.json"), link)

		for q, want := range map[string]string{
			"SELECT cwd FROM sessions WHERE id = 's1'":                         here("OLD/git/x.y"),
			"SELECT full_path FROM conv_index":                                 here("OLD/.claude/projects/ENC/conv-1.jsonl"),
			"SELECT default_cwd FROM agent_groups":                             here("OLD/data/repos/z"),
			"SELECT initial_spawn_config FROM agents WHERE agent_id = 'agt_1'": here(`{"cwd":"OLD/git/x.y",`) + text(`"initial_message":"OLD/git/x.y needs work"}`),
			"SELECT filesystem_json FROM sandbox_profiles":                     here(`[{"path":"OLD/go","access":"write"},{"path":"`) + old + `-ice","access":"deny"}]`,
			"SELECT environment_json FROM sandbox_profiles":                    here(`[{"name":"PATH","value":"/bin:OLD/bin"}]`),
			"SELECT count(*) FROM session_execution_boundaries":                "0",
			"SELECT detail FROM audit_log WHERE verb = 'x'":                    text("OLD/git/x.y"),
		} {
			assert.Equal(t, want, query[string](t, home, q), q)
		}
		codex, err = sql.Open("sqlite", filepath.Join(home, ".codex/state_5.sqlite"))
		require.NoError(t, err)
		defer func() { _ = codex.Close() }()
		var row string
		require.NoError(t, codex.QueryRow("SELECT cwd||' '||title||' '||sandbox_policy FROM threads").Scan(&row))
		assert.Equal(t, here("OLD/git/x.y ")+text("see OLD/a ")+here(`{"writable_roots":["OLD/git"]}`), row)

		assert.Equal(t, []fleetbackup.MissingFolder{
			{Path: here("OLD/git/x.y"), Command: here("git clone https://example.com/x.git OLD/git/x.y")},
			{Path: here("OLD/data/repos/z")},
			{Path: here("OLD/git/x-feature"), Command: here("git -C OLD/git/x.y worktree add OLD/git/x-feature feature")},
		}, report.MissingFolders)
	})
}

func TestRestoreRefusesNamesADiskCannotTellApart(t *testing.T) {
	newFleet(t, t.TempDir())
	store := &fleetbackuptest.Store{}
	_, err := fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)
	// Not written to this disk: a Mac's would keep only one of them.
	store.AddFile(".claude/projects/-w/A.jsonl", "1")
	store.AddFile(".claude/projects/-W/a.jsonl", "2")
	home := newMachine(t)
	fleetbackup.PretendCaseBlindDisk(t)
	_, err = fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.ErrorContains(t, err, "differ only in that")
	require.ErrorContains(t, err, ".claude/projects/-W")
	assert.Empty(t, filesUnder(t, home))
}

// The answer for the disk this runs on, whichever it is.
func TestWhetherTheDiskIgnoresCase(t *testing.T) {
	dir := filepath.Join(testutil.CanonicalTempDir(t), "folder")
	write(t, dir, "one", "")
	// A second file, unless the disk takes it for the first.
	f, err := os.OpenFile(filepath.Join(dir, "ONE"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		require.NoError(t, f.Close())
	} else {
		require.ErrorIs(t, err, os.ErrExist)
	}
	want := err != nil
	before := filesUnder(t, dir)

	got, err := fleetbackup.IgnoresCase(dir)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, before, filesUnder(t, dir), "it leaves nothing behind")
	got, err = fleetbackup.SeemsToIgnoreCase(dir)
	require.NoError(t, err)
	assert.Equal(t, want, got, "a preview sees it too")
}

// A Mac keeps home folders in /Users and /var behind a link, so the home
// folder can have two names, and both can be in the backup.
func TestRestoreOfAMacsBackup(t *testing.T) {
	home := newFleet(t, "/Users/al/git/x")
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec("UPDATE agent_groups SET default_cwd = '/System/Volumes/Data/Users/al/git/y'")
	require.NoError(t, err)
	store := &fleetbackuptest.Store{EditManifest: func(m *fleetbackup.Manifest) {
		for i, r := range m.Roots {
			m.Roots[i].Source = "/System/Volumes/Data/Users/al/" + r.Dest
		}
		m.OS, m.User, m.Home, m.HomeLink = "darwin", "al", "/System/Volumes/Data/Users/al", "/Users/al"
		m.Folders = []fleetbackup.WorkFolder{{Path: "/Users/al/git/x", Remote: "git@example.com:x.git", Branch: "main"}}
	}}
	write(t, home, ".claude/projects/-Users-al-git-x/c.jsonl", `{"cwd":"/Users/al/git/x"}`)
	_, err = fleetbackup.Run(context.Background(), settings(config.BackupConfig{}), store)
	require.NoError(t, err)

	home = newMachine(t)
	report, err := fleetbackup.Restore(context.Background(), store, fleetbackup.RestoreOptions{})
	require.NoError(t, err)
	assert.Equal(t, home+"/git/x", query[string](t, home, "SELECT cwd FROM sessions"))
	assert.Equal(t, home+"/git/y", query[string](t, home, "SELECT default_cwd FROM agent_groups"))
	raw, err := os.ReadFile(filepath.Join(home, ".claude/projects", convops.PathToProjectDir(home+"/git/x"), "c.jsonl"))
	require.NoError(t, err)
	assert.Equal(t, `{"cwd":"`+home+`/git/x"}`, string(raw))
	assert.Empty(t, report.RestoredAsFolders)
	assert.Equal(t, []fleetbackup.MissingFolder{{Path: home + "/git/x", Command: "git clone git@example.com:x.git " + home + "/git/x"}}, report.MissingFolders)
}
