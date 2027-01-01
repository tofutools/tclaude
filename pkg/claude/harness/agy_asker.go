package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ResolveAsk includes print-only adapters without advertising them as pane
// launchers or making them available to brokered one-shot launches.
func ResolveAsk(name string) (*Harness, error) {
	if name == "agy" {
		return &Harness{Name: name, DisplayName: "Antigravity CLI", Ask: agyAsk{}, Models: agyAsk{}}, nil
	}
	return Resolve(name)
}

// AskResultDecoder binds a completed answer to its own conversation instead
// of inferring the ID from other sessions created concurrently in this cwd.
type AskResultDecoder interface {
	DecodeAskResult(raw []byte, resumeID string) (id, answer string, err error)
}

type agyAsk struct{}

func (agyAsk) Models() []string       { return nil }
func (agyAsk) EffortLevels() []string { return nil }
func (agyAsk) ValidateEffort(s string) (string, error) {
	if s != "" {
		return "", fmt.Errorf("agy ask does not support effort overrides")
	}
	return "", nil
}

var agyModel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

func (agyAsk) ValidateModel(s string) (string, error) {
	if s != "" && !agyModel.MatchString(s) {
		return "", fmt.Errorf("use a model ID from agy models")
	}
	return s, nil
}

func (agyAsk) PreMintsConvID() bool     { return false }
func (agyAsk) NoisyCaptureStderr() bool { return true }

func (agyAsk) DirectAskLaunch(spec AskSpec) (string, []string, error) {
	if !spec.Print {
		return "", nil, fmt.Errorf("agy ask supports print mode only")
	}
	bin, err := exec.LookPath("agy")
	if err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", nil, fmt.Errorf("check agy version: %w", err)
	}
	if strings.TrimSpace(string(version)) != "1.6.7" {
		return "", nil, fmt.Errorf("agy ask requires Antigravity CLI 1.6.7 for verified print permissions")
	}
	return bin, nil, nil
}

// --settings replaces the deny list. Cover all permission classes, including
// reads, or an existing denial such as read_file(*) could silently disappear.
// This is a question about supplied text, not an OS sandbox.
const agyAskSettings = `{"permissions":{"deny":["command(*)","write_file(*)","read_file(*)","mcp(*)","read_url(*)","execute_url(*)","unsandboxed(*)"]}}`

func (a agyAsk) BuildAskArgv(s AskSpec) []string {
	if !s.Print || s.Stream || s.Ephemeral || s.ResumeFile != "" || s.SessionID != "" || s.LaunchPosture != nil || s.Effort != "" {
		return nil
	}
	if _, err := a.ValidateModel(s.Model); err != nil {
		return nil
	}
	argv := []string{"agy", "--no-server", "--disable-slash-commands", "--output-format=json", "--print-timeout=5m", "--settings", agyAskSettings}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
	}
	if s.ResumeID != "" {
		if !agyID(s.ResumeID) {
			return nil
		}
		argv = append(argv, "--conversation", s.ResumeID)
	}
	return append(argv, "--print="+s.Prompt)
}

func agyID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}

func (agyAsk) DecodeAskResult(raw []byte, resumeID string) (string, string, error) {
	// Usage includes earlier turns on resume. Never charge it as a turn delta.
	var result struct {
		ID                      string `json:"conversation_id"`
		Status, Response, Error string
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", "", fmt.Errorf("invalid agy result: %w", err)
	}
	if result.Error != "" {
		return "", "", fmt.Errorf("agy: %s", result.Error)
	}
	if result.Status != "SUCCESS" || strings.TrimSpace(result.Response) == "" || !agyID(result.ID) || (resumeID != "" && result.ID != resumeID) {
		return "", "", fmt.Errorf("agy returned no confirmed answer for this conversation")
	}
	return result.ID, result.Response, nil
}
