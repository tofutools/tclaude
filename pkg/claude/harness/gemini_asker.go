package harness

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// geminiAsker builds the `gemini` argv for a one-shot `tclaude ask` turn. Like
// every asker it returns an ARGV, exec'd without a shell, so the question
// (which carries any piped stdin payload) stays one element and is never
// shell-quoted or split.
//
// Both arms use options read from the CLI's yargs definition at
// GeminiPinnedVersion:
//
//   - CAPTURE (spec.Print) is headless `--prompt=<q>`: the turn runs and the
//     CLI exits, writing the answer to stdout in the default `text` output
//     format, or stream-json on a terminal. Headless mode resolves every `ask_user` policy decision to DENY
//     (docs/reference/policy-engine.md), so under Gemini's default approval
//     mode a capture cannot edit files or run shell commands it would have to
//     ask about — read-only-ish by construction, with no flag needed. tclaude
//     emits no approval option here; an operator whose own settings.json
//     already defaults to a broader mode keeps that posture.
//   - INTERACTIVE is `--prompt-interactive=<q>`: the full TUI on the caller's
//     terminal with the question submitted at launch.
//
// The `=` spelling is load-bearing for both: yargs does not bind a following
// argument that starts with `-` as an option's value, so `-p "--why?"` would
// parse the question as an (unknown) option. `--prompt=<q>` binds whatever
// follows the first `=`, leading dash included.
//
// Headless mode REFUSES to run in an untrusted folder (FatalUntrustedWorkspace
// in userStartupWarnings.ts) and names `--skip-trust` as the way around it.
// tclaude does not pass that option: trusting a folder enables its project
// settings, hooks and broader approval modes, which is the operator's call,
// not a side effect of asking a question. The CLI's own error explains the
// remedy.
//
// Effort is ignored (the catalog refuses a non-empty value before a spec gets
// here).
//
// A brokered replay (LaunchPosture set: a séance, or a non-interactive spawn)
// renders the recorded posture the way the pane launch does: the sandbox
// mode's environment, as an `env` prefix so the argv stays shell-free, and
// the recorded `--approval-mode`. A generation recorded under tclaude's own
// sandbox is wrapped in it by the caller (OneShotReplayTclaudeLayer).
//
// Gemini has no flag that keeps a headless `--resume` turn out of the
// conversation, so Ephemeral is a fork: `--session-file <copy>` imports a
// copy of the conversation into a NEW session and leaves the original file
// untouched (gemini.tsx resolveSessionId), and the caller removes that new
// session afterwards (EphemeralResumer). An ephemeral resume without the copy
// gets no argv, so it fails closed instead of appending to the predecessor.
type geminiAsker struct{}

var _ Asker = geminiAsker{}

func (geminiAsker) BuildAskArgv(spec AskSpec) []string {
	if spec.Ephemeral && spec.ResumeID != "" && spec.ResumeFile == "" {
		return nil
	}
	var argv []string
	if posture := spec.LaunchPosture; posture != nil {
		if env := geminiOneShotEnv(*posture); len(env) > 0 {
			argv = append(append([]string{"env"}, env...), argv...)
		}
	}
	argv = append(argv, "gemini")
	// Exactly one identity option: the CLI rejects --resume with --session-id
	// and --session-file.
	switch {
	case spec.ResumeFile != "":
		argv = append(argv, "--session-file", spec.ResumeFile)
	case spec.ResumeID != "":
		argv = append(argv, "--resume", spec.ResumeID)
	case spec.SessionID != "":
		argv = append(argv, "--session-id", spec.SessionID)
	}
	if spec.Model != "" {
		argv = append(argv, "--model", spec.Model)
	}
	if posture := spec.LaunchPosture; posture != nil {
		if arg := geminiApprovalArg(posture.ApprovalPolicy); arg != "" {
			argv = append(argv, arg)
		}
	}
	if spec.Print {
		if spec.Stream {
			argv = append(argv, "--output-format", "stream-json")
		}
		if spec.Prompt != "" {
			argv = append(argv, "--prompt="+spec.Prompt)
		}
		return argv
	}
	if spec.Prompt != "" {
		argv = append(argv, "--prompt-interactive="+spec.Prompt)
	}
	return argv
}

// geminiOneShotEnv is the recorded sandbox mode's environment as `K=V`
// entries, the same variables geminiSandboxEnvPrefix exports for a pane. A
// Seatbelt replay also carries the host's trust decision for the directory:
// the profile hides every trust store from the child, and headless Gemini
// refuses to run in a folder it does not see as trusted.
func geminiOneShotEnv(posture SpawnSpec) []string {
	var env []string
	switch strings.TrimSpace(posture.HarnessBuiltinMode) {
	case GeminiSandboxOff:
		env = append(env, GeminiSandboxEnvVar+"=false", geminiInSandboxEnvVar+"=", geminiNodeEnvProxyVar+"=1")
	case GeminiSandboxSeatbelt:
		env = append(env, GeminiSandboxEnvVar+"="+geminiSeatbeltCommand,
			geminiSeatbeltProfileVar+"="+geminiSeatbeltProfile, geminiInSandboxEnvVar+"=")
		if trusted, err := geminiHostTrustsDir(os.Getenv, posture.Cwd, false); err == nil && trusted {
			env = append(env, geminiTrustWorkspaceEnvVar+"=true")
		}
	}
	return env
}

// PreMintsConvID is true: `--session-id <uuid>` creates the conversation under
// the caller's id in headless mode too (resolveSessionId runs before the
// interactive/headless split), so the (terminal,cwd)→conv mapping is recorded
// before the turn and later asks `--resume` that exact id.
func (geminiAsker) PreMintsConvID() bool { return true }

// NoisyCaptureStderr is true: in headless mode the CLI's diagnostics (credential
// loading, startup warnings, tool errors) go to stderr while the answer goes to
// stdout, so `tclaude ask` buffers stderr and surfaces it on --verbose or when
// the run fails.
func (geminiAsker) NoisyCaptureStderr() bool { return true }

// StreamFilter decodes the JSONL emitted by Gemini CLI 0.62 and 0.74.
// Only assistant message deltas contain answer text. Tool results, user
// echoes and error details must stay out of the answer.
func (geminiAsker) StreamFilter(w io.Writer, smooth bool, status StreamStatus) io.Writer {
	f := &geminiStream{}
	f.claudeStreamFilter = newPacedStreamFilter(w, smooth, status, f.decodeLine)
	return f
}

type geminiStream struct {
	*claudeStreamFilter
	finished bool
	failure  error
}

func (s *geminiStream) decodeLine(line []byte) (streamLineKind, string) {
	var e struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Delta   bool   `json:"delta"`
		Content string `json:"content"`
		Status  string `json:"status"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if s.finished || json.Unmarshal(line, &e) != nil {
		return streamLineIgnored, ""
	}
	switch e.Type {
	case "message":
		if e.Role == "assistant" && e.Delta {
			return streamLineDelta, e.Content
		}
	case "tool_use":
		return streamLineSection, ""
	case "result":
		s.finished = true
		if e.Status != "success" {
			msg := strings.TrimSpace(e.Error.Message)
			if msg == "" {
				msg = "unsuccessful result"
			}
			s.failure = fmt.Errorf("Gemini: %s", msg)
		}
	}
	return streamLineIgnored, ""
}

func (s *geminiStream) StreamError() error {
	if !s.finished {
		return fmt.Errorf("Gemini stream ended without a result: %w", io.ErrUnexpectedEOF)
	}
	return s.failure
}
