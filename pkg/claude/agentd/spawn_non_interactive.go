package agentd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"github.com/tofutools/tclaude/pkg/common/executil"
	"github.com/tofutools/tclaude/pkg/federation/jobstream"
)

const maxNonInteractiveOutputBytes = 4 << 20

var prepareNonInteractiveResourceCgroup = session.PrepareResourceCgroup
var configureNonInteractiveResourceCgroup = session.ConfigureProcessResourceCgroup
var validateNonInteractivePreparedResourceCgroup = session.ValidatePreparedResourceCgroup
var removeNonInteractiveResourceCgroup = session.RemoveResourceCgroup
var killNonInteractiveResourceCgroupMembers = session.KillResourceCgroupMembers
var runNonInteractiveTmuxCommand = runNonInteractiveThroughTmux

type nonInteractiveSpawnResult struct {
	Notes       []string `json:"notes,omitempty"`
	StdoutBytes []byte   `json:"stdout_bytes,omitempty"`
	StderrBytes []byte   `json:"stderr_bytes,omitempty"`
	Stdout      string   `json:"stdout"`
	Stderr      string   `json:"stderr"`
	ExitCode    int      `json:"exit_code"`
}

// runNonInteractiveSpawn uses the ordinary spawn boundary's resolved fields,
// but does not allocate a conversation or group membership.
func runNonInteractiveSpawn(parent context.Context, p spawnParams, seconds int64) (out nonInteractiveSpawnResult, failure *spawnFailure) {
	if p.CleanupDirWriteProof {
		defer cleanupDirWriteProofMarkers(p.DirWriteProofToken, p.DirWriteProofDirs)
	}
	bad := func(kind, message string) (nonInteractiveSpawnResult, *spawnFailure) {
		return nonInteractiveSpawnResult{}, &spawnFailure{Status: 400, Kind: kind, Msg: message}
	}
	if p.ModelProxy != "" && p.ModelProxy != "off" {
		return bad("unsupported_model_proxy", fmt.Sprintf("one-shot runs cannot use model gateway %q without a gateway caller identity; use an interactive worker or --model-proxy off", p.ModelProxy))
	}
	hostFailure := func(kind, message string) (nonInteractiveSpawnResult, *spawnFailure) {
		return nonInteractiveSpawnResult{}, &spawnFailure{Status: 502, Kind: kind, Msg: message}
	}
	if seconds == 0 {
		seconds = 3600
	}
	if seconds < 1 || seconds > 24*3600 {
		return bad("invalid_timeout", "non-interactive timeout must be between 1 second and 24 hours")
	}
	if p.SandboxImplementation != "" {
		// Normalize before comparing raw strings: a stored legacy value maps
		// onto the implementation it now means.
		implementation, err := sandboxpolicy.NormalizeImplementation(p.SandboxImplementation)
		if err != nil {
			return bad("unsupported_sandbox", "non-interactive runs cannot replay this sandbox implementation")
		}
		p.SandboxImplementation = string(implementation)
	}
	layer := p.SandboxImplementation == string(sandboxpolicy.ImplementationTclaudeLayer)
	if snapshot := p.EffectiveSandbox; snapshot != nil {
		effective := snapshot.Effective
		if !layer && (effective.NetworkAccess == sandboxpolicy.NetworkAccessNone || effective.Network != nil ||
			effective.UnixSockets != nil || len(effective.Tmpfs) > 0 ||
			effective.FilesystemRoot == sandboxpolicy.FilesystemRootSeparate) {
			return bad("unsupported_sandbox", "the resolved sandbox has restrictions that a one-shot run cannot enforce")
		}
		if !layer && p.Harness == harness.ShellName && len(effective.Filesystem) > 0 {
			return bad("unsupported_sandbox", "a one-shot shell cannot enforce filesystem sandbox rules")
		}
	}
	h, err := harness.Resolve(p.Harness)
	if err != nil {
		return bad("invalid_harness", err.Error())
	}
	if h.Name != harness.ShellName && !h.CanReplayOneShotLaunchPosture() {
		return bad("unsupported_harness", fmt.Sprintf("harness %q cannot run a one-shot launch with its resolved posture", h.Name))
	}
	prepared, prepareFailure := prepareOneShotLaunch(p, h, harness.AskSpec{
		Prompt: p.InitialMessage, Print: true, Ephemeral: true, Model: p.Model, Effort: p.Effort,
	}, false)
	if prepareFailure != nil {
		return nonInteractiveSpawnResult{}, prepareFailure
	}
	defer func() {
		for _, note := range prepared.Close() {
			if failure != nil {
				failure.Msg += "; " + note
			} else {
				out.Notes = append(out.Notes, note)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(parent, time.Duration(seconds)*time.Second)
	defer cancel()
	command := nonInteractiveCommand{
		Argv: prepared.Argv, Cwd: p.Cwd,
		// A one-shot has no session row or group member. Installed harness
		// callbacks cannot be attributed to it, so suppress those callbacks
		// before they reach the broker and raise an unplaceable-caller alert.
		Env:                   prepared.Env,
		SandboxImplementation: p.SandboxImplementation,
		TimeoutSeconds:        seconds,
		TmuxSessionName:       p.OneShotName,
		RemoteJob:             p.RemoteJob,
	}
	if p.RemoteJob != nil {
		command.JobLiveOutput = p.RemoteJob.LivePath
	}
	command.ResourceLimits, command.ResourceCgroupDir = prepared.ResourceLimits, prepared.ResourceCgroupDir

	if fail := reassertDirWriteProof(p.DirWriteProofDirs); fail != nil {
		return nonInteractiveSpawnResult{}, fail
	}
	if p.CleanupDirWriteProof {
		cleanupDirWriteProofMarkers(p.DirWriteProofToken, p.DirWriteProofDirs)
	}
	finish := func(result nonInteractiveSpawnResult, failure *spawnFailure) (nonInteractiveSpawnResult, *spawnFailure) {
		if cfg, err := config.Load(); err == nil && cfg.HTTPProxyConfigured() {
			result.Notes = append(result.Notes, "Named HTTP proxy URLs are omitted from one-shot runs because they have no gateway caller identity; use an interactive spawn for named proxies.")
		}
		if failure == nil && result.ExitCode == 0 && h.Name != harness.ShellName {
			// Harness CLIs print diagnostics and session metadata to stderr even
			// when the requested answer succeeded. The one-shot's answer is stdout.
			result.Stderr = ""
		}
		return result, failure
	}
	if err := prepared.MarkLaunchAttempt(); err != nil {
		return hostFailure("sandbox_init", err.Error())
	}
	if p.onLaunchAttempt != nil {
		p.onLaunchAttempt()
	}
	if runtime.GOOS == "linux" || p.RemoteJob != nil {
		return finish(runNonInteractiveTmuxCommand(ctx, command))
	}

	return finish(executeNonInteractiveCommand(ctx, command))
}

type nonInteractiveCommand struct {
	JobLiveOutput         string                       `json:"job_live_output,omitempty"`
	Argv                  []string                     `json:"argv"`
	Cwd                   string                       `json:"cwd"`
	Env                   []string                     `json:"env"`
	SandboxImplementation string                       `json:"sandbox_implementation"`
	ResourceLimits        sandboxpolicy.ResourceLimits `json:"resource_limits"`
	ResourceCgroupDir     string                       `json:"resource_cgroup_dir,omitempty"`
	TimeoutSeconds        int64                        `json:"timeout_seconds"`
	ObservePane           bool                         `json:"-"`
	// TmuxSessionName names the Linux one-shot pane's tmux session. Empty
	// picks a generated one-shot-<id>. Daemon-side only.
	TmuxSessionName string               `json:"-"`
	RemoteJob       *federationJobLaunch `json:"-"`
}

func executeNonInteractiveCommand(ctx context.Context, command nonInteractiveCommand) (out nonInteractiveSpawnResult, failure *spawnFailure) {
	defer func() {
		if command.JobLiveOutput != "" {
			out.StdoutBytes = []byte(out.Stdout)
			out.StderrBytes = []byte(out.Stderr)
		}
	}()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	hostFailure := func(kind, message string) (nonInteractiveSpawnResult, *spawnFailure) {
		return nonInteractiveSpawnResult{}, &spawnFailure{Status: 502, Kind: kind, Msg: message}
	}
	bad := func(kind, message string) (nonInteractiveSpawnResult, *spawnFailure) {
		return nonInteractiveSpawnResult{}, &spawnFailure{Status: 400, Kind: kind, Msg: message}
	}
	stdout := &boundedHeadBuffer{max: maxNonInteractiveOutputBytes, onLimit: cancel}
	stderr := &boundedHeadBuffer{max: maxNonInteractiveOutputBytes, onLimit: cancel}
	cmd := executil.CommandContextWithGrace(runCtx, 0, command.Argv[0], command.Argv[1:]...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = command.Cwd
	cmd.Stdin = nil
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if command.ObservePane {
		cmd.Stdout = io.MultiWriter(stdout, bestEffortPaneWriter{os.Stdout})
		cmd.Stderr = io.MultiWriter(stderr, bestEffortPaneWriter{os.Stderr})
	}
	if command.JobLiveOutput != "" {
		file, e := openFederationJobLiveWriter(command.JobLiveOutput)
		if e != nil {
			return hostFailure("live_output", e.Error())
		}
		defer func() { _ = file.Close() }()
		frames := jobstream.NewEncoder(file)
		cmd.Stdout = io.MultiWriter(cmd.Stdout, frames.Channel(jobstream.Stdout))
		cmd.Stderr = io.MultiWriter(cmd.Stderr, frames.Channel(jobstream.Stderr))
	}
	cmd.Env = command.Env
	if command.ResourceLimits.Enabled() || command.ResourceCgroupDir != "" {
		limits := command.ResourceLimits
		implementation, implErr := sandboxpolicy.NormalizeImplementation(command.SandboxImplementation)
		if implErr != nil {
			return bad("unsupported_sandbox", implErr.Error())
		}
		if err := sandboxpolicy.ValidateResourceLimitTarget(limits, implementation, runtime.GOOS); err != nil {
			return bad("unsupported_sandbox", err.Error())
		}
		cgroupDir := command.ResourceCgroupDir
		if cgroupDir == "" {
			return hostFailure("resource_limit_init", "one-shot resource limits require a daemon-prepared cgroup")
		}
		if err := validateNonInteractivePreparedResourceCgroup(cgroupDir, limits); err != nil {
			return hostFailure("resource_limit_init", err.Error())
		}
		closeFD, configureErr := configureNonInteractiveResourceCgroup(cmd.Cmd, cgroupDir)
		if configureErr != nil {
			return hostFailure("resource_limit_init", configureErr.Error())
		}
		defer closeFD()
		stopCgroupKill := context.AfterFunc(runCtx, func() {
			if err := killNonInteractiveResourceCgroupMembers(cgroupDir); err != nil {
				slog.Warn("one-shot resource cgroup cancellation failed", "dir", cgroupDir, "error", err)
			}
		})
		defer stopCgroupKill()
	}
	zzStart := time.Now()
	err := cmd.Start()
	if err == nil {
		zzStop := zzWatchPipes(cmd.Process.Pid)
		err = cmd.Wait()
		zzStop()
	}
	if command.JobLiveOutput != "" && err != nil {
		zzNote(fmt.Sprintf("run took %s err=%v (%T) ctx=%v", time.Since(zzStart), err, err, ctx.Err()))
	}
	// The leader may have exited while children in its process group still hold
	// stdout or stderr open. WaitDelay bounds pipe draining; reap that group
	// before returning. A resource cgroup additionally catches descendants that
	// created a different process group or session.
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if stdout.truncated || stderr.truncated {
		return nonInteractiveSpawnResult{Stdout: stdout.String(), Stderr: stderr.String() + "\nnon-interactive output exceeded 4 MiB\n", ExitCode: 125}, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nonInteractiveSpawnResult{Stdout: stdout.String(), Stderr: stderr.String() + fmt.Sprintf("run timed out after %s\n", time.Duration(command.TimeoutSeconds)*time.Second), ExitCode: 124}, nil
	}
	result := nonInteractiveSpawnResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return result, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			result.ExitCode = 128 + int(status.Signal())
			return result, nil
		}
		result.ExitCode = exit.ExitCode()
		return result, nil
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		result.ExitCode = 125
		result.Stderr += "\nrun ended with output pipes still open\n"
		return result, nil
	}
	return nonInteractiveSpawnResult{}, &spawnFailure{Status: 502, Kind: "run_failed", Msg: err.Error()}
}

// A detached pane may close while the command is still winding down. Keep
// capturing its output even if the terminal can no longer accept writes.
type bestEffortPaneWriter struct{ io.Writer }

func (w bestEffortPaneWriter) Write(p []byte) (int, error) {
	_, _ = w.Writer.Write(p)
	return len(p), nil
}

func prepareNonInteractiveWithTclaudeLayer(p spawnParams, h *harness.Harness, argv []string, preLaunch string) (string, error) {
	return wrapOneShotLayer(h, p.Cwd, p.EffectiveSandbox, p.GitWorktreeWriteDirs, argv, preLaunch)
}

// wrapOneShotWithTclaudeLayer renders a one-shot argv as a shell command run
// inside tclaude's built-in sandbox for cwd and snapshot. Shared by
// non-interactive spawns and séances replaying a tclaude-layer generation.
func wrapOneShotWithTclaudeLayer(
	h *harness.Harness, cwd string, snapshot *sandboxpolicy.Snapshot, gitWriteDirs, argv []string,
) (string, error) {
	return wrapOneShotLayer(h, cwd, snapshot, gitWriteDirs, argv, "")
}

func wrapOneShotLayer(
	h *harness.Harness, cwd string, snapshot *sandboxpolicy.Snapshot, gitWriteDirs, argv []string, preLaunch string,
) (string, error) {
	input := session.TclaudeLayerLaunchInput{
		HarnessName: h.Name, Cwd: cwd, Snapshot: snapshot,
		GitWriteDirs: append([]string(nil), gitWriteDirs...),
	}
	// The executable `session new` pins for this harness: Claude and Codex
	// on Linux whatever the root, so before the first build, whose posture
	// checks then see their read paths, as they always did. pi and Gemini
	// pin only under a constructed root, which needs that first build.
	pinned, pinnedExecutable, err := session.ResolveTclaudeLayerExecutable(h.Name, sandboxpolicy.RootHostInherited)
	if err != nil {
		return "", err
	}
	if pinnedExecutable {
		if argv, err = spliceOneShotExecutable(argv, h.Spawn.Binary(), pinned); err != nil {
			return "", err
		}
		input.HarnessReadPaths = append(input.HarnessReadPaths, pinned.ReadPaths...)
	}
	var piEnv []string
	if h.Name == harness.PiName {
		// As a pane launch: pi runs against a walled agent directory of its
		// own, never the operator's. A one-shot is keyed by an id of its
		// own, so it never shares one with a running agent, and the daemon
		// removes it once nothing has a session under that id.
		walled, err := harness.PreparePiWalledAgentDir(uuid.NewString())
		if err != nil {
			return "", err
		}
		input.StateRoot = walled
		piEnv = append(piEnv, harness.PiAgentDirEnvVar+"="+walled)
	}
	spec, err := session.BuildTclaudeLayerLaunchSpec(input)
	if err != nil {
		return "", err
	}
	posture, err := session.TclaudeLayerNetworkPosture(spec.Effective)
	if err != nil {
		return "", err
	}
	root, err := session.TclaudeLayerRootPosture(posture, spec.Effective)
	if err != nil {
		return "", err
	}
	if h.Name == harness.PiName {
		axes, err := sandboxpolicy.PlannedEffectiveAccessAxes(spec.Effective)
		if err != nil {
			return "", err
		}
		// Under a filtered network pi runs offline, as the pane launch does
		// (piFilteredNetworkPrefix).
		if posture == sandboxpolicy.NetworkFiltered && !sandboxpolicy.NetworkRulesArePrivateRoutedOpen(axes.Network) {
			for name, value := range harness.PiFilteredNetworkEnv() {
				piEnv = append(piEnv, name+"="+value)
			}
			sort.Strings(piEnv[1:])
		}
	}
	// pi and Gemini (Node CLIs, absent from a constructed root unless
	// started by absolute path with their runtime mounted) under a
	// constructed root. A host-inherited root keeps resolving the bare name
	// on the pane's own PATH.
	if !pinnedExecutable && root == sandboxpolicy.RootConstructed {
		late, ok, err := session.ResolveTclaudeLayerExecutable(h.Name, root)
		if err != nil {
			return "", err
		}
		if ok {
			if argv, err = spliceOneShotExecutable(argv, h.Spawn.Binary(), late); err != nil {
				return "", err
			}
			input.HarnessReadPaths = append(input.HarnessReadPaths, late.ReadPaths...)
			if h.Name == harness.PiName {
				// What pi's managed launcher would have exported to the CLI
				// pinned in its place, as the pane launch does.
				if install := harness.PiManagedInstallRoot(late.Path); install != "" {
					piEnv = append(piEnv, harness.PiManagedInstallEnvVar+"="+install)
				}
			}
			if spec, err = session.BuildTclaudeLayerLaunchSpec(input); err != nil {
				return "", err
			}
		}
	}
	if h.Name == harness.PiName {
		argv = slices.Concat([]string{"env"}, piEnv, argv)
	}
	if err := session.PrepareTclaudeLayerHarnessState(spec); err != nil {
		return "", err
	}
	binary, _, err := resolveOneShotLayerServer(posture, root, spec.Contract.NetworkEngine)
	if err != nil {
		return "", err
	}
	command := "exec " + quoteOneShotArgv(argv)
	if preLaunch != "" {
		command = preLaunch + command
		// The ordinary pane bootstrap uses Bash too. Run the fragments in
		// that shell inside the outer wall, not in the host /bin/sh wrapper.
		command = "exec " + quoteOneShotArgv(append(clcommon.BootstrapShellArgv(), "-c", command))
	}
	return session.WrapTclaudeLayerServerSpec(binary, spec, command)
}

// spliceOneShotExecutable replaces the harness binary in a one-shot argv
// with the pinned entry point, preceded by its interpreter when it has one.
// argv[0] is replaced when it names the binary, bare or as a path (a séance
// may already have set an absolute Codex path there); otherwise the first
// bare occurrence is, since Gemini's argv can start with an env prefix.
func spliceOneShotExecutable(argv []string, binary string, pinned session.TclaudeLayerExecutable) ([]string, error) {
	at := slices.Index(argv, binary)
	if len(argv) > 0 && filepath.Base(argv[0]) == binary {
		at = 0
	}
	if at < 0 {
		return nil, fmt.Errorf("%s one-shot argv has no %s binary", binary, binary)
	}
	entry := []string{pinned.Path}
	if pinned.Interpreter != "" {
		entry = []string{pinned.Interpreter, pinned.Path}
	}
	return slices.Concat(argv[:at], entry, argv[at+1:]), nil
}

// resolveOneShotLayerServer finds the launcher binary for a one-shot behind
// tclaude's sandbox. A variable so tests can render the command without
// probing the host's bwrap.
var resolveOneShotLayerServer = session.ResolveTclaudeLayerServerForEngine

func quoteOneShotArgv(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = clcommon.ShellQuoteArg(arg)
	}
	return strings.Join(quoted, " ")
}

func oneShotPolicyFailure(snapshot *sandboxpolicy.Snapshot, err error) string {
	if snapshot == nil {
		return err.Error()
	}
	var profiles, blocks []string
	for _, source := range snapshot.Effective.Provenance.Applied {
		profiles = append(profiles, fmt.Sprintf("%s %q", source.Scope, source.Profile))
	}
	for _, block := range snapshot.Effective.PreLaunch {
		blocks = append(blocks, block.Name)
	}
	return fmt.Sprintf("%s (sandbox profiles: %s; agent_directories: %s; pre_launch blocks: %s). An operator can enable the missing capability or adjust the supplying profile; another --sandbox-profile cannot remove inherited global/group settings.",
		err, strings.Join(profiles, ", "), strings.Join(snapshot.Effective.AgentDirectories, ", "), strings.Join(blocks, ", "))
}
