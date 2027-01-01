package harness

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
	"github.com/tofutools/tclaude/pkg/claude/harness/transcript"
)

// vibeTranscript decodes and encodes what vibeHistory transfers. A decode
// carries the messages Vibe would send the model on resume. The encode writes
// them as turns that are over, with what the screen shows.
type vibeTranscript struct{}

func (vibeTranscript) InlineMedia() bool { return true }

// Vibe's framing of a compacted conversation: the last prompts word for word
// between the first two, then the summary between the last two.
const (
	vibeCompactedIntro   = "You are continuing a trajectory after a context compaction."
	vibePreviousMessages = "</previous_user_messages>"
	vibeSummaryOpen      = "<compaction_summary>\n"
	vibeSummaryClose     = "\n</compaction_summary>"
)

type vibeContent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
	// of a resource
	Resource struct {
		URI      string `json:"uri"`
		MimeType string `json:"mimeType"`
		Text     string `json:"text"`
		Blob     string `json:"blob"`
	} `json:"resource"`
	// of a resource link, and the name of a tool call too
	URI  string `json:"uri"`
	Name string `json:"name"`
	// of a tool call
	ID        string `json:"id"`
	Arguments struct {
		Raw   string          `json:"raw"`
		Value json.RawMessage `json:"value"`
	} `json:"arguments"`
	// of reasoning
	Content []struct {
		Text string `json:"text"`
		Data string `json:"data"`
	} `json:"content"`
}

type vibeMessage struct {
	Role    string        `json:"role"`
	Content []vibeContent `json:"content"`
	Context bool          `json:"context"`
	CallID  string        `json:"tool_call_id"`
	Name    string        `json:"name"`
	Outcome string        `json:"outcome"`
}

func (vibeTranscript) Decode(r io.Reader, sourceID string) (*transcript.Transcript, error) {
	raw, err := readVibeTransfer(r)
	if err != nil {
		return nil, err
	}
	transfer, err := parseVibeTransfer(raw, sourceID)
	if err != nil {
		return nil, err
	}
	t := transcript.New(transcript.Source{
		Harness: VibeName, Format: vibeHistoryFormat, ConvID: sourceID, Model: transfer.Model, Title: transfer.Title,
	})
	for _, chunk := range transfer.Messages {
		for _, item := range chunk {
			raw, err := json.Marshal(item["message"])
			if err != nil {
				return nil, err
			}
			var message vibeMessage
			if err := json.Unmarshal(raw, &message); err != nil {
				return nil, fmt.Errorf("vibe message: %w", err)
			}
			if message.Role == "system" || message.Context {
				// Vibe's instructions and notices; the target brings its own.
				t.Losses.Add(transcript.LossHarnessContext, 1, "")
				continue
			}
			decodeVibeMessage(t, message, item["source"] == "injection", transfer.Model)
		}
	}
	return t, nil
}

func decodeVibeMessage(t *transcript.Transcript, message vibeMessage, injected bool, model string) {
	switch message.Role {
	case "user":
		entry := transcript.Entry{Role: transcript.RoleUser, Origin: transcript.OriginHuman, Blocks: vibeBlocks(t, message.Content)}
		if injected {
			entry.Origin = transcript.OriginSystem
			if text := vibeMessageText(message.Content); strings.HasPrefix(text, vibeCompactedIntro) {
				return // only introduces the prompts that follow
			} else if strings.HasPrefix(text, vibePreviousMessages) {
				_, summary, found := strings.Cut(text, vibeSummaryOpen)
				if !found {
					summary = strings.TrimPrefix(text, vibePreviousMessages)
				}
				summary, _, _ = strings.Cut(summary, vibeSummaryClose)
				// Everything before it is the model's view of older turns.
				t.Losses.Add(transcript.LossPreCompaction, 1, "")
				entry.Blocks = []transcript.Block{{Kind: transcript.BlockSummary, Text: strings.TrimSpace(summary)}}
			}
		}
		t.Append(entry)
	case "assistant":
		t.Append(transcript.Entry{Role: transcript.RoleAssistant, Origin: transcript.OriginAgent, Model: model, Blocks: vibeBlocks(t, message.Content)})
	case "tool":
		result := transcript.Block{Kind: transcript.BlockToolResult, CallID: message.CallID, Name: message.Name, IsError: message.Outcome == "failure"}
		var texts []string
		for _, block := range vibeBlocks(t, message.Content) {
			if block.Kind == transcript.BlockText {
				texts = append(texts, block.Text)
			}
			result.Media = append(result.Media, block.Media...)
		}
		result.Text = strings.Join(texts, "\n")
		t.Append(transcript.Entry{Role: transcript.RoleUser, Origin: transcript.OriginTool, Blocks: []transcript.Block{result}})
	default:
		t.Losses.Add(transcript.LossUnknownRecord, 1, "vibe:"+message.Role)
	}
}

func vibeMessageText(content []vibeContent) string {
	var texts []string
	for _, c := range content {
		if c.Type == "text" {
			texts = append(texts, c.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func vibeBlocks(t *transcript.Transcript, content []vibeContent) []transcript.Block {
	var blocks []transcript.Block
	media := func(mime, data, url, name string) {
		m := transcript.Media{MediaType: mime, URL: url, Name: name}
		if path, ok := strings.CutPrefix(url, "file://"); ok {
			m.URL, m.Path = "", path
		}
		if data != "" {
			decoded, err := base64.StdEncoding.DecodeString(data)
			if err != nil {
				t.Losses.Add(transcript.LossUnknownRecord, 1, "vibe:unreadable attachment")
				return
			}
			m.Data, m.URL, m.Path = decoded, "", ""
		}
		blocks = append(blocks, transcript.Block{Kind: transcript.BlockMedia, Media: []transcript.Media{m}})
	}
	for _, c := range content {
		switch c.Type {
		case "text":
			if c.Text != "" {
				blocks = append(blocks, transcript.Text(c.Text))
			}
		case "image":
			media(c.MimeType, c.Data, "", "")
		case "resource":
			switch {
			case c.Resource.Blob != "":
				media(c.Resource.MimeType, c.Resource.Blob, "", "")
			case c.Resource.Text != "":
				blocks = append(blocks, transcript.Text(c.Resource.Text))
			default:
				media(c.Resource.MimeType, "", c.Resource.URI, "")
			}
		case "resource_link":
			media(c.MimeType, "", c.URI, c.Name)
		case "reasoning":
			for _, part := range c.Content {
				block := transcript.Block{Kind: transcript.BlockThinking, Text: part.Text}
				if part.Data != "" {
					block.Opaque = &transcript.Opaque{Vendor: VibeName, Data: part.Data}
				}
				if block.Text != "" || block.Opaque != nil {
					blocks = append(blocks, block)
				}
			}
		case "tool_call":
			block := transcript.Block{Kind: transcript.BlockToolCall, CallID: c.ID, Name: c.Name, Input: c.Arguments.Value}
			if len(block.Input) == 0 || string(block.Input) == "null" {
				block.Input = nil
				block.Freeform, block.Text = true, c.Arguments.Raw
			}
			blocks = append(blocks, block)
		default:
			t.Losses.Add(transcript.LossUnknownRecord, 1, "vibe:"+c.Type)
		}
	}
	return blocks
}

// Encode writes a plan as a session whose turns are over. Without a target
// model Vibe uses its default one.
func (vibeTranscript) Encode(p *transcript.Plan, _ string, w io.Writer) (string, error) {
	if len(p.Entries) == 0 {
		return "", errors.New("nothing to encode")
	}
	id := uuid.NewString()
	times := encodeTimes(p)
	transfer := vibeTransfer{
		Format: vibeHistoryFormat, ID: id, Model: p.TargetModel, Title: p.Title, Named: p.Title != "", Created: times[0].UnixMilli(),
		Sequence: 1, LastInput: int64(len(p.Entries)), Watermark: int64(len(p.Entries)),
	}
	transfer.Checkpoint.Version = vibeStateVersion
	transfer.Checkpoint.Turn.Type = "idle"
	var messages, entries []vibeObject
	turn := -1
	turnID := ""
	for i, e := range p.Entries {
		var content, shown []any
		for _, b := range e.Blocks {
			switch b.Kind {
			case transcript.BlockText:
				content = append(content, vibeObject{"type": "text", "text": b.Text})
				shown = append(shown, vibeObject{"type": "text", "text": b.Text})
			case transcript.BlockMedia:
				for _, m := range b.Media {
					if len(m.Data) > 0 && e.Role == transcript.RoleUser {
						content = append(content, vibeObject{"type": "image", "mimeType": m.MediaType, "data": base64.StdEncoding.EncodeToString(m.Data)})
					}
				}
			}
		}
		if len(content) == 0 {
			continue
		}
		if e.Role == transcript.RoleUser || turn < 0 {
			turn++
			turnID = "turn-" + strings.ReplaceAll(uuid.NewString(), "-", "")
		}
		role, source := "user", "turn_start"
		if e.Role == transcript.RoleAssistant {
			role, source = "assistant", "harness"
		} else if transfer.Preview == "" {
			transfer.Preview = planText(e)
		}
		messages = append(messages, vibeObject{"message": vibeObject{"role": role, "content": content},
			"source": "history", "turn_id": turnID, "turn_index": turn})
		if len(shown) == 0 {
			continue
		}
		at := times[i].UnixMilli()
		entry := vibeObject{"type": "message", "id": role + "-" + uuid.NewString(), "sessionId": id, "role": role, "content": shown,
			"source": source, "turnId": turnID, "createdAt": at, "updatedAt": at, "generationStatus": "completed",
			"inputEntryId": nil, "relatedEntryId": nil}
		if role == "assistant" {
			entry["outcome"] = vibeObject{"type": "committed"}
		}
		entries = append(entries, entry)
	}
	transfer.Messages = [][]vibeObject{messages}
	transfer.Entries = [][]vibeObject{entries}
	raw, err := json.Marshal(transfer)
	if err != nil {
		return "", err
	}
	_, err = w.Write(raw)
	return id, err
}
