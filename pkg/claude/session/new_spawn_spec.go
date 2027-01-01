package session

import (
	"fmt"
	"io"
	"log/slog"
	"path/filepath"

	"github.com/tofutools/tclaude/pkg/claude/common/agentipc"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/common"
)

// launchShellEnvironment is the environment the pane's launch shell starts
// with: the sandbox profile's own, plus, for a constructed-root tclaude-layer
// launch, the agentd socket this launch selected.
func launchShellEnvironment(
	effectiveSandbox *sandboxpolicy.Snapshot,
	outerLayer bool,
	root sandboxpolicy.RootPosture,
	additionalEnv map[string]string,
) map[string]string {
	shellEnvironment := sandboxSnapshotEnvironment(effectiveSandbox)
	if outerLayer && root == sandboxpolicy.RootConstructed {
		if selected := additionalEnv[agentipc.SocketEnv]; selected != "" {
			if shellEnvironment == nil {
				shellEnvironment = map[string]string{}
			}
			shellEnvironment[agentipc.SocketEnv] = selected
		}
	}
	return shellEnvironment
}

// FinishHarnessSpawnSpec fills in the parts of the spawn spec that depend on
// the harness: pi's natively registered instructions and, behind tclaude's
// wall, its walled agent directory; and a harness's live-status extension.
// It returns the extension's directory when tclaude's sandbox must mount it
// for the pane. An unavailable extension costs live status, not the launch,
// and is also reported to warnings when that is non-nil. `session new` and
// the conv resume paths both call it, so a resumed pane is finished as a
// fresh one is.
func FinishHarnessSpawnSpec(
	h *harness.Harness,
	spec *harness.SpawnSpec,
	managedInstructionsRoot string,
	outerLayer bool,
	root sandboxpolicy.RootPosture,
	approvalPolicy string,
	warnings io.Writer,
) ([]string, error) {
	var readPaths []string
	if h.Name == harness.PiName {
		// Verified by the caller; pi registers its skills and rules natively.
		spec.ManagedInstructionsRoot = managedInstructionsRoot
	}
	if outerLayer && h.Name == harness.PiName {
		// A walled pi runs against tclaude's walled agent directory, never
		// the operator's (pi_walled_agent.go), and one of its own: the
		// directory is keyed by the conversation it launches.
		conversation := spec.ResumeID
		if conversation == "" {
			conversation = spec.SessionID
		}
		walled, err := harness.PreparePiWalledAgentDir(conversation)
		if err != nil {
			return nil, err
		}
		spec.HarnessStateDir = walled
	}
	if h.StatusExtension != nil {
		// The extension is the harness's only status channel. Failing to
		// write it costs live status, not the launch: say so plainly.
		path, err := h.StatusExtension()
		if err != nil && h.Name == harness.PiName && (approvalPolicy == harness.PiApprovalAsk || harness.PiToolsNeedGate(spec.ToolGovernance)) {
			// The permission gate lives beside the status extension.
			return nil, fmt.Errorf("pi needs tclaude's permission extension for this tool policy: %w", err)
		}
		if err != nil {
			if warnings != nil {
				_, _ = fmt.Fprintf(warnings, "Warning: %s live status is unavailable for this session: %v\n", h.DisplayName, err)
			}
			slog.Warn("status extension unavailable", "harness", h.Name, "error", err, "module", "session")
		} else {
			spec.StatusExtensionPath = path
			if outerLayer {
				// The extension runs inside the pane, so tclaude's sandbox
				// mounts it read-only (its directory holds only this
				// version's file), and it reaches tclaude where the sandbox
				// puts it.
				readPaths = append(readPaths, filepath.Dir(path))
				if root == sandboxpolicy.RootConstructed {
					spec.TclaudeExecutable = tclaudeLayerConstructedRootTclaudePath
				}
			}
		}
	}
	return readPaths, nil
}

// PrepareUploadDir makes the session's own folder for pasted files where the
// harness takes one (Harness.OwnUploadDir), and puts it in the spawn spec. It
// returns the folder when this call created it. Without it the launch goes on
// and pasted files land in the shared folder, as the dashboard checks for it
// (agentd's terminalAttachmentBase). `session new` and the conv resume paths
// both call it.
//
// Gemini asks whether it may trust a folder that is added to its workspace. The
// folder is named to it only if it won't. Otherwise Gemini asks for a pasted
// picture instead, and only then. --trust-dir doesn't answer for this folder:
// it speaks of the launch directory.
func PrepareUploadDir(h *harness.Harness, spec *harness.SpawnSpec, sessionID string, overrides []sandboxpolicy.EnvironmentEntry) (created string) {
	if !h.OwnUploadDir {
		return ""
	}
	dir, made, err := common.PrepareSpawnAttachmentsPrivateDir(sessionID)
	if err != nil {
		slog.Warn("no upload folder for the session", "session_id", sessionID, "error", err)
		return ""
	}
	environment := launchModelEnvironment(overrides)
	if h.Name != harness.GeminiName ||
		harness.GeminiOpensFolderUnasked(func(name string) string { return environment[name] }, dir) {
		spec.UploadDir = dir
	}
	if made {
		return dir
	}
	return ""
}
