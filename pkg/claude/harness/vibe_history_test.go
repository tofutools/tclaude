package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness/transcript"
	"github.com/tofutools/tclaude/pkg/testutil"
)

const vibeTransferID = "7bc02c1f-1c72-422a-9238-8851afe83eb4"

// vibeTransferForTest is a conversation with a picture, and with characters
// whose encoding the checksums depend on.
func vibeTransferForTest(t *testing.T) []byte {
	t.Helper()
	raw := `{"format":"vibe-session-json","id":"` + vibeTransferID + `","model":"lab","title":"Birds","named":true,"preview":"one","created":1798828917212,
"checkpoint":{"checkpoint_version":1,"compaction_count":1,"rebuilt_since_reply":true,"last_finished_turn_id":"turn-1","last_reported_context_tokens":1030,"turn":{"outcome":{"type":"completed"},"turn_id":"turn-1","type":"terminal"}},
"messages":[[{"message":{"role":"user","content":[{"type":"text","text":"a<b & \u2028 \\u2028 å","_meta":{"vibe.inputId":"` + vibeTransferID + `/queue-1"}},{"type":"image","attachment":{"source":{"data":"iVBOR"}}}]},"turn_id":"turn-1","turn_index":0}],
[{"message":{"role":"assistant","content":[{"type":"text","text":"I was in /old/place, session ` + vibeTransferID + `"}]},"turn_id":"turn-1","turn_index":0,"weight":1.50}]],
"entries":[[{"type":"message","id":"e1","sessionId":"` + vibeTransferID + `","content":[]}]],
"sparse_history":{"history_sha256":"ab","next_index":1,"positions":{}},"history_positions":{},"turn_outcomes":{},"latest_turn":{"id":"turn-1","sessionId":"` + vibeTransferID + `"},
"last_input_id":10,"snapshot_sequence":55,"watermark":23}`
	require.True(t, json.Valid([]byte(raw)))
	return []byte(raw)
}

func vibeHomeForTest(t *testing.T) string {
	t.Helper()
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("VIBE_HOME", filepath.Join(home, "vibe"))
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	return filepath.Join(home, "vibe")
}

func TestVibeHistoryRoundTrip(t *testing.T) {
	home := vibeHomeForTest(t)
	cwd := testutil.CanonicalTempDir(t)
	h := vibeHistory{}

	id, cleanup, err := h.Import(vibeTransferForTest(t), vibeTransferID, cwd)
	require.NoError(t, err)
	require.NotEqual(t, vibeTransferID, id)
	ref, err := vibeConvStore{}.Resolve(id, cwd, false)
	require.NoError(t, err)
	require.NotNil(t, ref, "the copy is listed at once, in the receiver's folder")
	title, err := vibeConvStore{}.Title(id)
	require.NoError(t, err)
	assert.Equal(t, "Birds", title)

	// Export checks every checksum that the import wrote.
	raw, err := h.Export(id, cwd)
	require.NoError(t, err)
	var got, want vibeTransfer
	require.NoError(t, decodeVibeDocument(raw, &got, true))
	require.NoError(t, decodeVibeDocument([]byte(strings.ReplaceAll(strings.ReplaceAll(string(vibeTransferForTest(t)),
		vibeTransferID+"/queue", id+"/queue"), `"`+vibeTransferID+`"`, `"`+id+`"`)), &want, true))
	assert.Equal(t, want, got, "only identities change; the text keeps the old id and path")

	// A second copy, from the first, leaves that one as it was.
	before := vibeFilesForTest(t, filepath.Join(home, "logs", "session", "unified", id))
	second, _, err := h.Import(raw, id, cwd)
	require.NoError(t, err)
	require.NotEqual(t, id, second)
	assert.Equal(t, before, vibeFilesForTest(t, filepath.Join(home, "logs", "session", "unified", id)))

	chunks, err := filepath.Glob(filepath.Join(home, "logs", "session", "unified", id, "chunks", "*"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(chunks[0], []byte("[]\n"), 0o600))
	_, err = h.Export(id, cwd)
	require.ErrorContains(t, err, "checksum")
	cleanup()
	assert.NoDirExists(t, filepath.Join(home, "logs", "session", "unified", id))
}

func vibeFilesForTest(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		files[path] = string(raw)
		return err
	}))
	return files
}

// Nothing but the conversation comes in: a sender can't bring rights along.
func TestVibeHistoryBringsNoRights(t *testing.T) {
	home := vibeHomeForTest(t)
	cwd := testutil.CanonicalTempDir(t)
	h := vibeHistory{}
	good := string(vibeTransferForTest(t))
	id, _, err := h.Import([]byte(good), vibeTransferID, cwd)
	require.NoError(t, err)
	states, err := filepath.Glob(filepath.Join(home, "logs", "session", "unified", id, "generations", "*", "runtime-state.json"))
	require.NoError(t, err)
	require.Len(t, states, 1)
	var runtime struct {
		Metadata struct {
			Policy string `json:"approval_policy"`
		} `json:"session_metadata"`
		Subagents struct {
			Ceiling map[string]any `json:"policy_ceiling"`
		} `json:"subagents"`
	}
	raw, err := os.ReadFile(states[0])
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &runtime))
	assert.Empty(t, runtime.Metadata.Policy)
	ceiling := runtime.Subagents.Ceiling
	assert.Equal(t, false, ceiling["approval_bypass"])
	assert.Equal(t, false, ceiling["network_access"])
	assert.Equal(t, []any{cwd}, ceiling["write_roots"])
	for _, grants := range []string{"tool_grants", "mcp_grants", "hook_grants", "skill_grants", "completion_grants", "allowed_environment_names"} {
		assert.Empty(t, ceiling[grants], grants)
	}

	sessions, err := os.ReadDir(filepath.Join(home, "logs", "session", "unified"))
	require.NoError(t, err)
	for name, bad := range map[string]string{
		"an extra field":     strings.Replace(good, `"model":`, `"approval_policy":"auto-approve","model":`, 1),
		"another session":    strings.Replace(good, `"id":"7`, `"id":"8`, 1),
		"an unknown version": strings.Replace(good, `"checkpoint_version":1`, `"checkpoint_version":2`, 1),
		"a running turn":     strings.Replace(good, `"terminal"`, `"active"`, 1),
		"no role":            strings.Replace(good, `"role":"user"`, `"role":""`, 1),
		"a second document":  good + good,
		"a stray bracket":    good + "]",
		"inline messages":    strings.Replace(good, `"compaction_count":1`, `"compaction_count":1,"context":{"messages":[{"message":{}}]}`, 1),
		"an unknown field":   strings.Replace(good, `"compaction_count":1`, `"compaction_count":1,"grants":{}`, 1),
		"half a document":    good[:len(good)/2],
	} {
		_, _, err := h.Import([]byte(bad), vibeTransferID, cwd)
		require.Error(t, err, name)
	}
	after, err := os.ReadDir(filepath.Join(home, "logs", "session", "unified"))
	require.NoError(t, err)
	assert.Len(t, after, len(sessions), "a refused import leaves nothing behind")
}

// The store belongs to whoever runs Vibe, sandboxed or not; an export must
// read nothing but the session, and trust nothing that has no checksum.
func TestVibeHistoryExportStaysInTheSession(t *testing.T) {
	home := vibeHomeForTest(t)
	store := filepath.Join(home, "logs", "session", "unified")
	outside := testutil.CanonicalTempDir(t)
	h := vibeHistory{}
	fresh := func() (string, string) {
		t.Helper()
		id, _, err := h.Import(vibeTransferForTest(t), vibeTransferID, outside)
		require.NoError(t, err)
		_, err = h.Export(id, "")
		require.NoError(t, err)
		return id, filepath.Join(store, id)
	}
	for _, name := range []string{"chunks", "generations", filepath.Join("generations", "0000000000000055"), ""} {
		id, dir := fresh()
		moved := filepath.Join(outside, id)
		require.NoError(t, os.Rename(filepath.Join(dir, name), moved))
		require.NoError(t, os.Symlink(moved, filepath.Join(dir, name)))
		_, err := h.Export(id, "")
		require.Error(t, err, "a link in the place of %q", name)
	}

	id, dir := fresh()
	path := filepath.Join(dir, "CURRENT")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var current map[string]any
	require.NoError(t, json.Unmarshal(raw, &current))
	current["manifest_sha256"] = ""
	raw, err = json.Marshal(current)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	_, err = h.Export(id, "")
	require.ErrorContains(t, err, "no valid checksum")
}

// After a compaction the model sees Vibe's summary and the last prompts.
func TestVibeTranscriptAfterCompaction(t *testing.T) {
	item := func(source, text string) string {
		raw, err := json.Marshal(map[string]any{"source": source, "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": text}}}})
		require.NoError(t, err)
		return string(raw)
	}
	raw := string(vibeTransferForTest(t))
	start, end := strings.Index(raw, `"messages":`), strings.Index(raw, `"entries":`)
	raw = raw[:start] + `"messages":[[` + strings.Join([]string{
		item("injection", "You are continuing a trajectory after a context compaction.\n\n<previous_user_messages>"),
		item("history", "count the birds"),
		item("injection", "</previous_user_messages>\n\nHere is a summary of what has happened so far:\n\n<compaction_summary>\nThree PELICANS.\n</compaction_summary>"),
	}, ",") + `]],` + raw[end:]
	tr, err := vibeTranscript{}.Decode(strings.NewReader(raw), vibeTransferID)
	require.NoError(t, err)
	require.Len(t, tr.Entries, 2)
	assert.Equal(t, "count the birds", tr.Entries[0].Blocks[0].Text)
	assert.Equal(t, transcript.Block{Kind: transcript.BlockSummary, Text: "Three PELICANS."}, tr.Entries[1].Blocks[0])
	assert.Equal(t, transcript.OriginSystem, tr.Entries[1].Origin)
	assert.Equal(t, 1, tr.Losses.Count(transcript.LossPreCompaction))
}

// Content a model saw in an unusual shape is carried, or counted as lost.
func TestVibeBlocksDropNothingSilently(t *testing.T) {
	var content []vibeContent
	require.NoError(t, json.Unmarshal([]byte(`[
		{"type":"resource","resource":{"uri":"file:///p/a.pdf","mimeType":"application/pdf"}},
		{"type":"tool_call","id":"c1","name":"bash","arguments":{"type":"invalid_json","raw":"{\"command\":","value":null}},
		{"type":"reasoning","content":[{"type":"redacted","data":"sealed"}]},
		{"type":"image","mimeType":"image/png","data":"%%%"},
		{"type":"hologram"}]`), &content))
	tr := transcript.New(transcript.Source{Harness: VibeName})
	assert.Equal(t, []transcript.Block{
		{Kind: transcript.BlockMedia, Media: []transcript.Media{{MediaType: "application/pdf", Path: "/p/a.pdf"}}},
		{Kind: transcript.BlockToolCall, CallID: "c1", Name: "bash", Freeform: true, Text: `{"command":`},
		{Kind: transcript.BlockThinking, Opaque: &transcript.Opaque{Vendor: VibeName, Data: "sealed"}},
	}, vibeBlocks(tr, content))
	assert.Equal(t, 2, tr.Losses.Count(transcript.LossUnknownRecord))
}
