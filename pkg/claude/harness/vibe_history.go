package harness

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// vibeHistory copies a Vibe session: for a clone, and in an agent bundle.
// Checked at VibePinnedVersion.
//
// A session is a folder of canonical JSON files: CURRENT names a generation,
// whose manifest names three states with the SHA-256 of each and of the
// chunks that hold their lists. Vibe writes a generation as a turn ends, and a
// journal during the turn; the copy is of the last finished turn.
//
// Only the conversation travels: what the model saw, what the screen shows,
// the title and the model's name. The rest of a stored session is the
// sender's folders, tool and MCP grants, approvals, hooks, plugins and
// instructions. Those never travel. The import fills in
// vibe_session_template.json instead, which grants nothing, and Vibe works
// them out from the receiver's own settings as it opens the session.
//
// Pictures are part of the messages. Files that a message only names stay
// where they are.
type vibeHistory struct{}

var _ StreamingHistoryTransfer = vibeHistory{}

const (
	vibeHistoryFormat   = "vibe-session-json"
	vibeStoreFormat     = "mistral.vibe.unified-session-store/v1"
	vibeStoreMinor      = 10
	vibeRuntimeVersion  = 3
	vibeManifestVersion = 1
	vibeStateVersion    = 1 // of a checkpoint and of a projection state
)

//go:embed vibe_session_template.json
var vibeSessionTemplate []byte

type vibeObject = map[string]any

// vibeTransfer is the whole of what travels.
type vibeTransfer struct {
	Format  string `json:"format"`
	ID      string `json:"id"`
	Model   string `json:"model"`
	Title   string `json:"title,omitempty"`
	Named   bool   `json:"named,omitempty"` // by a person
	Preview string `json:"preview,omitempty"`
	Created int64  `json:"created"` // milliseconds
	// Checkpoint is the model's side. Messages are its context's chunks.
	Checkpoint vibeCheckpoint `json:"checkpoint"`
	Messages   [][]vibeObject `json:"messages"`
	// Entries are the screen's side, in chunks, with what indexes them.
	Entries      [][]vibeObject `json:"entries"`
	Sparse       vibeObject     `json:"sparse_history"`
	Positions    vibeObject     `json:"history_positions"`
	TurnOutcomes vibeObject     `json:"turn_outcomes"`
	LatestTurn   vibeObject     `json:"latest_turn"`
	LastInput    int64          `json:"last_input_id"`
	Sequence     int64          `json:"snapshot_sequence"`
	Watermark    int64          `json:"watermark"`
}

// vibeCheckpoint is what travels of Vibe's checkpoint.json. Its messages are
// in vibeTransfer.Messages. What the sender spent, and the notices of its own
// processes, stay there (vibeCheckpointLeft).
type vibeCheckpoint struct {
	Version    int     `json:"checkpoint_version"`
	Compacted  int64   `json:"compaction_count"`
	LastTurn   *string `json:"last_finished_turn_id,omitempty"`
	LastTokens *int64  `json:"last_reported_context_tokens,omitempty"`
	Rebuilt    *bool   `json:"rebuilt_since_reply,omitempty"`
	Turn       struct {
		Type    string     `json:"type"`
		ID      *string    `json:"turn_id,omitempty"`
		Outcome vibeObject `json:"outcome,omitempty"`
	} `json:"turn"`
}

var vibeCheckpointLeft = []string{"committed_token_usage", "turn_token_usage", "notifications", "context"}

type vibeStatePart struct {
	Path   string   `json:"path"`
	SHA256 string   `json:"sha256"`
	Chunks []string `json:"chunks"`
}

var vibeDigestRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (vibeHistory) Format() string { return vibeHistoryFormat }

// decodeVibeDocument decodes raw, which must be one JSON document.
func decodeVibeDocument(raw []byte, into any, strict bool) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one document")
	}
	return nil
}

// encodeVibeJSON writes JSON as Vibe does: sorted keys, no spaces, nothing
// escaped that need not be, and a final newline. The digest leaves that out.
func encodeVibeJSON(value any) ([]byte, string, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, "", err
	}
	raw := unescapeLineSeparators(b.Bytes())
	return raw, vibeDigest(raw), nil
}

// unescapeLineSeparators undoes the one escape that encoding/json always
// makes, of U+2028 and U+2029.
func unescapeLineSeparators(raw []byte) []byte {
	if !bytes.Contains(raw, []byte(`\u202`)) {
		return raw
	}
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			out = append(out, raw[i])
			continue
		}
		if rest := raw[i:]; bytes.HasPrefix(rest, []byte(`\u2028`)) || bytes.HasPrefix(rest, []byte(`\u2029`)) {
			out = append(out, 0xE2, 0x80, 0xA0+rest[5]-'0')
			i += 5
			continue
		}
		out = append(out, raw[i], raw[i+1])
		i++
	}
	return out
}

func vibeDigest(raw []byte) string {
	sum := sha256.Sum256(bytes.TrimSuffix(raw, []byte("\n")))
	return hex.EncodeToString(sum[:])
}

// readVibeStored reads one file of the session in root, which no link leads
// out of, and checks its digest.
func readVibeStored(root *os.Root, name, digest string, into any) error {
	if !vibeDigestRe.MatchString(digest) {
		return fmt.Errorf("vibe session file %s has no valid checksum", name)
	}
	raw, err := readVibeRooted(root, name)
	if err != nil {
		return err
	}
	if vibeDigest(raw) != digest {
		return fmt.Errorf("vibe session file %s does not match its checksum", name)
	}
	if err := decodeVibeDocument(raw, into, false); err != nil {
		return fmt.Errorf("vibe session file %s: %w", name, err)
	}
	return nil
}

func readVibeRooted(root *os.Root, name string) ([]byte, error) {
	// A pipe in the place of a file must not hold the daemon up.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > agentbundle.MaxBytes {
		return nil, fmt.Errorf("vibe session file %s is not a regular file of a usable size", name)
	}
	return io.ReadAll(io.LimitReader(file, agentbundle.MaxBytes))
}

func (h vibeHistory) Export(id, _ string) ([]byte, error) {
	dir := filepath.Join(vibeConvStore{}.root(), id)
	if !vibeSessionIDRe.MatchString(id) || !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("invalid Vibe session id %q", id)
	}
	transfer, err := exportVibeSession(dir, id)
	if err != nil {
		// Vibe drops old generations as it writes new ones.
		if transfer, err = exportVibeSession(dir, id); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(transfer)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > agentbundle.MaxBytes {
		return nil, errors.New("vibe history exceeds federation.agent_transfer_max_bytes default (2 GiB)")
	}
	return raw, h.Validate(raw, id)
}

func exportVibeSession(dir, id string) (*vibeTransfer, error) {
	if info, err := os.Lstat(dir); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("vibe session %s is not a folder", id)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var current struct {
		Format     string `json:"store_format"`
		Generation string `json:"generation"`
		Manifest   string `json:"manifest_sha256"`
		ID         string `json:"session_id"`
	}
	// CURRENT is where the checksums start.
	raw, err := readVibeRooted(root, "CURRENT")
	if err != nil {
		return nil, err
	}
	if err := decodeVibeDocument(raw, &current, false); err != nil {
		return nil, fmt.Errorf("vibe session file CURRENT: %w", err)
	}
	if current.Format != vibeStoreFormat || current.ID != id || !vibeGenerationRe.MatchString(current.Generation) {
		return nil, fmt.Errorf("vibe session %s has an unknown store format (%q)", id, current.Format)
	}
	generation := filepath.Join("generations", current.Generation)
	var manifest struct {
		Version    int           `json:"manifest_version"`
		State      string        `json:"execution_state"`
		Sequence   int64         `json:"snapshot_sequence"`
		Checkpoint vibeStatePart `json:"checkpoint"`
		Projection vibeStatePart `json:"projection_state"`
		Runtime    vibeStatePart `json:"runtime_state"`
	}
	if err := readVibeStored(root, filepath.Join(generation, "manifest.json"), current.Manifest, &manifest); err != nil {
		return nil, err
	}
	if manifest.Version != vibeManifestVersion || manifest.State != "quiescent" {
		return nil, fmt.Errorf("vibe session %s can't be copied (manifest version %d, state %q)", id, manifest.Version, manifest.State)
	}
	read := func(part vibeStatePart, file string, into any) ([][]vibeObject, error) {
		if part.Path != file {
			return nil, fmt.Errorf("vibe session %s keeps its state in an unknown file", id)
		}
		if err := readVibeStored(root, filepath.Join(generation, file), part.SHA256, into); err != nil {
			return nil, err
		}
		chunks := make([][]vibeObject, 0, len(part.Chunks))
		for _, digest := range part.Chunks {
			var chunk []vibeObject
			if err := readVibeStored(root, filepath.Join("chunks", digest+".json"), digest, &chunk); err != nil {
				return nil, err
			}
			chunks = append(chunks, chunk)
		}
		return chunks, nil
	}
	t := &vibeTransfer{Format: vibeHistoryFormat, ID: id, Sequence: manifest.Sequence}
	var checkpoint map[string]json.RawMessage
	if t.Messages, err = read(manifest.Checkpoint, "checkpoint.json", &checkpoint); err != nil {
		return nil, err
	}
	var context struct {
		Messages []vibeObject `json:"messages"`
	}
	if err := decodeVibeDocument(checkpoint["context"], &context, true); err != nil {
		return nil, fmt.Errorf("vibe session %s: context: %w", id, err)
	}
	if len(context.Messages) > 0 {
		t.Messages = append(t.Messages, context.Messages)
	}
	for _, key := range vibeCheckpointLeft {
		delete(checkpoint, key)
	}
	if raw, err = json.Marshal(checkpoint); err != nil {
		return nil, err
	}
	// Strictly: a field that tclaude doesn't know may matter.
	if err := decodeVibeDocument(raw, &t.Checkpoint, true); err != nil {
		return nil, fmt.Errorf("vibe session %s: checkpoint: %w", id, err)
	}
	var projection struct {
		Version int `json:"projection_state_version"`
		API     struct {
			Sparse       vibeObject `json:"sparse_history"`
			Positions    vibeObject `json:"history_positions"`
			TurnOutcomes vibeObject `json:"turn_outcomes"`
		} `json:"session_api"`
		Snapshot struct {
			LatestTurn vibeObject `json:"latestTurn"`
			History    struct {
				Entries []vibeObject `json:"entries"`
			} `json:"history"`
			Session struct {
				Title       string `json:"title"`
				TitleSource string `json:"titleSource"`
				Preview     string `json:"preview"`
				Created     int64  `json:"createdAt"`
			} `json:"session"`
		} `json:"snapshot"`
		Watermark int64 `json:"watermark"`
	}
	if t.Entries, err = read(manifest.Projection, "projection-state.json", &projection); err != nil {
		return nil, err
	}
	var runtime struct {
		Version   int   `json:"runtime_state_version"`
		LastInput int64 `json:"core_last_input_id"`
		Metadata  struct {
			Model string `json:"active_model"`
		} `json:"session_metadata"`
	}
	if _, err = read(manifest.Runtime, "runtime-state.json", &runtime); err != nil {
		return nil, err
	}
	if projection.Version != vibeStateVersion || runtime.Version != vibeRuntimeVersion {
		return nil, fmt.Errorf("vibe session %s was written by a Vibe that tclaude doesn't know yet (state versions %d and %d)",
			id, projection.Version, runtime.Version)
	}
	if len(projection.Snapshot.History.Entries) > 0 {
		t.Entries = append(t.Entries, projection.Snapshot.History.Entries)
	}
	session := projection.Snapshot.Session
	t.Title, t.Named, t.Preview, t.Created = session.Title, session.TitleSource == "manual", session.Preview, session.Created
	t.Sparse, t.Positions, t.TurnOutcomes = projection.API.Sparse, projection.API.Positions, projection.API.TurnOutcomes
	t.LatestTurn, t.Watermark = projection.Snapshot.LatestTurn, projection.Watermark
	t.Model, t.LastInput = runtime.Metadata.Model, runtime.LastInput
	return t, nil
}

// Open, ValidateReader and ImportReader are the streaming shape that a
// translation reads through. A session is one document, so each still holds
// it whole, within the record limit that the reader carries.
func (h vibeHistory) Open(id, cwd string) (io.ReadCloser, error) {
	raw, err := h.Export(id, cwd)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (h vibeHistory) ValidateReader(r io.Reader, sourceID string) error {
	raw, err := readVibeTransfer(r)
	if err != nil {
		return err
	}
	return h.Validate(raw, sourceID)
}

func (h vibeHistory) ImportReader(r io.Reader, sourceID, cwd string) (string, func(), error) {
	raw, err := readVibeTransfer(r)
	if err != nil {
		return "", nil, err
	}
	return h.Import(raw, sourceID, cwd)
}

func readVibeTransfer(r io.Reader) ([]byte, error) {
	limit := int64(MaxHistoryRecordBytes)
	if bounded, ok := r.(interface{ HistoryRecordLimit() int }); ok && bounded.HistoryRecordLimit() > 0 {
		limit = int64(bounded.HistoryRecordLimit())
	}
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("the Vibe session is larger than %d bytes, the limit for one history record", limit)
	}
	return raw, nil
}

func (vibeHistory) Validate(raw []byte, sourceID string) error {
	_, err := parseVibeTransfer(raw, sourceID)
	return err
}

func parseVibeTransfer(raw []byte, sourceID string) (*vibeTransfer, error) {
	if sourceID == "" {
		return nil, errors.New("vibe history source identity is empty")
	}
	var t vibeTransfer
	if err := decodeVibeDocument(raw, &t, true); err != nil {
		return nil, fmt.Errorf("invalid vibe history: %w", err)
	}
	if t.Format != vibeHistoryFormat || t.ID != sourceID {
		return nil, errors.New("vibe history has no matching session header")
	}
	if t.Checkpoint.Version != vibeStateVersion {
		return nil, fmt.Errorf("vibe checkpoint version %d is not one tclaude knows", t.Checkpoint.Version)
	}
	messages := 0
	for _, chunk := range t.Messages {
		for _, item := range chunk {
			message, _ := item["message"].(vibeObject)
			if role, _ := message["role"].(string); role == "" {
				return nil, errors.New("vibe history has a message without a role")
			}
			messages++
		}
	}
	if messages == 0 {
		return nil, errors.New("the Vibe session has no finished turn to copy yet")
	}
	if turn := t.Checkpoint.Turn.Type; turn != "terminal" && turn != "idle" {
		return nil, errors.New("vibe history stops in the middle of a turn")
	}
	if t.LastInput < 0 || t.Sequence < 0 || t.Watermark < 0 {
		return nil, errors.New("vibe history has a negative counter")
	}
	return &t, nil
}

// Import stores the conversation as a new session of the receiver's Vibe,
// which `vibe --resume <id>` in cwd opens.
func (vibeHistory) Import(raw []byte, sourceID, cwd string) (string, func(), error) {
	t, err := parseVibeTransfer(raw, sourceID)
	if err != nil {
		return "", nil, err
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
		return "", nil, err
	}
	root := vibeConvStore{}.root()
	if !filepath.IsAbs(cwd) || root == "" {
		return "", nil, errors.New("vibe history requires an absolute receiver cwd and Vibe's home directory")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, err
	}
	id := uuid.NewString()
	dir := filepath.Join(root, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", nil, err
	}
	cleanup := func() {
		_ = os.RemoveAll(dir)
		_ = db.DeleteConvIndex(id)
		_ = db.DeleteConvBranchHistory(id)
	}
	err = storeVibeSession(dir, id, cwd, t)
	if err == nil {
		err = db.UpsertConvIndex(&db.ConvIndexRow{
			ConvID: id, ProjectDir: cwd, ProjectPath: cwd, Harness: VibeName, Summary: t.Title, FirstPrompt: t.Preview,
		})
	}
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return id, cleanup, nil
}

func storeVibeSession(dir, id, cwd string, t *vibeTransfer) error {
	var template struct {
		Runtime    vibeObject `json:"runtime_state"`
		Projection vibeObject `json:"projection_state"`
		Meta       vibeObject `json:"meta"`
	}
	if err := decodeVibeDocument(vibeSessionTemplate, &template, false); err != nil {
		return err
	}
	now := time.Now().UTC()
	at := func(o vibeObject, keys ...string) vibeObject {
		for _, key := range keys {
			o = o[key].(vibeObject)
		}
		return o
	}
	set := func(o vibeObject, kv ...any) {
		for i := 0; i < len(kv); i += 2 {
			o[kv[i].(string)] = kv[i+1]
		}
	}

	runtime := template.Runtime
	set(runtime, "session_id", id, "core_last_input_id", t.LastInput, "snapshot_sequence", t.Sequence)
	set(at(runtime, "identity"), "session_id", id, "root_session_id", id)
	set(at(runtime, "session_metadata"), "root_session_id", id, "cwd", cwd, "active_model", t.Model)
	set(at(runtime, "subagents", "policy_ceiling"), "workdir", cwd, "read_roots", []string{cwd}, "write_roots", []string{cwd})

	var title, preview any
	source := "auto"
	if t.Title != "" {
		title = t.Title
	}
	if t.Preview != "" {
		preview = t.Preview
	}
	if t.Named {
		source = "manual"
	}
	projection := template.Projection
	set(projection, "session_id", id, "snapshot_sequence", t.Sequence, "watermark", t.Watermark)
	orEmpty := func(o vibeObject) vibeObject {
		if o == nil {
			return vibeObject{}
		}
		return o
	}
	set(at(projection, "session_api"), "sparse_history", orEmpty(t.Sparse),
		"history_positions", orEmpty(t.Positions), "turn_outcomes", orEmpty(t.TurnOutcomes))
	set(at(projection, "session_api", "agent_config"), "workdir", cwd)
	set(at(projection, "session_api", "agent_config", "completion"), "model", t.Model, "type", t.Model)
	if t.LatestTurn != nil {
		t.LatestTurn["sessionId"] = id
		at(projection, "snapshot")["latestTurn"] = t.LatestTurn
	}
	set(at(projection, "snapshot", "session"), "id", id, "rootSessionId", id, "title", title, "titleSource", source,
		"preview", preview, "createdAt", t.Created, "updatedAt", now.UnixMilli())
	for _, chunk := range t.Entries {
		for _, entry := range chunk {
			if _, ok := entry["sessionId"]; ok {
				entry["sessionId"] = id
			}
		}
	}
	// Vibe marks a message with the input it came from, named by session.
	for _, chunk := range t.Messages {
		for _, item := range chunk {
			content, _ := at(item, "message")["content"].([]any)
			for _, block := range content {
				block, _ := block.(vibeObject)
				meta, _ := block["_meta"].(vibeObject)
				if input, ok := meta["vibe.inputId"].(string); ok {
					if rest, found := strings.CutPrefix(input, t.ID+"/"); found {
						meta["vibe.inputId"] = id + "/" + rest
					}
				}
			}
		}
	}
	none := vibeObject{"cached_input_tokens": 0, "input_tokens": 0, "output_tokens": 0}
	raw, err := json.Marshal(t.Checkpoint)
	if err != nil {
		return err
	}
	var checkpoint vibeObject
	if err := decodeVibeDocument(raw, &checkpoint, false); err != nil {
		return err
	}
	set(checkpoint, "committed_token_usage", none, "turn_token_usage", none, "notifications", []any{},
		"context", vibeObject{"messages": []any{}})

	stamp := now.Format("2006-01-02T15:04:05.000000-07:00")
	meta := template.Meta
	set(meta, "session_id", id, "title", title, "title_source", source, "start_time", stamp, "end_time", stamp, "bumped_at", stamp,
		"origin_directory", cwd, "environment", vibeObject{"working_directory": cwd}, "config", vibeObject{"active_model": t.Model, "model_name": t.Model})

	write := func(name string, value any) (string, error) {
		raw, digest, err := encodeVibeJSON(value)
		if err != nil {
			return "", err
		}
		if name == "" {
			name = filepath.Join("chunks", digest+".json")
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", err
		}
		return digest, os.WriteFile(path, raw, 0o600)
	}
	generation := fmt.Sprintf("%016d", t.Sequence)
	manifest := vibeObject{
		"manifest_version": vibeManifestVersion, "execution_state": "quiescent", "session_id": id, "interop_export": nil,
		"generation": generation, "snapshot_sequence": t.Sequence, "created_at": now.Format("2006-01-02T15:04:05.000Z"),
	}
	noPlugins := [][]vibeObject{{{"agent_types": []any{}, "hook_bindings": []any{}, "knowledge_folders": []any{}, "skills": []any{}, "tool_groups": []any{}}}}
	for _, part := range []struct {
		name, file string
		state      vibeObject
		chunks     [][]vibeObject
	}{
		{"checkpoint", "checkpoint.json", checkpoint, t.Messages},
		{"projection_state", "projection-state.json", projection, t.Entries},
		{"runtime_state", "runtime-state.json", runtime, noPlugins},
	} {
		chunks := make([]string, 0, len(part.chunks))
		for _, chunk := range part.chunks {
			digest, err := write("", chunk)
			if err != nil {
				return err
			}
			chunks = append(chunks, digest)
		}
		digest, err := write(filepath.Join("generations", generation, part.file), part.state)
		if err != nil {
			return err
		}
		entry := vibeObject{"path": part.file, "sha256": digest, "chunks": chunks}
		if part.name == "checkpoint" {
			entry["checkpoint_version"] = vibeStateVersion
		}
		manifest[part.name] = entry
	}
	journal := fmt.Sprintf("journal/%016d.jsonl", t.Sequence+1)
	manifest["recovery_journal_segment"] = vibeObject{"first_sequence": t.Sequence + 1, "path": journal}
	if err := os.Mkdir(filepath.Join(dir, "journal"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(journal)), nil, 0o600); err != nil {
		return err
	}
	digest, err := write(filepath.Join("generations", generation, "manifest.json"), manifest)
	if err != nil {
		return err
	}
	if _, err := write("meta.json", meta); err != nil {
		return err
	}
	_, err = write("CURRENT", vibeObject{
		"generation": generation, "manifest_sha256": digest, "session_id": id, "snapshot_sequence": t.Sequence,
		"store_format": vibeStoreFormat, "store_format_minor": vibeStoreMinor,
	})
	return err
}
