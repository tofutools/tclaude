package fleetbackup

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testMap(t *testing.T) *PathMap {
	t.Helper()
	m, err := NewPathMap(map[string]string{"/home/al": "/Users/alice", "/data/repos": "/Volumes/repos", "/home/al/keep": "/home/al/keep"})
	require.NoError(t, err)
	m.folders = []renamedFolder{{parent: "/home/al/.claude/projects", names: map[string]string{"-home-al-git-x": "-Users-alice-git-x"}}}
	m.exact["old-hash"] = "new-hash"
	return m
}

func TestPathMapMatchesWholePartsOnly(t *testing.T) {
	m := testMap(t)
	for from, want := range map[string]string{
		"/home/al":        "/Users/alice",
		"/home/al/":       "/Users/alice/",
		"/home/al/git/x":  "/Users/alice/git/x",
		"/home/alice":     "/home/alice",
		"/home/al-2/x":    "/home/al-2/x",
		"/home/al é/x":    "/home/al é/x",
		"/mnt/home/al":    "/mnt/home/al",
		"home/al":         "home/al",
		"":                "",
		"/home/al/keep/x": "/home/al/keep/x",
		"/home/al/keeper": "/Users/alice/keeper",
		"/data/repos/a":   "/Volumes/repos/a",
		"old-hash":        "new-hash",
		"/home/al/.claude/projects/-home-al-git-x/c.jsonl": "/Users/alice/.claude/projects/-Users-alice-git-x/c.jsonl",
		"/home/al/.claude/projects/-other/c.jsonl":         "/Users/alice/.claude/projects/-other/c.jsonl",
	} {
		got, changed := m.Path(from)
		assert.Equal(t, want, got)
		assert.Equal(t, want != from, changed, from)
	}
	for from, want := range map[string]string{
		"/home/al/bin:/usr/bin:/home/al/go/bin:/home/alice/bin": "/Users/alice/bin:/usr/bin:/Users/alice/go/bin:/home/alice/bin",
		"cd '/home/al' && ls /home/alé /mnt/home/al":            "cd '/Users/alice' && ls /home/alé /mnt/home/al",
		"file:///home/al/x": "file:///Users/alice/x",
	} {
		got, _ := m.Text(from)
		assert.Equal(t, want, got)
	}
	for _, bad := range []map[string]string{{"/": "/x"}, {"x": "/x"}, {"/x": "/"}, {"/x": `/a"b`}} {
		_, err := NewPathMap(bad)
		assert.Error(t, err)
	}
}

func TestPathMapLeavesTheRestOfADocumentAlone(t *testing.T) {
	m := testMap(t)
	got, changed, err := m.JSON(`{ "n": 12345678901234567890, "cwd":"/home/al/x",
  "initial_message": "/home/al/x is broken", "e": [{"name":"PATH","value":"/a:/home/al/b"}],
  "by": {"/home/al/k": "<&>"}, "in": "{\"cwd\":\"/home/al\"}", "list": ["/home/al", "/home/alice"] }`)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, `{ "n": 12345678901234567890, "cwd":"/Users/alice/x",
  "initial_message": "/home/al/x is broken", "e": [{"name":"PATH","value":"/a:/Users/alice/b"}],
  "by": {"/Users/alice/k": "<&>"}, "in": "{\"cwd\":\"/Users/alice\"}", "list": ["/Users/alice", "/home/alice"] }`, got)
	_, _, err = m.JSON(`{"cwd":"/home/al"`)
	assert.Error(t, err)

	got, changed = m.Settings(`# /home/al stays
[projects."/home/al/x"] # "/home/al"
trust_level = "trusted"
notify = ['/home/al/n', "a \"/home/al\" b"]
long = """
/home/al/y"""
`, true)
	assert.True(t, changed)
	assert.Equal(t, `# /home/al stays
[projects."/Users/alice/x"] # "/home/al"
trust_level = "trusted"
notify = ['/Users/alice/n', "a \"/Users/alice\" b"]
long = """
/Users/alice/y"""
`, got)
	got, _ = m.Settings("{ // \"/home/al\"\n \"a\": \"/home/al/x\" }", false)
	assert.Equal(t, "{ // \"/home/al\"\n \"a\": \"/Users/alice/x\" }", got)
}
