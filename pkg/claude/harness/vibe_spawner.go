package harness

import (
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

// vibeSpawner builds the `vibe` invocation that runs inside the tmux pane.
// Like the other spawners it is pure (spec in, shell string out) and
// shell-quotes everything handed to `sh -c`.
//
// Every option below was checked against VibePinnedVersion in a live pane:
//
//   - `--resume <id>` resumes by full session id from any directory. Without a
//     value it opens an interactive picker, so tclaude always passes the id.
//   - `--session-id <uuid>` starts a NEW session under that id and refuses an
//     id that already exists.
//   - `--model <alias>` and `--thinking <level>` apply to new sessions only; a
//     resumed session keeps the model and level it was saved with.
//   - `--approval-policy <name>` applies to a new session and to a resumed
//     one, whose saved policy it replaces, so tclaude renders it on both.
//   - The first turn is the positional INITIAL_PROMPT. It is emitted after a
//     bare `--`, so a prompt starting with `-` is never read as an option.
//     On a resume the prompt lands in the resumed conversation.
//   - `--add-dir <dir>` adds a working directory, and Vibe loads the plugins
//     under its .vibe/ as project plugins. That is how tclaude's status
//     plugin is loaded (vibe_status.go), on a resume as on a fresh launch.
//
// Working directory is not passed: the pane is started with
// `tmux new-session -c <cwd>` and Vibe uses the process cwd.
type vibeSpawner struct{}

// vibePrivateAppServerEnv keeps each pane's tools under its own process tree.
// Vibe's shared app server (experimental, off by default, but switchable by a
// server-side rollout) serves every pane from one process, and a tool it runs
// could then walk up to another pane's `vibe-rs` and be identified as that
// agent. For one launch this variable outranks the user's config.toml and the
// rollout, though not an organization's config. It goes after the forwarded
// exports and pre-launch script so neither can override it.
const vibePrivateAppServerEnv = "VIBE_EXPERIMENTAL_SHARED_APP_SERVER=0 "

func (vibeSpawner) Binary() string { return "vibe" }

// BuildCommand assembles env exports + the binary, then either an exact
// `--resume <id>` or a fresh launch's `--session-id`, the optional model and
// thinking level, any pass-through args, and finally `-- <first turn>`.
//
// spec.Name is ignored: Vibe has no launch-time name flag. The sandbox and
// auto-review fields belong to contracts this descriptor leaves nil, so the
// resolvers refuse an explicit value before a spec gets here.
func (vibeSpawner) BuildCommand(spec SpawnSpec) string {
	binary := "vibe"
	if spec.ExecutablePath != "" {
		binary = clcommon.ShellQuoteArg(spec.ExecutablePath)
		if spec.ExecutableInterpreter != "" {
			binary = clcommon.ShellQuoteArg(spec.ExecutableInterpreter) + " " + binary
		}
	}
	prefix := ""
	if spec.StatusExtensionPath != "" && spec.TclaudeExecutable != "" {
		prefix = "export " + VibeHookBinEnvVar + "=" + clcommon.ShellQuoteArg(spec.TclaudeExecutable) + "; "
	}
	cmd := spec.EnvExports + prefix + spec.PreLaunchScript + vibePrivateAppServerEnv
	if spec.StatusExtensionPath != "" {
		cmd += vibeProgramPath(spec.StatusExtensionPath)
	}
	cmd += binary
	if spec.StatusExtensionPath != "" {
		cmd += " --add-dir " + clcommon.ShellQuoteArg(VibeStatusAddDir(spec.StatusExtensionPath))
	}
	if spec.ResumeID != "" {
		cmd += " --resume " + clcommon.ShellQuoteArg(spec.ResumeID)
	} else {
		if spec.SessionID != "" {
			cmd += " --session-id " + clcommon.ShellQuoteArg(spec.SessionID)
		}
		if spec.Model != "" {
			cmd += " --model " + clcommon.ShellQuoteArg(spec.Model)
		}
		if spec.Effort != "" {
			cmd += " --thinking " + clcommon.ShellQuoteArg(spec.Effort)
		}
	}
	for _, a := range append(vibeApprovalArgs(spec.ApprovalPolicy), vibeToolArgs(spec.ToolGovernance)...) {
		cmd += " " + clcommon.ShellQuoteArg(a)
	}
	if len(spec.ExtraArgs) > 0 {
		quoted := make([]string, len(spec.ExtraArgs))
		for i, a := range spec.ExtraArgs {
			quoted[i] = clcommon.ShellQuoteArg(a)
		}
		cmd += " " + strings.Join(quoted, " ")
	}
	if spec.InitialPrompt != "" {
		cmd += " -- " + clcommon.ShellQuoteArg(spec.InitialPrompt)
	}
	return cmd
}
