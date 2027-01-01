package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

// vibeAsker builds the `vibe` argv for a one-shot `tclaude ask` turn, exec'd
// without a shell. Each claim was measured with VibePinnedVersion:
//
//   - CAPTURE (spec.Print) is `--prompt=<q>`: the turn runs and Vibe exits with
//     the answer on stdout. The `=` binds a question that starts with a dash.
//   - INTERACTIVE is the TUI on the caller's terminal, the question behind `--`.
//   - A headless Vibe denies what would need an approval. But its own default
//     policy is accept-edits, under which a capture WRITES FILES. So a capture
//     runs under `ask`: reading and read-only shell commands work; writing,
//     editing and other commands are denied, also from Vibe's script tool.
//   - spec.NoTools is `--disabled-tools=*`. A turn then reads, writes, runs and
//     fetches nothing, not from Vibe's script tool either, nor does a subagent
//     it starts, even when the model calls tools it wasn't offered.
//   - Model and thinking level apply to a new session only. Vibe refuses them
//     on a resume, which keeps the session's own, so `tclaude ask` must not
//     set them there (Harness.ResumeKeepsModel).
//   - `--session-id` names a fresh session, headless too. Vibe stores every
//     turn, so an ephemeral one is removed afterwards
//     (EphemeralSessionRemover).
//
// Nothing keeps a resumed turn out of the conversation, so an ephemeral resume
// (a séance) continues a copy under an id of its own, which the caller removes
// afterwards (EphemeralResumer); without the copy it gets no argv. It always
// runs under `ask`: what the predecessor was allowed to do is not what one
// question to it should do.
type vibeAsker struct{}

var (
	_ Asker                   = vibeAsker{}
	_ EphemeralResumer        = vibeAsker{}
	_ EphemeralSessionRemover = vibeAsker{}
)

func (vibeAsker) BuildAskArgv(spec AskSpec) []string {
	if spec.Ephemeral && spec.ResumeFile == "" && (spec.ResumeID != "" || spec.SessionID == "") {
		return nil
	}
	var argv []string
	policy := ""
	if spec.Print {
		policy = VibeApprovalAsk
	}
	if spec.LaunchPosture != nil {
		// The daemon's own run on an agent's behalf: see
		// vibePrivateAppServerEnv.
		argv = append(argv, "env", strings.TrimSpace(vibePrivateAppServerEnv))
		if recorded := strings.TrimSpace(spec.LaunchPosture.ApprovalPolicy); recorded != "" && spec.ResumeFile == "" {
			policy = recorded
		}
	}
	argv = append(argv, "vibe")
	if spec.ResumeFile != "" {
		// The copy's folder is named after its id, which is what Vibe takes.
		argv = append(argv, "--resume", filepath.Base(spec.ResumeFile))
	} else if spec.ResumeID != "" {
		argv = append(argv, "--resume", spec.ResumeID)
	} else {
		if spec.SessionID != "" {
			argv = append(argv, "--session-id", spec.SessionID)
		}
		if spec.Model != "" {
			argv = append(argv, "--model", spec.Model)
		}
		if spec.Effort != "" {
			argv = append(argv, "--thinking", spec.Effort)
		}
	}
	argv = append(argv, vibeApprovalArgs(policy)...)
	if spec.NoTools {
		argv = append(argv, "--disabled-tools=*")
	}
	if spec.Prompt == "" {
		return argv
	}
	if spec.Print {
		return append(argv, "--prompt="+spec.Prompt)
	}
	return append(argv, "--", spec.Prompt)
}

// PreMintsConvID is true: `--session-id <uuid>` holds in headless mode too.
func (vibeAsker) PreMintsConvID() bool { return true }

// NoisyCaptureStderr is true: Vibe writes denied tool calls and connector
// trouble to stderr beside the answer.
func (vibeAsker) NoisyCaptureStderr() bool { return true }

// PrepareEphemeralResume stores a copy of the conversation as a session of its
// own, the only place Vibe resumes from, and returns the copy's folder.
func (vibeAsker) PrepareEphemeralResume(convID string) (string, func(), error) {
	noop := func() {}
	source, found := vibeConvStore{}.find(convID)
	if !found {
		return "", noop, fmt.Errorf("vibe: no session holds conversation %s", convID)
	}
	raw, err := vibeHistory{}.Export(convID, source.ProjectPath)
	if err != nil {
		return "", noop, err
	}
	id, cleanup, err := vibeHistory{}.Import(raw, convID, source.ProjectPath)
	if err != nil {
		return "", noop, err
	}
	return filepath.Join(vibeConvStore{}.root(), id), cleanup, nil
}

// RemoveEphemeralSession deletes the stored session of a one-shot turn, as
// Vibe does when a session is deleted in its picker: the session's folder.
func (vibeAsker) RemoveEphemeralSession(convID string) {
	root := vibeConvStore{}.root()
	if root == "" || !clcommon.IsValidUUID(convID) {
		return
	}
	_ = os.RemoveAll(filepath.Join(root, convID))
}
