package agent

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/session"
	"golang.org/x/term"
)

func init() {
	session.JoinGroupHandler = RunJoinGroup
	session.AgentResumeResolver = resolveAgentForResume
	session.AutomaticGroupMatcher = func(params *session.NewParams) (string, error) {
		match, err := MatchingDirectoryGroup(launchDir(params))
		if err != nil || match == nil {
			return "", err
		}
		return match.Name, nil
	}
}

// RunJoinGroup implements explicit --join-group and the directory-discovery
// variants used by a bare `tclaude`. All of them are adapted to SpawnParams and
// handed to RunSpawn, so the terminal entrypoint has the same validation,
// profile precedence, worktree handling, permissions, and wire shape as
// `tclaude agent spawn` and the dashboard modal.
func RunJoinGroup(params *session.NewParams) error {
	if params.Resume != "" {
		return fmt.Errorf("group joining cannot be combined with --resume (spawn always creates a fresh session)")
	}
	if params.Label != "" {
		// The spawn request has no label: agentd mints it, from the agent's
		// name when agent.spawn_label_from_name is on. -n is the equivalent.
		return fmt.Errorf("--label names a solo session and can't be used when joining a group; to name the agent, use -n NAME instead (with config agent.spawn_label_from_name on, the name is also its tmux label)")
	}
	// Refuse a doubled brief before discovery can create a group.
	if strings.TrimSpace(params.InitialPrompt) != "" &&
		(strings.TrimSpace(params.InitialMessage) != "" || strings.TrimSpace(params.File) != "") {
		return fmt.Errorf("--initial-prompt and %s both set the agent's startup brief on a group launch; pass only one", briefFlag(params))
	}

	group := strings.TrimSpace(params.JoinGroup)
	explicitGroup := group != ""
	if group == "" {
		var err error
		group, err = automaticGroupForDir(params)
		if err != nil {
			return err
		}
		if group == "" {
			return session.ErrNoAutomaticGroupMatch
		}
	}
	if !explicitGroup && !DaemonAvailable() {
		return automaticDaemonFallback(os.Stdin, cliStderr, term.IsTerminal(int(os.Stdin.Fd())))
	}
	if !explicitGroup {
		canonicalDir, err := canonicalGroupDir(launchDir(params))
		if err != nil {
			return fmt.Errorf("normalize launch directory: %w", err)
		}
		params.Dir = canonicalDir
	}
	params.JoinGroup = group
	// Only now is this a group launch: a directory with no match falls back
	// to a solo session, where --initial-prompt stays the harness prompt.
	carryInitialPromptAsBrief(params)

	spawn := spawnParamsForJoinedSession(params, group)
	resp, rc := RunSpawn(spawn, cliStdout, cliStderr, os.Stdin)
	if rc != rcOK {
		return fmt.Errorf("spawn into group %q failed (exit %d)", group, rc)
	}
	if params.Detached || resp == nil {
		return nil
	}

	fmt.Fprintln(cliStdout, "\nAttaching... (Ctrl+B D to detach)")
	return session.AttachToSession(resp.Label, resp.TmuxSession, false)
}

// carryInitialPromptAsBrief maps --initial-prompt onto the spawn's startup
// brief (-i/--initial-message), the field the dashboard spawn dialog fills.
// A group spawn's first-turn prompt slot belongs to agentd (the Claude Code
// agent welcome, a Codex conv-id seed), so the human's text cannot go there
// raw; as the brief it is delivered with the welcome instead. RunJoinGroup
// refuses both together rather than merging them, since neither order is
// obviously right.
func carryInitialPromptAsBrief(params *session.NewParams) {
	if strings.TrimSpace(params.InitialPrompt) == "" {
		return
	}
	params.InitialMessage = params.InitialPrompt
	params.InitialPrompt = ""
}

func briefFlag(params *session.NewParams) string {
	if strings.TrimSpace(params.File) != "" {
		return "--file"
	}
	return "--initial-message"
}

func automaticDaemonFallback(in io.Reader, out io.Writer, interactive bool) error {
	if !interactive {
		return fmt.Errorf("agentd is unavailable; pass --no-daemon to start a solo session non-interactively, or see `tclaude agentd serve --help`")
	}
	if !confirmSoloWithoutDaemon(in, out) {
		return fmt.Errorf("agentd is unavailable; session startup canceled (pass --no-daemon to start solo, or see `tclaude agentd serve --help`)")
	}
	return session.ErrNoAutomaticGroupMatch
}

func confirmSoloWithoutDaemon(in io.Reader, out io.Writer) bool {
	fmt.Fprintln(out, "agentd is unavailable, so this session cannot join its matching group or use agent features.")
	fmt.Fprintln(out, "See `tclaude agentd serve --help` for daemon setup, or pass --no-daemon to skip this prompt.")
	fmt.Fprint(out, "Start a solo session anyway? [y/N]: ")
	answer, _ := bufio.NewReader(in).ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

func spawnParamsForJoinedSession(params *session.NewParams, group string) *SpawnParams {
	spawn := &SpawnParams{
		// The caller attaches to the session at once; waiting in the
		// capacity queue would leave it nothing to attach to.
		NoQueue:                true,
		Group:                  group,
		Name:                   params.Name,
		Role:                   params.Role,
		Descr:                  params.Descr,
		InitialMessage:         params.InitialMessage,
		File:                   params.File,
		ReplyTo:                params.ReplyTo,
		Cwd:                    launchDir(params),
		Timeout:                params.SpawnTimeout,
		Profile:                params.Profile,
		SandboxProfile:         params.SandboxProfile,
		OmitSandboxProfiles:    params.OmitSandboxProfiles,
		Worktree:               params.Worktree,
		WorktreeBase:           params.WorktreeBase,
		WorktreeRepo:           params.WorktreeRepo,
		AskHuman:               params.AskHuman,
		AutoFocus:              params.AutoFocus,
		NoGroupContext:         params.NoGroupContext,
		Task:                   params.Task,
		TaskLabel:              params.TaskLabel,
		Effort:                 params.Effort,
		Model:                  params.Model,
		ModelProxy:             params.ModelProxy,
		Harness:                params.Harness,
		Sandbox:                params.Sandbox,
		AskUserQuestionTimeout: params.AskUserQuestionTimeout,
		Approval:               params.Approval,
		ToolGovernance:         params.ToolGovernance,
		AutoReview:             params.AutoReview,
		TrustDir:               params.TrustDir,
		RemoteControl:          params.RemoteControl,
		AutoMemory:             params.AutoMemory,
		PeerMessaging:          params.PeerMessaging,
		ContextFeatures:        params.ContextFeatures,
		AutoCompactWindow:      params.AutoCompactWindow,
		ContextWindowMax:       params.ContextWindowMax,
		CopilotAPI:             params.CopilotAPI,
		CodexAppServer:         params.CodexAppServer,
		FastMode:               params.FastMode,
		SandboxImpl:            params.SandboxImpl,
		Owner:                  params.Owner,
		NoOwner:                params.NoOwner,
	}
	spawn.codexAppServerSpecified = params.CodexAppServerSpecified
	return spawn
}

// automaticGroupForDir finds the single active group whose canonical default
// cwd exactly equals this launch's canonical cwd. Parent/child containment is
// intentionally not a match: a nested repository can have its own group and a
// directory must never ambiguously inherit the nearest-looking parent.
// MatchingDirectoryGroup is the common canonical-CWD matcher for session
// auto-join and ask sandbox policy. It never creates or joins a group.
func MatchingDirectoryGroup(raw string) (*db.AgentGroup, error) {
	cwd, err := canonicalGroupDir(raw)
	if err != nil {
		return nil, fmt.Errorf("normalize launch directory: %w", err)
	}
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil, fmt.Errorf("list groups for directory auto-join: %w", err)
	}

	var matches []*db.AgentGroup
	for _, group := range groups {
		if group.IsArchived() || strings.TrimSpace(group.DefaultCwd) == "" {
			continue
		}
		groupDir, normalizeErr := canonicalGroupDir(group.DefaultCwd)
		if normalizeErr == nil && groupDir == cwd {
			matches = append(matches, group)
		}
	}
	if len(matches) > 1 {
		var names []string
		var defaults []*db.AgentGroup
		for _, match := range matches {
			names = append(names, match.Name)
			if match.DefaultSpawnGroup {
				defaults = append(defaults, match)
			}
		}
		if len(defaults) == 1 {
			return defaults[0], nil
		}
		if len(defaults) > 1 {
			return nil, fmt.Errorf("directory %q matches multiple groups (%s) and more than one is marked as the directory auto-join default; clear the conflicting defaults in the dashboard group settings", cwd, strings.Join(names, ", "))
		}
		return nil, fmt.Errorf("directory %q matches multiple groups (%s); choose one with --join-group, or in the dashboard Groups tab open that group's ⚙ menu and select 'make directory auto-join default'", cwd, strings.Join(names, ", "))
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return nil, nil
}

func automaticGroupForDir(params *session.NewParams) (string, error) {
	cwd, err := canonicalGroupDir(launchDir(params))
	if err != nil {
		return "", fmt.Errorf("normalize launch directory: %w", err)
	}
	match, err := MatchingDirectoryGroup(cwd)
	if err != nil {
		return "", err
	}
	if match != nil {
		return match.Name, nil
	}
	groups, err := db.ListAgentGroups()
	if err != nil {
		return "", err
	}

	if !params.AutoJoinOrCreateGroup {
		return "", nil
	}

	name := availableDirectoryGroupName(cwd, groups)
	ask, err := ParseAskHuman(params.AskHuman)
	if err != nil {
		return "", err
	}
	if rc := RequireDaemonOrExit(cliStderr); rc != rcOK {
		return "", fmt.Errorf("daemon required to create directory group %q", name)
	}
	var created struct {
		Name string `json:"name"`
	}
	if err := agentwire.DaemonRequest(http.MethodPost, "/v1/groups", map[string]any{
		"name":        name,
		"default_cwd": cwd,
	}, &created, agentwire.DaemonOpts{AskHuman: ask}); err != nil {
		return "", fmt.Errorf("create group %q for %q: %w", name, cwd, err)
	}
	fmt.Fprintf(cliStdout, "Created group %q for %s\n", created.Name, cwd)
	params.Dir = cwd
	return created.Name, nil
}

func launchDir(params *session.NewParams) string {
	if dir := strings.TrimSpace(params.Dir); dir != "" {
		return dir
	}
	wd, _ := os.Getwd()
	return wd
}

// canonicalGroupDir follows the same durable identity convention used by the
// worktree cleanup guards: absolute + clean, with symlinks resolved when the
// directory exists. Both the stored group path and launch path take this route.
func canonicalGroupDir(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		raw = filepath.Join(home, strings.TrimPrefix(raw, "~/"))
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if real, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		abs = filepath.Clean(real)
	}
	return abs, nil
}

func availableDirectoryGroupName(cwd string, groups []*db.AgentGroup) string {
	base := agentwire.NormalizeSpawnName(filepath.Base(cwd))
	if base == "" {
		base = "group"
	}
	taken := make(map[string]bool, len(groups))
	for _, group := range groups {
		taken[group.Name] = true
	}
	if !taken[base] {
		return base
	}
	for suffix := 2; ; suffix++ {
		tail := "-" + strconv.Itoa(suffix)
		stem := base
		if len(stem)+len(tail) > agentwire.MaxSpawnNameLen {
			stem = strings.TrimRight(stem[:agentwire.MaxSpawnNameLen-len(tail)], "-")
		}
		candidate := stem + tail
		if !taken[candidate] {
			return candidate
		}
	}
}
