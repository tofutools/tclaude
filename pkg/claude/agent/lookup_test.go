package agent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	commonTable "github.com/tofutools/tclaude/pkg/claude/common/table"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

func setupTestDB(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	// Hide any inherited env that would resolve `.` to a real conv-id.
	t.Setenv("TCLAUDE_SESSION_ID", "")
	// agentwire.CurrentConvID now prefers agentd over the environment fallback. Unit
	// tests must never identify themselves through the operator's live daemon.
	prevWhoami := agentwire.WhoamiViaDaemon
	agentwire.WhoamiViaDaemon = func() string { return "" }
	t.Cleanup(func() { agentwire.WhoamiViaDaemon = prevWhoami })
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
}

func TestCurrentConvID_PrefersDaemonOverEnvironment(t *testing.T) {
	setupTestDB(t)
	const (
		peerDerived = "aaaaaaaa-1111-2222-3333-444444444444"
		plantedEnv  = "bbbbbbbb-1111-2222-3333-444444444444"
	)
	t.Setenv("TCLAUDE_SESSION_ID", plantedEnv)
	calls := 0
	agentwire.WhoamiViaDaemon = func() string {
		calls++
		return peerDerived
	}

	got, err := agentwire.CurrentConvID()
	require.NoError(t, err)
	assert.Equal(t, peerDerived, got)
	assert.Equal(t, 1, calls)
}

func TestCurrentConvID_FallsBackToEnvironment(t *testing.T) {
	setupTestDB(t)
	const fallback = "cccccccc-1111-2222-3333-444444444444"
	t.Setenv("TCLAUDE_SESSION_ID", fallback)

	got, err := agentwire.CurrentConvID()
	require.NoError(t, err)
	assert.Equal(t, fallback, got)
}

func upsertConvIndex(t *testing.T, convID, customTitle, summary, firstPrompt string) {
	t.Helper()
	// Materialise a placeholder .jsonl file at FullPath so that
	// conv.RefreshConvIndexEntry's "file-missing → drop cached row"
	// branch doesn't evict our test fixtures. The file's mtime is set
	// to the same value we record on the row so the freshness check
	// sees no rescan as needed.
	dir := filepath.Join(t.TempDir(), "proj")
	require.NoError(t, os.MkdirAll(dir, 0o755), "mkdir")
	fullPath := filepath.Join(dir, convID+".jsonl")
	require.NoError(t, os.WriteFile(fullPath, []byte(""), 0o600), "write fixture")
	mtime := time.Now().Unix()
	require.NoError(t, os.Chtimes(fullPath, time.Unix(mtime, 0), time.Unix(mtime, 0)), "chtimes")
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{
		ConvID:      convID,
		ProjectDir:  dir,
		FullPath:    fullPath,
		FileMtime:   time.Unix(mtime, 0).UTC(),
		CustomTitle: customTitle,
		Summary:     summary,
		FirstPrompt: firstPrompt,
		IndexedAt:   time.Now(),
	}), "UpsertConvIndex")
}

func TestResolveSelector_ByID(t *testing.T) {
	setupTestDB(t)
	upsertConvIndex(t, "11111111-2222-3333-4444-555555555555", "planner", "", "")

	r, _, err := agentwire.ResolveSelector("11111111-2222-3333-4444-555555555555")
	require.NoError(t, err, "resolveSelector")
	assert.Equal(t, "11111111-2222-3333-4444-555555555555", r.ConvID)
}

func TestResolveSelector_ByPrefix(t *testing.T) {
	setupTestDB(t)
	upsertConvIndex(t, "abcd1234-2222-3333-4444-555555555555", "planner", "", "")

	r, _, err := agentwire.ResolveSelector("abcd1234")
	require.NoError(t, err, "resolveSelector")
	assert.True(t, strings.HasPrefix(r.ConvID, "abcd1234"), "convID = %q", r.ConvID)
}

func TestResolveSelector_ByTitle(t *testing.T) {
	setupTestDB(t)
	upsertConvIndex(t, "11111111-2222-3333-4444-555555555555", "planner", "", "")
	upsertConvIndex(t, "22222222-2222-3333-4444-555555555555", "reviewer", "", "")

	r, _, err := agentwire.ResolveSelector("planner")
	require.NoError(t, err, "resolveSelector")
	assert.True(t, strings.HasPrefix(r.ConvID, "11111111"), "convID = %q", r.ConvID)
}

// TestResolveSelector_ByPendingName pins TCL-282's exact Codex gap: the
// conv_index row exists but custom_title is still empty, while the spawn-time
// --name is already recorded on the actor and shown by group/dashboard lists.
// The visible pending name must be the selector, and the hidden first-prompt
// fallback must not remain a second alias.
func TestResolveSelector_ByPendingName(t *testing.T) {
	setupTestDB(t)
	const convID = "11111111-2222-3333-4444-555555555555"
	upsertConvIndex(t, convID, "", "", "[system: spawned Codex welcome]")
	agentID, _, err := db.EnsureAgentForConv(convID, "spawn")
	require.NoError(t, err)
	require.NoError(t, db.SetAgentPendingName(agentID, "codex-worker"))

	assert.Equal(t, "codex-worker", agentwire.CachedTitle(convID), "listing title precondition")
	assert.Equal(t, "codex-worker", agentwire.TitleFor(convID), "receipt title uses the same fallback")

	r, _, err := agentwire.TryResolve("codex-worker")
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, convID, r.ConvID)

	_, _, err = agentwire.TryResolve("[system: spawned Codex welcome]")
	require.Error(t, err, "the invisible first prompt must not remain a selector alias")
}

// TestResolveSelector_ByPendingNameWithoutConvIndex covers the earlier slice
// of the same spawn window: actor/group rows already make the name visible,
// but no conversation index row exists yet.
func TestResolveSelector_ByPendingNameWithoutConvIndex(t *testing.T) {
	setupTestDB(t)
	const convID = "22222222-2222-3333-4444-555555555555"
	agentID, _, err := db.EnsureAgentForConv(convID, "spawn")
	require.NoError(t, err)
	require.NoError(t, db.SetAgentPendingName(agentID, "pending-only-worker"))

	r, _, err := agentwire.TryResolve("pending-only-worker")
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, convID, r.ConvID)
	assert.Nil(t, r.Row)
}

// TestResolveSelector_CustomTitleSupersedesPendingName prevents the actor's
// spawn-time fallback becoming an unstable permanent alias after a real/native
// title has landed.
func TestResolveSelector_CustomTitleSupersedesPendingName(t *testing.T) {
	setupTestDB(t)
	const convID = "33333333-2222-3333-4444-555555555555"
	upsertConvIndex(t, convID, "renamed-worker", "", "")
	agentID, _, err := db.EnsureAgentForConv(convID, "spawn")
	require.NoError(t, err)
	require.NoError(t, db.SetAgentPendingName(agentID, "original-worker"))

	r, _, err := agentwire.TryResolve("renamed-worker")
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, convID, r.ConvID)

	_, _, err = agentwire.TryResolve("original-worker")
	require.Error(t, err, "superseded pending name must not remain a hidden alias")
}

// TestResolveSelector_AmbiguousByPendingName proves two different visible
// agents with the same pending name stay an explicit ambiguity, and the
// diagnostic names both candidates instead of rendering them blank.
func TestResolveSelector_AmbiguousByPendingName(t *testing.T) {
	setupTestDB(t)
	for _, convID := range []string{
		"44444444-2222-3333-4444-555555555555",
		"55555555-2222-3333-4444-555555555555",
	} {
		agentID, _, err := db.EnsureAgentForConv(convID, "spawn")
		require.NoError(t, err)
		require.NoError(t, db.SetAgentPendingName(agentID, "shared-pending"))
	}

	_, matches, err := agentwire.TryResolve("shared-pending")
	require.True(t, errors.Is(err, agentwire.ErrAmbiguous), "expected errAmbiguous, got %v", err)
	require.Len(t, matches, 2)
	assert.Equal(t, "44444444-2222-3333-4444-555555555555", matches[0].ConvID,
		"pending-only ambiguity order is deterministic")

	var out bytes.Buffer
	printAmbiguous(&out, "shared-pending", matches)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 4)
	assert.Contains(t, lines[1], "shared-pending", "first candidate renders the pending name it matched")
	assert.Contains(t, lines[2], "shared-pending", "second candidate renders the pending name it matched")
}

func TestResolveSelector_AmbiguousByTitle(t *testing.T) {
	setupTestDB(t)
	// Two convs whose first-prompt happens to match exactly.
	upsertConvIndex(t, "11111111-2222-3333-4444-555555555555", "", "", "shared")
	upsertConvIndex(t, "22222222-2222-3333-4444-555555555555", "", "", "shared")

	_, matches, err := agentwire.ResolveSelector("shared")
	require.True(t, errors.Is(err, agentwire.ErrAmbiguous), "expected errAmbiguous, got %v", err)
	require.Len(t, matches, 2)
}

// TestResolveSelector_NameReusedAfterRetire: a worker spawned as "codec"
// after an earlier "codec" was retired shares its title with the retired
// one's conversation. The name means the live agent, not an ambiguity.
func TestResolveSelector_NameReusedAfterRetire(t *testing.T) {
	setupTestDB(t)
	const oldConv = "0dd00000-2222-3333-4444-555555555555"
	const newConv = "9e000000-2222-3333-4444-555555555555"
	upsertConvIndex(t, oldConv, "codec", "", "")
	upsertConvIndex(t, newConv, "codec", "", "")
	oldID, _, err := db.EnsureAgentForConv(oldConv, "spawn")
	require.NoError(t, err)
	retired, err := db.RetireAgentByID(oldID, "operator", "done")
	require.NoError(t, err)
	require.True(t, retired)
	_, _, err = db.EnsureAgentForConv(newConv, "spawn")
	require.NoError(t, err)

	r, _, err := agentwire.ResolveSelector("codec")
	require.NoError(t, err, "the live agent wins over a retired namesake")
	assert.Equal(t, newConv, r.ConvID)

	// A plain conversation with the same title is history too.
	upsertConvIndex(t, "70000000-2222-3333-4444-555555555555", "codec", "", "")
	r, _, err = agentwire.ResolveSelector("codec")
	require.NoError(t, err)
	assert.Equal(t, newConv, r.ConvID)

	// Only retired namesakes left: still ambiguous, no live one to prefer.
	_, err = db.RetireAgent(newConv, "operator", "done")
	require.NoError(t, err)
	_, matches, err := agentwire.ResolveSelector("codec")
	require.True(t, errors.Is(err, agentwire.ErrAmbiguous), "expected errAmbiguous, got %v", err)
	assert.Len(t, matches, 3)
}

// TestResolveSelector_TitleKeptAcrossGenerations: an agent's earlier
// generation keeps its title; the name resolves to the current one.
func TestResolveSelector_TitleKeptAcrossGenerations(t *testing.T) {
	setupTestDB(t)
	const convOld = "11111111-aaaa-bbbb-cccc-0000000000aa"
	const convNew = "22222222-aaaa-bbbb-cccc-0000000000bb"
	upsertConvIndex(t, convOld, "keeper", "", "")
	upsertConvIndex(t, convNew, "keeper", "", "")
	agentID, _, err := db.EnsureAgentForConv(convOld, "spawn")
	require.NoError(t, err)
	require.NoError(t, db.LinkConvToAgent(convNew, agentID, db.ConvRoleHead, "reincarnate"))
	moved, err := db.SetAgentCurrentConv(agentID, convOld, convNew)
	require.NoError(t, err)
	require.True(t, moved)

	r, _, err := agentwire.ResolveSelector("keeper")
	require.NoError(t, err)
	assert.Equal(t, convNew, r.ConvID)

	// Renamed since: the earlier generation's title is not a name of the
	// agent any more, even beside a retired namesake.
	upsertConvIndex(t, convNew, "decoder", "", "")
	const retiredKeeper = "33333333-aaaa-bbbb-cccc-0000000000cc"
	upsertConvIndex(t, retiredKeeper, "keeper", "", "")
	retiredID, _, err := db.EnsureAgentForConv(retiredKeeper, "spawn")
	require.NoError(t, err)
	_, err = db.RetireAgentByID(retiredID, "operator", "done")
	require.NoError(t, err)
	_, _, err = agentwire.ResolveSelector("keeper")
	require.True(t, errors.Is(err, agentwire.ErrAmbiguous), "a renamed agent no longer answers to its old name: %v", err)
}

func TestResolveSelector_NotFound(t *testing.T) {
	setupTestDB(t)
	_, _, err := agentwire.ResolveSelector("nope-no-such-conv")
	require.Error(t, err, "expected error for missing selector")
}

func TestResolveSelectorCached_MissDoesNotRefreshProjects(t *testing.T) {
	setupTestDB(t)
	refreshes := 0
	previous := agentwire.RefreshAllProjects
	agentwire.RefreshAllProjects = func() { refreshes++ }
	t.Cleanup(func() { agentwire.RefreshAllProjects = previous })

	resolved, matches, err := agentwire.ResolveSelectorCached("missing-sensitive-owner")
	require.Error(t, err)
	assert.Nil(t, resolved)
	assert.Empty(t, matches)
	assert.Zero(t, refreshes, "authorization-sensitive lookup performed a project refresh")
}

func TestResolveSelectorCached_PreservesValidationAndRelativeSelectors(t *testing.T) {
	setupTestDB(t)
	refreshes := 0
	previous := agentwire.RefreshAllProjects
	agentwire.RefreshAllProjects = func() { refreshes++ }
	t.Cleanup(func() { agentwire.RefreshAllProjects = previous })

	resolved, matches, err := agentwire.ResolveSelectorCached("")
	require.EqualError(t, err, "selector is required")
	assert.Nil(t, resolved)
	assert.Empty(t, matches)

	const conv = "caca1111-2222-3333-4444-555555555555"
	upsertConvIndex(t, conv, "cached-self", "", "")
	t.Setenv("TCLAUDE_SESSION_ID", conv)
	for _, selector := range []string{".", "-"} {
		resolved, matches, err = agentwire.ResolveSelectorCached(selector)
		require.NoError(t, err, selector)
		require.NotNil(t, resolved, selector)
		assert.Equal(t, conv, resolved.ConvID, selector)
		assert.Empty(t, matches, selector)
	}
	assert.Zero(t, refreshes, "validated/relative cache lookups performed a project refresh")
}

// TestResolveSelector_ByGroupConvID covers the membership fallback: a
// conv that only lives in agent_group_members (no conv_index row, e.g.
// fresh from `agent spawn` before its /rename is scanned) is still
// findable by its full conv-id.
func TestResolveSelector_ByGroupConvID(t *testing.T) {
	setupTestDB(t)
	g, _ := db.CreateAgentGroup("alpha", "")
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{
		GroupID: g, ConvID: "f6c6e261-deaf-bead-cafe-feedfacefeed",
		Role: "builder",
	}), "AddAgentGroupMember")

	r, _, err := agentwire.ResolveSelector("f6c6e261-deaf-bead-cafe-feedfacefeed")
	require.NoError(t, err, "resolveSelector")
	assert.Equal(t, "f6c6e261-deaf-bead-cafe-feedfacefeed", r.ConvID, "conv_id, want freshly-spawned uuid")
	assert.Nil(t, r.Row, "Row should be nil for non-indexed conv")
}

// TestResolveSelector_ByGroupConvPrefix covers the same fallback for
// the conv-id prefix path — `agent message f6c6e261 ...` should work
// even before the conv shows up in conv_index.
func TestResolveSelector_ByGroupConvPrefix(t *testing.T) {
	setupTestDB(t)
	g, _ := db.CreateAgentGroup("alpha", "")
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{
		GroupID: g, ConvID: "f6c6e261-deaf-bead-cafe-feedfacefeed",
	}), "AddAgentGroupMember")

	r, _, err := agentwire.ResolveSelector("f6c6e261")
	require.NoError(t, err, "resolveSelector")
	assert.Equal(t, "f6c6e261-deaf-bead-cafe-feedfacefeed", r.ConvID, "conv_id, want freshly-spawned uuid")
}

// TestResolveSelector_PrefersConvIndexOverMembers: when both have
// the conv, conv_index hit short-circuits the chain so we still get
// the .Row populated.
func TestResolveSelector_PrefersConvIndexOverMembers(t *testing.T) {
	setupTestDB(t)
	convID := "abcd1234-2222-3333-4444-555555555555"
	upsertConvIndex(t, convID, "indexed-title", "", "")

	g, _ := db.CreateAgentGroup("alpha", "")
	require.NoError(t, db.AddAgentGroupMember(&db.AgentGroupMember{
		GroupID: g, ConvID: convID,
	}))

	// A conv-index hit on the prefix returns the Row; we don't fall
	// through to the agent_group_members step.
	r, _, err := agentwire.ResolveSelector("abcd1234")
	require.NoError(t, err, "resolveSelector")
	assert.NotNil(t, r.Row, "expected conv_index row on prefix hit, got nil")
}

// TestFreshConvRowAt_ScansJSONLOnMissingRow covers the reincarnate
// fast-path: a freshly-spawned conv has no conv_index row yet, but the
// .jsonl on disk already has the custom-title written by `/rename`.
// agentwire.FreshConvRow alone returns nil; agentwire.FreshConvRowAt with the cwd derives
// the project path, scans the .jsonl, and produces the row.
//
// Regression: without this path, back-to-back reincarnations produced
// names like `reincarnate-1` instead of `<parent>-reincarnate-N`
// because prevTitle silently resolved to "".
func TestFreshConvRowAt_ScansJSONLOnMissingRow(t *testing.T) {
	setupTestDB(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err, "UserHomeDir")
	cwd := "/home/u/myproj"
	convID := "12345678-1234-1234-1234-123456789012"

	projectDir := filepath.Join(home, ".claude", "projects", "-home-u-myproj")
	require.NoError(t, os.MkdirAll(projectDir, 0o755), "mkdir project")
	fixture := strings.Join([]string{
		`{"type":"user","sessionId":"` + convID + `","timestamp":"2026-05-10T01:00:00Z","cwd":"/home/u/myproj","message":{"role":"user","content":"hi"}}`,
		`{"type":"custom-title","customTitle":"my-agent","sessionId":"` + convID + `"}`,
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, convID+".jsonl"), []byte(fixture), 0o600), "write jsonl")

	row := agentwire.FreshConvRowAt(convID, cwd)
	require.NotNil(t, row, "FreshConvRowAt returned nil; expected row from .jsonl scan")
	assert.Equal(t, "my-agent", row.CustomTitle)
}

// TestFreshConvRowAt_CacheHitWinsOverDiskWalk: once the row is in the
// cache, the cwd-derived disk walk is short-circuited entirely. We can
// verify by passing a bogus cwd — if agentwire.FreshConvRowAt walked the disk it
// would scan nothing and overwrite our cached row.
func TestFreshConvRowAt_CacheHitWinsOverDiskWalk(t *testing.T) {
	setupTestDB(t)
	convID := "abcd1234-2222-3333-4444-555555555555"
	upsertConvIndex(t, convID, "cached", "", "")

	row := agentwire.FreshConvRowAt(convID, "/no/such/dir")
	require.NotNil(t, row, "FreshConvRowAt returned nil for cached row")
	assert.Equal(t, "cached", row.CustomTitle, "disk walk should not have fired")
}

// TestFreshConvRowAt_EmptyCwdReturnsNil: with neither a cached row nor
// a cwd we have no way to find the .jsonl, so we return nil — the
// reincarnate caller will fall back to the prefix-less title.
func TestFreshConvRowAt_EmptyCwdReturnsNil(t *testing.T) {
	setupTestDB(t)
	row := agentwire.FreshConvRowAt("11111111-1111-1111-1111-111111111111", "")
	assert.Nil(t, row, "expected nil with empty cwd + no cache")
}

// TestFreshConvRowAt_NoFileNoRow: known cwd but the .jsonl doesn't
// exist there → ScanAndUpsertFile is a no-op and we return nil.
func TestFreshConvRowAt_NoFileNoRow(t *testing.T) {
	setupTestDB(t)
	row := agentwire.FreshConvRowAt("99999999-9999-9999-9999-999999999999", "/home/u/empty")
	assert.Nil(t, row, "expected nil for missing conv + missing file")
}

// TestFreshConvRowResolved_UsesSessionRowCwd covers the dashboard
// "(unknown)" bug: a freshly-spawned conv has no conv_index row yet,
// the caller doesn't know cwd directly, but a session row exists with
// the right cwd. agentwire.FreshConvRowResolved looks up the session row and
// uses its cwd to find the .jsonl.
//
// Regression: without this resolver, the dashboard showed
// `(unknown)` for the active session right after a reincarnation —
// same root cause as the prevTitle="" reincarnate-prefix bug, just
// surfaced in the dashboard rather than the rename flow.
func TestFreshConvRowResolved_UsesSessionRowCwd(t *testing.T) {
	setupTestDB(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err, "UserHomeDir")
	cwd := "/home/u/myproj"
	convID := "22222222-3333-4444-5555-666666666666"

	projectDir := filepath.Join(home, ".claude", "projects", "-home-u-myproj")
	require.NoError(t, os.MkdirAll(projectDir, 0o755), "mkdir project")
	fixture := strings.Join([]string{
		`{"type":"user","sessionId":"` + convID + `","timestamp":"2026-05-10T01:00:00Z","cwd":"/home/u/myproj","message":{"role":"user","content":"hi"}}`,
		`{"type":"custom-title","customTitle":"my-resolved-agent","sessionId":"` + convID + `"}`,
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, convID+".jsonl"), []byte(fixture), 0o600), "write jsonl")

	require.NoError(t, db.SaveSession(&db.SessionRow{
		ID:        "spwn-deadbe",
		ConvID:    convID,
		Cwd:       cwd,
		Status:    "idle",
		CreatedAt: time.Now(),
	}), "SaveSession")

	row := agentwire.FreshConvRowResolved(convID)
	require.NotNil(t, row, "FreshConvRowResolved returned nil; expected row via session-row cwd fallback")
	assert.Equal(t, "my-resolved-agent", row.CustomTitle)
}

// TestFreshConvRowResolved_NoSessionRow: conv has no session row → no
// way to know cwd → returns nil. Same shape as the empty-cwd agentwire.FreshConvRowAt
// case, just routed through the resolver.
func TestFreshConvRowResolved_NoSessionRow(t *testing.T) {
	setupTestDB(t)
	row := agentwire.FreshConvRowResolved("77777777-8888-9999-aaaa-bbbbbbbbbbbb")
	assert.Nil(t, row, "expected nil with no session row + no cache")
}

// TestCachedTitle_CustomTitleFromCache: agentwire.CachedTitle reads the custom
// title straight from the conv_index cache — agentwire.FreshTitle's cache-only
// twin, no .jsonl rescan.
func TestCachedTitle_CustomTitleFromCache(t *testing.T) {
	setupTestDB(t)
	const convID = "11111111-2222-3333-4444-555555555555"
	upsertConvIndex(t, convID, "renamed-agent", "", "")
	assert.Equal(t, "renamed-agent", agentwire.CachedTitle(convID))
}

// TestCachedTitle_SummaryFallback: with no custom title and no pending
// name, agentwire.CachedTitle falls through to the cached summary — same priority
// chain as agentwire.FreshTitle (custom title > pending name > summary > first
// prompt).
func TestCachedTitle_SummaryFallback(t *testing.T) {
	setupTestDB(t)
	const convID = "11111111-2222-3333-4444-555555555555"
	upsertConvIndex(t, convID, "", "a summary line", "")
	assert.Equal(t, "a summary line", agentwire.CachedTitle(convID))
}

// TestCachedTitle_PendingNameWhenNotIndexed covers the freshly-spawned
// agent: registered with its intended --name, but its .jsonl is not yet
// in conv_index. agentwire.CachedTitle has no row to read, so it must fall back
// to the actor's pending name rather than returning "(unknown)".
// This is the path that keeps the dashboard from blanking a just-
// spawned agent in the gap before its first index event lands.
func TestCachedTitle_PendingNameWhenNotIndexed(t *testing.T) {
	setupTestDB(t)
	const convID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	agentID, _, err := db.EnsureAgentForConv(convID, "test")
	require.NoError(t, err)
	require.NoError(t, db.SetAgentPendingName(agentID, "spawned-worker"))

	assert.Equal(t, "spawned-worker", agentwire.CachedTitle(convID),
		"with no conv_index row, CachedTitle must fall back to the actor's pending name")
}

// TestCachedTitle_UnknownWhenUnresolvable: no cached row and no
// actor → the agentwire.UnknownTitle placeholder, exactly as agentwire.FreshTitle.
func TestCachedTitle_UnknownWhenUnresolvable(t *testing.T) {
	setupTestDB(t)
	assert.Equal(t, agentwire.UnknownTitle, agentwire.CachedTitle("00000000-0000-0000-0000-000000000000"))
}

// TestResolveSelector_FollowsSuccession: typing the original conv-id
// after a reincarnate redirects to the new conv-id. Without this, CLI
// commands like `tclaude agent message <old-id>` would silently target
// a dead pane.
func TestResolveSelector_FollowsSuccession(t *testing.T) {
	setupTestDB(t)
	const oldID = "11111111-aaaa-bbbb-cccc-111111111111"
	const newID = "22222222-aaaa-bbbb-cccc-222222222222"
	upsertConvIndex(t, oldID, "old-name", "", "")
	upsertConvIndex(t, newID, "new-name", "", "")

	// Record the succession edge old → new.
	require.NoError(t, db.RecordConvSuccession(oldID, newID, "reincarnate"), "RecordConvSuccession")

	// Resolving the old ID should redirect to the new one + carry the
	// new conv-index row (so display titles reflect the live conv).
	r, _, err := agentwire.ResolveSelector(oldID)
	require.NoError(t, err, "resolveSelector")
	require.NotNil(t, r, "expected a resolved match, got nil")
	assert.Equal(t, newID, r.ConvID, "succession redirect missed")
	if assert.NotNil(t, r.Row, "Row.CustomTitle should reflect the new conv") {
		assert.Equal(t, "new-name", r.Row.CustomTitle, "Row.CustomTitle should reflect the new conv")
	}
}

// TestResolveSelector_NoSuccession_LeavesAsIs: with no succession row
// the resolver returns the conv unchanged. Sanity check that
// agentwire.redirectResolvedToLatest doesn't molest "current" convs.
func TestResolveSelector_NoSuccession_LeavesAsIs(t *testing.T) {
	setupTestDB(t)
	const id = "33333333-aaaa-bbbb-cccc-333333333333"
	upsertConvIndex(t, id, "self", "", "")
	r, _, err := agentwire.ResolveSelector(id)
	require.NoError(t, err, "resolveSelector")
	require.NotNil(t, r)
	assert.Equal(t, id, r.ConvID)
}

// TestResolveSelector_ByAgentID: the stable agent_id resolves to the
// actor's current conversation generation — the canonical, rotation-immune
// handle this work makes a first-class selector.
func TestResolveSelector_ByAgentID(t *testing.T) {
	setupTestDB(t)
	const conv = "aaaa1111-2222-3333-4444-555555555555"
	upsertConvIndex(t, conv, "worker", "", "")
	agentID, _, err := db.EnsureAgentForConv(conv, "spawn")
	require.NoError(t, err, "EnsureAgentForConv")

	r, _, err := agentwire.ResolveSelector(agentID)
	require.NoError(t, err, "resolveSelector by agent_id")
	require.NotNil(t, r)
	assert.Equal(t, conv, r.ConvID, "agent_id should resolve to current_conv_id")
}

// TestResolveSelector_ByAgentIDPrefix: a shortened agent_id (the typing
// convenience) resolves the same way when it's unique.
func TestResolveSelector_ByAgentIDPrefix(t *testing.T) {
	setupTestDB(t)
	const conv = "aaaa1111-2222-3333-4444-555555555555"
	upsertConvIndex(t, conv, "worker", "", "")
	agentID, _, err := db.EnsureAgentForConv(conv, "spawn")
	require.NoError(t, err, "EnsureAgentForConv")

	// agent_id is "agt_" + 32 hex; a short unique prefix must still resolve.
	r, _, err := agentwire.ResolveSelector(agentID[:12])
	require.NoError(t, err, "resolveSelector by agent_id prefix")
	require.NotNil(t, r)
	assert.Equal(t, conv, r.ConvID)
}

// TestResolveSelector_AgentIDAmbiguous: the bare "agt_" tag prefixes every
// actor, so with two agents it surfaces as an ambiguity (candidates, no
// silent pick).
func TestResolveSelector_AgentIDAmbiguous(t *testing.T) {
	setupTestDB(t)
	upsertConvIndex(t, "aaaa1111-2222-3333-4444-555555555555", "a", "", "")
	upsertConvIndex(t, "bbbb2222-2222-3333-4444-555555555555", "b", "", "")
	_, _, errA := db.EnsureAgentForConv("aaaa1111-2222-3333-4444-555555555555", "spawn")
	require.NoError(t, errA)
	_, _, errB := db.EnsureAgentForConv("bbbb2222-2222-3333-4444-555555555555", "spawn")
	require.NoError(t, errB)

	_, matches, err := agentwire.ResolveSelector(db.AgentIDPrefix)
	require.True(t, errors.Is(err, agentwire.ErrAmbiguous), "expected errAmbiguous, got %v", err)
	require.Len(t, matches, 2)
}

// TestResolveSelector_AgentIDNotFound: an `agt_`-tagged selector with no
// matching actor is reported against the agent layer (terminal
// agentwire.ErrNoAgentMatch), not silently passed through to the conv/title steps —
// and it must NOT pay for the ~/.claude/projects rescan, since a rescan
// can never make a missing agent appear.
func TestResolveSelector_AgentIDNotFound(t *testing.T) {
	setupTestDB(t)
	prev := agentwire.RefreshAllProjects
	refreshed := 0
	agentwire.RefreshAllProjects = func() { refreshed++ }
	t.Cleanup(func() { agentwire.RefreshAllProjects = prev })

	_, _, err := agentwire.ResolveSelector("agt_0000000000000000000000000000beef")
	require.Error(t, err, "expected error for missing agent_id")
	assert.True(t, errors.Is(err, agentwire.ErrNoAgentMatch), "want errNoAgentMatch, got %v", err)
	assert.Equal(t, 0, refreshed, "an agent miss must skip the project rescan")
}

// TestResolveSelector_ConvMissRefreshes is the contrast to the agent-miss
// case: a plain conv/title miss is a genuine cache miss, so the resolver
// still rescans-and-retries before giving up.
func TestResolveSelector_ConvMissRefreshes(t *testing.T) {
	setupTestDB(t)
	prev := agentwire.RefreshAllProjects
	refreshed := 0
	agentwire.RefreshAllProjects = func() { refreshed++ }
	t.Cleanup(func() { agentwire.RefreshAllProjects = prev })

	_, _, err := agentwire.ResolveSelector("nope-no-such-conv")
	require.Error(t, err, "expected error for missing conv")
	assert.Equal(t, 1, refreshed, "a conv/title miss must trigger the project rescan")
}

// TestResolveSelector_AgentIDSurvivesRotation is the headline guarantee: a
// reincarnation rotates the conv-id, but the SAME agent_id keeps resolving
// to the live generation. This is the exact case where a conv-id selector
// would land on a dead pane.
func TestResolveSelector_AgentIDSurvivesRotation(t *testing.T) {
	setupTestDB(t)
	const convOld = "11111111-aaaa-bbbb-cccc-111111111111"
	const convNew = "22222222-aaaa-bbbb-cccc-222222222222"
	upsertConvIndex(t, convOld, "worker", "", "")
	upsertConvIndex(t, convNew, "worker-r-1", "", "")

	agentID, _, err := db.EnsureAgentForConv(convOld, "spawn")
	require.NoError(t, err, "EnsureAgentForConv")

	// Reincarnate: link the fresh generation, then advance the live pointer.
	require.NoError(t, db.LinkConvToAgent(convNew, agentID, db.ConvRoleHead, "reincarnate"), "LinkConvToAgent")
	moved, err := db.SetAgentCurrentConv(agentID, convOld, convNew)
	require.NoError(t, err, "SetAgentCurrentConv")
	require.True(t, moved, "live pointer should have advanced")

	r, _, err := agentwire.ResolveSelector(agentID)
	require.NoError(t, err, "resolveSelector by agent_id after rotation")
	require.NotNil(t, r)
	assert.Equal(t, convNew, r.ConvID, "agent_id must follow the rotation to the live head")
}

// TestResolveSelector_ByAgentID_Retired pins the intended behaviour that a
// retired actor is still addressable by its stable agent_id (resolving to its
// last generation) — a stable id keeps referencing an agent even after it is
// retired; display surfaces flag the retired state separately.
func TestResolveSelector_ByAgentID_Retired(t *testing.T) {
	setupTestDB(t)
	const conv = "aaaa1111-2222-3333-4444-555555555555"
	upsertConvIndex(t, conv, "worker", "", "")
	agentID, _, err := db.EnsureAgentForConv(conv, "spawn")
	require.NoError(t, err, "EnsureAgentForConv")

	retired, err := db.RetireAgentByID(agentID, "operator", "done")
	require.NoError(t, err, "RetireAgentByID")
	require.True(t, retired, "agent should have been retired")

	r, _, err := agentwire.ResolveSelector(agentID)
	require.NoError(t, err, "a retired agent must still resolve by its stable id")
	require.NotNil(t, r)
	assert.Equal(t, conv, r.ConvID)
}

// TestRunWhoami_AgentShowsAgentID: once a conv is enrolled as an agent,
// whoami leads with the stable agent_id, not the conv-id.
func TestRunWhoami_AgentShowsAgentID(t *testing.T) {
	setupTestDB(t)
	const conv = "abcd1234-2222-3333-4444-555555555555"
	upsertConvIndex(t, conv, "planner", "", "")
	agentID, _, err := db.EnsureAgentForConv(conv, "spawn")
	require.NoError(t, err, "EnsureAgentForConv")
	t.Setenv("TCLAUDE_SESSION_ID", conv)

	var stdout, stderr bytes.Buffer
	rc := runWhoamiDirect(&stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr = %q", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, agentID, "whoami should lead with the stable agent_id")
	assert.Contains(t, out, "planner")
	assert.NotContains(t, out, conv, "the conv-id should not be the displayed identity for an agent")
}

// TestRenderPeers_ShowsShortAgentID: the `agent ls` ID column shows the
// short agent_id, not the conv-id prefix.
func TestRenderPeers_ShowsShortAgentID(t *testing.T) {
	peers := []*peerEntry{{
		AgentID: "agt_0123456789abcdef0123456789abcdef",
		ConvID:  "abcd1234-2222-3333-4444-555555555555",
		Title:   "worker",
		Online:  true,
		State: peerState{
			Harness:       "codex",
			Model:         "gpt-5.6-sol",
			EffortLevel:   "high",
			Status:        "working",
			SubagentCount: 2,
		},
	}}
	var out bytes.Buffer
	renderPeers(&lsParams{}, peers, &out)
	s := out.String()
	assert.Contains(t, s, "agt_01234567", "ID column should show the short agent_id")
	assert.NotContains(t, s, "abcd1234", "conv-id should not appear in the ls table")
	assert.Contains(t, s, "HARNESS")
	assert.Contains(t, s, "MODEL")
	assert.Contains(t, s, "STATE")
	assert.Contains(t, s, "SUB")
	assert.Contains(t, s, "codex")
	assert.Contains(t, s, "gpt-5.6", "model should remain recognizable in a narrow table")
	assert.Contains(t, s, "working", "dashboard state label should be shown")
	assert.Contains(t, s, "2", "live sub-agent count should be shown")
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		assert.LessOrEqual(t, commonTable.StringWidth(line), 80, "default narrow-table line must fit: %q", line)
	}
	assert.NotContains(t, s, "BRANCH", "lower-priority columns are hidden at 80 cells")
	assert.NotContains(t, s, "DESCR", "lower-priority columns are hidden at 80 cells")

	out.Reset()
	renderPeersAtWidth(&lsParams{}, peers, &out, 65)
	narrow := out.String()
	for _, line := range strings.Split(strings.TrimSuffix(narrow, "\n"), "\n") {
		assert.LessOrEqual(t, commonTable.StringWidth(line), 65, "compact-table line must fit: %q", line)
	}
	assert.Contains(t, narrow, "GROUPS", "group identity remains visible at the prior 65-cell floor")
	assert.NotContains(t, narrow, "ROLE", "role yields to runtime data below 77 cells")
}

func TestPeerStatus_UsesDashboardLivenessLabels(t *testing.T) {
	assert.Equal(t, "offline", peerStatus(&peerEntry{
		Online: false,
		State:  peerState{Status: "idle"},
	}), "a dead pane must not masquerade as its frozen hook state")
	assert.Equal(t, "crashed", peerStatus(&peerEntry{
		Online: false,
		State:  peerState{ExitReason: "unexpected"},
	}), "an abnormal exit uses the dashboard's crashed label")
	assert.Equal(t, "online", peerStatus(&peerEntry{Online: true}),
		"a live session before its first hook has the dashboard's online fallback")
	assert.Equal(t, "working", peerStatus(&peerEntry{
		Online: true,
		State:  peerState{Status: "working"},
	}))
	assert.Equal(t, "crash loop / backoff", peerStatus(&peerEntry{
		Online: false,
		State:  peerState{RecoveryStatus: "backoff"},
	}), "a scheduled retry must not collapse to generic offline")
	assert.Equal(t, "recovered automatically", peerStatus(&peerEntry{
		Online: true,
		State:  peerState{RecoveryStatus: "recovered"},
	}))
}

// TestLookupID: lookup prints the agent_id for an agent, the conv-id for a
// plain conversation.
func TestLookupID(t *testing.T) {
	assert.Equal(t, "agt_abc", lookupID("agt_abc", "conv-1"), "agent → agent_id")
	assert.Equal(t, "conv-1", lookupID("", "conv-1"), "plain conv → conv-id")
}

func TestRunLookup(t *testing.T) {
	setupTestDB(t)
	upsertConvIndex(t, "abcd1234-2222-3333-4444-555555555555", "planner", "", "")

	var stdout, stderr bytes.Buffer
	rc := runLookupDirect(&lookupParams{Selector: "planner"}, &stdout, &stderr)
	require.Equal(t, rcOK, rc, "runLookup rc = %d, stderr = %s", rc, stderr.String())
	assert.Contains(t, stdout.String(), "abcd1234", "expected stdout to contain conv id")
}

func TestRunWhoami_HumanFallback(t *testing.T) {
	setupTestDB(t)
	// The test runner may itself be a tclaude agent with a live daemon socket.
	// Stub the final peer-credential fallback so this direct-path unit test can
	// never reach (or identify itself through) the operator's real daemon.
	prevWhoami := agentwire.WhoamiViaDaemon
	agentwire.WhoamiViaDaemon = func() string { return "" }
	t.Cleanup(func() { agentwire.WhoamiViaDaemon = prevWhoami })
	// Force findClaudePID to report no CC ancestor — the actual process tree
	// may include one (e.g. when `go test` is run from inside Claude Code),
	// but the test premise is "human shell, no ancestor".
	prev := findClaudePID
	findClaudePID = func() int { return 0 }
	t.Cleanup(func() { findClaudePID = prev })
	var stdout, stderr bytes.Buffer
	rc := runWhoamiDirect(&stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr = %q", stderr.String())
	assert.Contains(t, stdout.String(), HumanIdentity)
}

func TestRunWhoami_KnownConv(t *testing.T) {
	setupTestDB(t)
	upsertConvIndex(t, "abcd1234-2222-3333-4444-555555555555", "planner", "", "")
	t.Setenv("TCLAUDE_SESSION_ID", "abcd1234-2222-3333-4444-555555555555")

	var stdout, stderr bytes.Buffer
	rc := runWhoamiDirect(&stdout, &stderr)
	require.Equal(t, rcOK, rc, "stderr = %q", stderr.String())
	out := stdout.String()
	assert.Contains(t, out, "abcd1234")
	assert.Contains(t, out, "planner")
}

func TestRunLookup_Ambiguous(t *testing.T) {
	setupTestDB(t)
	upsertConvIndex(t, "11111111-2222-3333-4444-555555555555", "", "", "dup")
	upsertConvIndex(t, "22222222-2222-3333-4444-555555555555", "", "", "dup")

	var stdout, stderr bytes.Buffer
	rc := runLookupDirect(&lookupParams{Selector: "dup"}, &stdout, &stderr)
	require.Equal(t, rcAmbiguous, rc, "runLookup rc")
	assert.Contains(t, stderr.String(), "matches 2 conversations")
}

func TestRenderRemotePeersStatusOnly(t *testing.T) {
	row := &remotePeerEntry{Address: "agt_01234567@bob", RemoteGroup: "builders", Harness: "codex", State: &proto.AgentStatus{Online: true, Status: "awaiting_input", Model: "gpt-5.6-sol", Effort: "high", Subagents: 2, TaskLabel: "Build feature", Context: &proto.AgentContext{Percent: 42, Window: 1000}}}
	var out bytes.Buffer
	renderRemotePeers([]*remotePeerEntry{row}, &out, 220)
	for _, expected := range []string{"awaiting_input", "gpt-5.6-sol high", "Build feature", "42%"} {
		assert.Contains(t, out.String(), expected)
	}
	assert.True(t, remotePeerOnline(row), "status-only access reports liveness independently of presence")

	out.Reset()
	renderRemotePeers([]*remotePeerEntry{row}, &out, 80)
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		assert.LessOrEqual(t, commonTable.StringWidth(line), 80)
	}
	assert.Contains(t, out.String(), "STATE")
	assert.Contains(t, out.String(), "MODEL")
	row.StatusStale = true
	out.Reset()
	renderRemotePeers([]*remotePeerEntry{row}, &out, 220)
	assert.Contains(t, out.String(), "(stale)")
	assert.False(t, remotePeerOnline(row))
}

// Remote names collide across nodes, so name and role show at any width:
// they are how an agent finds the one to message, by its address.
func TestRenderRemotePeersShowsNameAndRole(t *testing.T) {
	rows := []*remotePeerEntry{
		{Address: "agt_5972de0f11aa@brain", Name: "lead", Role: "lead", RemoteGroup: "counterslop", State: &proto.AgentStatus{Online: true, Status: "idle"}},
		{Address: "agt_81c0ffee22bb@brain", Name: "lead", RemoteGroup: "counterslop", State: &proto.AgentStatus{Online: true, Status: "working"}},
	}
	var out bytes.Buffer
	renderRemotePeers(rows, &out, 80)
	text := out.String()
	for _, want := range []string{"NAME", "ROLE", "agt_5972de0f11aa@brain", "lead"} {
		assert.Contains(t, text, want)
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		assert.LessOrEqual(t, commonTable.StringWidth(line), 80)
	}
	// Long values in a narrow terminal still fit, name and role kept.
	rows = []*remotePeerEntry{{Address: "agt_01234567@bob", Name: "worker-one", Role: "reviewer", RemoteGroup: "builders", State: &proto.AgentStatus{Online: true, Status: "awaiting_input", Model: "gpt-5.6-sol", Effort: "high"}}}
	out.Reset()
	renderRemotePeers(rows, &out, 64)
	assert.Contains(t, out.String(), "NAME")
	assert.Contains(t, out.String(), "ROLE")
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		assert.LessOrEqual(t, commonTable.StringWidth(line), 64, line)
	}
}

func TestResolveAgentForResume(t *testing.T) {
	setupTestDB(t)
	agentConv := "aaaaaaaa-1111-2222-3333-444444444444"
	plainConv := "bbbbbbbb-1111-2222-3333-444444444444"
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: agentConv, CustomTitle: "kivra-agent"}))
	require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: plainConv, CustomTitle: "plain-conv"}))
	agentID, err := db.AllocateAgent(agentConv, "test")
	require.NoError(t, err)

	t.Run("by name", func(t *testing.T) {
		got, err := resolveAgentForResume("kivra-agent")
		require.NoError(t, err)
		assert.Equal(t, agentConv, got)
	})
	t.Run("by agent id", func(t *testing.T) {
		got, err := resolveAgentForResume(agentID)
		require.NoError(t, err)
		assert.Equal(t, agentConv, got)
	})
	t.Run("retired agents stay resumable", func(t *testing.T) {
		_, err := db.RetireAgent(agentConv, "test", "test")
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = db.ReinstateAgent(agentConv) })
		got, err := resolveAgentForResume(agentID)
		require.NoError(t, err)
		assert.Equal(t, agentConv, got)
	})
	t.Run("a plain conversation is not an agent", func(t *testing.T) {
		got, err := resolveAgentForResume("plain-conv")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("an unknown agent id is an error", func(t *testing.T) {
		_, err := resolveAgentForResume("agt_00000000")
		require.ErrorIs(t, err, agentwire.ErrNoAgentMatch)
	})
	t.Run("a conversation id is never forwarded to an agent", func(t *testing.T) {
		for _, selector := range []string{agentConv, agentConv[:8]} {
			got, err := resolveAgentForResume(selector)
			require.NoError(t, err)
			assert.Empty(t, got, selector)
		}
	})
	t.Run("an old generation does not resolve to its successor", func(t *testing.T) {
		head := "cccccccc-1111-2222-3333-444444444444"
		require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: head, CustomTitle: "bob"}))
		_, err := db.RotateAgentConv(agentConv, head, "test")
		require.NoError(t, err)
		require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: agentConv, CustomTitle: "bob-r-1"}))

		got, err := resolveAgentForResume("bob-r-1")
		require.NoError(t, err)
		assert.Empty(t, got)

		got, err = resolveAgentForResume("bob")
		require.NoError(t, err)
		assert.Equal(t, head, got)

		// With another conversation of that title, the old generation
		// still does not lead to its successor, which is named otherwise.
		require.NoError(t, db.UpsertConvIndex(&db.ConvIndexRow{ConvID: "dddddddd-1111-2222-3333-444444444444", CustomTitle: "bob-r-1"}))
		got, err = resolveAgentForResume("bob-r-1")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("an unknown name is a miss", func(t *testing.T) {
		got, err := resolveAgentForResume("nobody")
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

// A message to "b" goes to the agent called b, also when another's ID starts
// with b. From eight characters on, the ID wins. What isn't an address, rights
// for example, is looked up as before: an ID's start comes first.
func TestResolveAddress_ShortNameBeforeIDPrefix(t *testing.T) {
	setupTestDB(t)
	const other, named, posing = "b7434c80-1111-4222-8333-444444444444", "03f9dc56-1111-4222-8333-444444444444", "c340a42a-1111-4222-8333-444444444444"
	upsertConvIndex(t, other, "ann", "", "")
	upsertConvIndex(t, named, "b", "", "")
	upsertConvIndex(t, posing, "b7434c80", "", "")
	for selector, want := range map[string][2]string{
		"b": {named, other}, "b7": {other, other}, "b7434c80": {other, other}, "ann": {other, other},
	} {
		for _, resolve := range []func(string) (*agentwire.Resolved, []*agentwire.Resolved, error){agentwire.ResolveAddress, agentwire.ResolveAddressCached} {
			r, _, err := resolve(selector)
			require.NoError(t, err, selector)
			assert.Equal(t, want[0], r.ConvID, "a message to %s", selector)
		}
		r, _, err := agentwire.ResolveSelector(selector)
		require.NoError(t, err, selector)
		assert.Equal(t, want[1], r.ConvID, "anything else about %s", selector)
	}
}
