package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"

	"strings"
	"time"

	"github.com/google/uuid"
)

// Standalone V2 exports one document, not the V1 parts database. Bound
// whole-document decoding even when the node permits much larger archives.
const openCode2MaxDocument = 16 << 20

type openCode2History struct {
	archive int64
	record  int
}

func (openCode2History) Format() string { return "opencode2-session-json" }

func (openCode2History) WithLimits(a int64, r int) HistoryTransfer {
	return openCode2History{archive: a, record: r}
}

func (h openCode2History) limit() int64 {
	if h.archive > 0 {
		return min(h.archive, openCode2MaxDocument)
	}
	return openCode2MaxDocument
}

// Keep only inert, finished transcript data. In particular no pending calls,
// file references, session links, permissions or project configuration.
type oc2Time struct {
	Created   int64 `json:"created"`
	Updated   int64 `json:"updated,omitempty"`
	Busy      int64 `json:"busy,omitempty"`
	Idle      int64 `json:"idle,omitempty"`
	First     int64 `json:"firstToken,omitempty"`
	Streamed  int64 `json:"streamed,omitempty"`
	Completed int64 `json:"completed,omitempty"`
	Ran       int64 `json:"ran,omitempty"`
}

type oc2Tokens struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

type oc2Info struct {
	ID       string `json:"id"`
	Project  string `json:"projectID"`
	Location struct {
		Directory string `json:"directory"`
	} `json:"location"`
	Title   string    `json:"title,omitempty"`
	Time    oc2Time   `json:"time"`
	Outcome string    `json:"outcome"`
	Cost    float64   `json:"cost"`
	Tokens  oc2Tokens `json:"tokens"`
}

type oc2Text struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type oc2Part struct {
	Native   json.RawMessage `json:"native,omitempty"`
	Type     string          `json:"type"`
	Text     *string         `json:"text,omitempty"`
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name,omitempty"`
	Executed *bool           `json:"executed,omitempty"`
	Time     *oc2Time        `json:"time,omitempty"`
	State    *struct {
		Status  string                     `json:"status"`
		Input   map[string]json.RawMessage `json:"input"`
		Content []oc2Text                  `json:"content,omitempty"`
		Error   *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error,omitempty"`
		Metadata *struct {
			Status    string `json:"status,omitempty"`
			Truncated bool   `json:"truncated"`
			Exit      *int   `json:"exit,omitempty"`
			Count     *int   `json:"count,omitempty"`
			Matches   *int   `json:"matches,omitempty"`
			Files     []struct {
				File      string `json:"file"`
				Patch     string `json:"patch"`
				Status    string `json:"status"`
				Additions int    `json:"additions"`
				Deletions int    `json:"deletions"`
			} `json:"files,omitempty"`
		} `json:"metadata,omitempty"`
	} `json:"state,omitempty"`
}

type oc2Message struct {
	ID    string             `json:"id"`
	Type  string             `json:"type"`
	Time  oc2Time            `json:"time"`
	Text  *string            `json:"text,omitempty"`
	Files *[]json.RawMessage `json:"files,omitempty"`
	Agent string             `json:"agent,omitempty"`
	Model *struct {
		ID       string `json:"id"`
		Provider string `json:"providerID"`
	} `json:"model,omitempty"`
	Content   []oc2Part  `json:"content,omitempty"`
	Finish    string     `json:"finish,omitempty"`
	RawFinish string     `json:"rawFinish,omitempty"`
	Cost      *float64   `json:"cost,omitempty"`
	Tokens    *oc2Tokens `json:"tokens,omitempty"`
	Outcome   string     `json:"outcome,omitempty"`
}

func (m oc2Message) supported() bool {
	if m.Files != nil && len(*m.Files) > 0 {
		return false
	}
	switch m.Type {
	case "user":
		return m.Text != nil && m.Files != nil && len(m.Content) == 0
	case "idle":
		return m.Outcome == "succeeded" && len(m.Content) == 0
	case "assistant":
		if m.Model == nil || m.Time.Completed == 0 || len(m.Content) == 0 || (m.Finish != "stop" && m.Finish != "tool-calls") {
			return false
		}
		for _, p := range m.Content {
			switch p.Type {
			case "text", "reasoning":
				if p.Text == nil || p.State != nil {
					return false
				}
			case "tool":
				if p.State == nil || p.ID == "" || p.Name == "" || p.State.Input == nil || p.Time == nil || p.Time.Completed == 0 {
					return false
				}
				switch p.State.Status {
				case "completed":
					if p.State.Error != nil {
						return false
					}
				case "error":
					if p.State.Error == nil || p.State.Error.Message == "" {
						return false
					}
				default:
					return false
				}
				for _, result := range p.State.Content {
					if result.Type != "text" {
						return false
					}
				}
			default:
				return false
			}
		}
		return true
	default:
		return false
	}
}

type oc2Document struct {
	Info     oc2Info      `json:"info"`
	Messages []oc2Message `json:"messages"`
}

func (h openCode2History) decode(r io.Reader, id string) (*oc2Document, error) {
	if !IsPrefixedLaunchID(id) {
		return nil, errors.New("invalid OpenCode 2 source ID")
	}
	bounded := &io.LimitedReader{R: r, N: h.limit() + 1}
	dec := json.NewDecoder(bounded)
	dec.DisallowUnknownFields()
	var doc oc2Document
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("unsupported OpenCode 2 transcript: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF || bounded.N == 0 {
		return nil, errors.New("trailing or oversized OpenCode 2 history (maximum 16 MiB)")
	}
	if doc.Info.ID != id || doc.Info.Outcome != "succeeded" || doc.Info.Time.Busy > doc.Info.Time.Idle || len(doc.Messages) < 3 || doc.Messages[0].Type != "user" || doc.Messages[len(doc.Messages)-1].Type != "idle" {
		return nil, errors.New("expected a matching, completed OpenCode 2 session")
	}
	// Only complete user -> assistant (possibly several tool steps) -> idle turns.
	want := "user"
	seen := make(map[string]bool)
	for _, m := range doc.Messages {
		if m.Type != want || !validOpenCodeHistoryID(m.ID, "msg_") || seen[m.ID] || !m.supported() {
			return nil, errors.New("unsupported or incomplete OpenCode 2 message, clone without history instead")
		}
		// Provider signatures and replay handles are not portable. Keep
		// the text and only the known OpenAI-compatible field hint.
		for i, part := range m.Content {
			if len(part.Native) == 0 {
				continue
			}
			var hint struct {
				Field string `json:"reasoningField"`
			}
			m.Content[i].Native = nil
			if part.Type == "reasoning" && json.Unmarshal(part.Native, &hint) == nil && hint.Field == "reasoning_content" {
				m.Content[i].Native = json.RawMessage(`{"reasoningField":"reasoning_content"}`)
			}
		}
		seen[m.ID] = true
		switch m.Type {
		case "user":
			want = "assistant"
		case "assistant":
			if m.Finish == "stop" {
				want = "idle"
			}
		case "idle":
			want = "user"
		}
	}
	return &doc, nil
}

// Encode each message on its own complete line for the bundle and clone
// readers. The native CLI accepts whitespace between JSON tokens.
func (h openCode2History) encode(doc *oc2Document) ([]byte, error) {
	var buf bytes.Buffer
	write := func(prefix string, v any, end string) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		n := len(prefix) + len(data) + len(end)
		if h.record > 0 && n > h.record || int64(buf.Len()+n) > h.limit() {
			return errors.New("OpenCode 2 history exceeds transfer or record limit")
		}
		buf.WriteString(prefix)
		buf.Write(data)
		buf.WriteString(end)
		return nil
	}
	if err := write(`{"info":`, doc.Info, ",\n"); err != nil {
		return nil, err
	}
	for i, m := range doc.Messages {
		prefix, end := "", ",\n"
		if i == 0 {
			prefix = `"messages":[`
		}
		if i == len(doc.Messages)-1 {
			end = "]}\n"
		}
		if err := write(prefix, m, end); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func (h openCode2History) Validate(raw []byte, id string) error {
	return h.ValidateReader(bytes.NewReader(raw), id)
}

func (h openCode2History) ValidateReader(r io.Reader, id string) error {
	doc, err := h.decode(r, id)
	if err != nil {
		return err
	}
	_, err = h.encode(doc)
	return err
}

func (h openCode2History) command(cwd string, args ...string) ([]byte, error) {
	if !filepath.IsAbs(cwd) {
		return nil, errors.New("OpenCode 2 history needs an absolute working directory")
	}
	bin, env, err := openCode2DirectCLI()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"session", "--standalone"}, args...)...)
	var out bytes.Buffer
	cmd.Dir, cmd.Env = cwd, env
	cmd.Stdout = &openCodeBudgetWriter{Writer: &out, remaining: h.limit()}
	if err = cmd.Run(); err != nil {
		return nil, fmt.Errorf("OpenCode 2 session %s: %w", args[0], err)
	}
	return out.Bytes(), nil
}

func (h openCode2History) read(id, cwd string) (*oc2Document, error) {
	if !IsPrefixedLaunchID(id) {
		return nil, errors.New("invalid OpenCode 2 session ID")
	}
	raw, err := h.command(cwd, "export", id)
	if err != nil {
		return nil, err
	}
	return h.decode(bytes.NewReader(raw), id)
}

func (h openCode2History) Export(id, cwd string) ([]byte, error) {
	doc, err := h.read(id, cwd)
	if err != nil {
		return nil, err
	}
	return h.encode(doc)
}

func (h openCode2History) Open(id, cwd string) (io.ReadCloser, error) {
	raw, err := h.Export(id, cwd)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (h openCode2History) Import(raw []byte, id, cwd string) (string, func(), error) {
	return h.ImportReader(bytes.NewReader(raw), id, cwd)
}

func (h openCode2History) ImportReader(r io.Reader, id, cwd string) (string, func(), error) {
	doc, err := h.decode(r, id)
	if err != nil {
		return "", nil, err
	}
	dest := "ses_" + uuid.NewString()
	doc.Info.ID, doc.Info.Project, doc.Info.Location.Directory = dest, "global", cwd
	for i := range doc.Messages {
		doc.Messages[i].ID = openCodeID("msg_")
	}
	data, err := h.encode(doc)
	if err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp("", "tclaude-oc2-*.json")
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		if _, err := h.command(cwd, "delete", dest); err != nil {
			slog.Warn("OpenCode 2 clone cleanup failed", "session", dest, "error", err)
		}
	}
	out, err := h.command(cwd, "import", f.Name())
	// A timeout can follow the commit. Only roll back an ambiguous import
	// when its new ID, folder and freshly minted message IDs all match.
	// In particular a duplicate refusal can also exit zero in 2.7.0.
	if err != nil || strings.TrimSpace(string(out)) != "Imported session: "+dest {
		if got, readErr := h.read(dest, cwd); readErr == nil && got.Info.Location.Directory == cwd && sameOC2Messages(got.Messages, doc.Messages) {
			cleanup()
		}
		if err != nil {
			return "", nil, err
		}
		return "", nil, errors.New("OpenCode 2 did not confirm a new import")
	}
	got, err := h.read(dest, cwd)
	if err != nil || got.Info.Location.Directory != cwd || !sameOC2Messages(got.Messages, doc.Messages) {
		cleanup()
		if err != nil {
			return "", nil, err
		}
		return "", nil, errors.New("OpenCode 2 did not restore the expected messages and folder")
	}
	return dest, cleanup, nil
}

// A native export pretty-prints tool inputs, whereas the transfer encodes
// them compactly. Compare the canonical JSON while preserving numbers.
func sameOC2Messages(a, b []oc2Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i, m := range a {
		left, e1 := json.Marshal(m)
		right, e2 := json.Marshal(b[i])
		if e1 != nil || e2 != nil || !bytes.Equal(left, right) {
			return false
		}
	}
	return true
}
