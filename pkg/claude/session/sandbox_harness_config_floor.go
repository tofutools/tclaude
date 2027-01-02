package session

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// The harness-config read-only floor.
//
// Under tclaude-layer the launch contract binds the harness's own state root
// READ-WRITE, because that is where the harness keeps the state it must write:
// transcripts, project records, todo lists, history, account/onboarding data.
// The same directory also holds the harness's POLICY and PERSISTENT-CODE
// surface — its settings file, its hook/skill/agent/command directories, its
// memory file — and those are a different kind of thing.
//
// A confined agent that writes them escalates out of its own sandbox by
// waiting:
//
//   - Claude Code's ~/.claude/settings.json carries the block
//     `tclaude setup --install-sandbox-hardening` installs, which is what walls
//     ~/.tclaude/data (operator token, remote-access CA) and ~/.claude/sessions
//     (identity forgery) off from every harness-builtin launch and from the
//     human's own ambient runs. Strip it and that wall is gone.
//   - Codex's tclaude-agent.config.toml IS the managed profile that provides
//     Codex's harness-builtin confinement. Rewrite it and the next
//     harness-builtin Codex launch comes up unconfined.
//   - A hook, skill, agent, or command dropped in any of these directories
//     executes in the human's NEXT harness session, outside any sandbox.
//
// So these paths are floored read-only by default. Claude Code's own sandbox
// already deny-writes almost exactly this set for its Bash tool; without the
// floor tclaude's outer wall is weaker than the harness's own default, which
// is backwards.
//
// Three escape hatches, in increasing bluntness:
//
//   - An operator profile that authors an explicit write grant naming EXACTLY
//     one floor path drops that single entry. The operator has to name the
//     surface, so a broad `~` or `~/.claude` write does not quietly undo the
//     floor. A write grant strictly BELOW a floor path keeps the entry and
//     reopens only the named descendant, because the narrower bind is rendered
//     after the floor's read-only one.
//   - `harness_config: "write"` turns the whole floor off, restoring the
//     pre-floor posture. It composes strictest-wins across the profile chain,
//     so an explicit `read` on any profile — including an included one —
//     outranks it.
//   - `--harness-config write` at spawn time overrides the composed chain
//     value outright as a launch contract. Humans may set it; agents need the
//     `sandbox.harness-config` permission, and lineage still applies.
//
// The floor covers only what tclaude itself enforces: tclaude-layer. Under
// harness-builtin the harness's own policy governs, and under
// resource-only/off nothing is enforced by design.
//
// Note the asymmetry with Claude Code's Bash-only deny list: a bubblewrap
// read-only bind blocks EVERYONE inside the wall, the harness process
// included. In-pane writes to a floored file therefore fail — Claude Code's
// `/config` and user-scope `/permissions`, Codex's `/model` persistence,
// Copilot's trust-folder record. That is the cost, and it is why the opt-out
// exists.

// harnessConfigFloorEntry is one floored path. A missing DIR entry is created
// so an agent cannot create the surface itself and write into it. A missing
// FILE entry is dropped instead of being created: see the resolve loop in
// harnessConfigFloorCatalog. The exception is a file whose harness was shown to
// take an empty one as none (EmptyIsAbsent): that is created empty, so a fresh
// home is protected too.
type harnessConfigFloorEntry struct {
	Path          string
	IsDir         bool
	EmptyIsAbsent bool
}

// harnessConfigFloorCatalog is the per-harness closed list, spelled relative to
// the harness state root except where an absolute path is returned. Adding to
// it narrows what an agent may write, so entries need to be surfaces the
// harness reads as policy or executes as code — not merely state the operator
// would rather keep tidy.
func harnessConfigFloorCatalog(
	harnessName string,
	stateRoot string,
) ([]harnessConfigFloorEntry, error) {
	stateRoot = filepath.Clean(strings.TrimSpace(stateRoot))
	if stateRoot == "." || !filepath.IsAbs(stateRoot) {
		return nil, fmt.Errorf(
			"harness config floor needs an absolute state root, got %q", stateRoot)
	}
	var dirs, files, emptyable []string
	under := func(names ...string) []string {
		out := make([]string, 0, len(names))
		for _, name := range names {
			out = append(out, filepath.Join(stateRoot, name))
		}
		return out
	}
	switch harnessName {
	case harness.DefaultName:
		// CLAUDE_CONFIG_DIR is pinned to the state root for every tclaude
		// launch (see ApplyClaudeConfigDirEnv), so the whole Claude Code config
		// surface really does live here.
		//
		// `local` holds the local `claude` launcher — direct code execution as
		// the human, so it belongs here even though it costs in-sandbox
		// auto-update.
		//
		// NOT floored, deliberately: `.claude.json`, `projects/`, `todos/`,
		// `history.jsonl`, `shell-snapshots/`, `statsig/`, `file-history/`.
		// Claude Code writes all of them continuously, so flooring them would
		// break the launch outright. `.claude.json` is the uncomfortable one —
		// it carries `mcpServers`, i.e. commands Claude Code execs — and it is
		// a residual hole this floor does NOT close. See "Honestly residual
		// holes" in docs/sandboxing.md.
		dirs = under("hooks", "skills", "agents", "commands", "output-styles",
			"plugins", "workflows", "routines", "rules", "local",
			"cowork_plugins")
		files = under("settings.json", "settings.local.json", "CLAUDE.md",
			"keybindings.json")
	case harness.CodexName:
		// rules/ holds Codex's execpolicy: "always allow" on an approval
		// prompt appends a prefix_rule to rules/default.rules, and every *.rules
		// file there is loaded by every later session, unsandboxed ones
		// included. Inside the wall the persist fails and Codex warns ("Failed
		// to apply execpolicy amendment") but still runs the approved command.
		// The pre-rules ~/.codex/policy/*.codexpolicy layout is no longer read
		// by Codex, so it is not listed.
		dirs = under("hooks", "prompts", "rules")
		files = under("config.toml", "hooks.json", "AGENTS.md")
		// The setup-managed profile IS Codex's harness-builtin confinement.
		// Per-launch tclaude-agent-<hex>.config.toml siblings are not floored:
		// they are generated fresh per launch and swept afterwards, so they
		// carry no authority into a future launch the way this one does.
		files = append(files, filepath.Join(
			stateRoot, harness.CodexAgentProfile+".config.toml"))
	case harness.CopilotName:
		dirs = under("hooks")
		// config.json outranks settings.json for Copilot's sandbox key, so both
		// have to be floored or the weaker one decides.
		files = under(harness.CopilotSettingsFileName, "config.json",
			"mcp-config.json")
	case harness.GeminiName:
		// Read from Gemini's Storage paths and its own Seatbelt profiles
		// (sandbox-macos-*.sb deny writes to the same policy files):
		//   - settings.json carries the tclaude hooks AND tools.sandbox, and
		//     .env is loaded into the CLI's environment at startup;
		//   - trustedFolders.json / trusted_hooks.json / policy_integrity.json
		//     are the folder-trust, project-hook-trust and policy-integrity
		//     decisions — writing them pre-answers a human's trust question
		//     for the next, unsandboxed session;
		//   - extensions/, commands/, skills/, agents/ and policies/ hold code
		//     and policy the CLI loads (extension hooks run even in untrusted
		//     folders);
		//   - GEMINI.md is the global memory the CLI injects into every
		//     session (its save_memory tool fails inside the wall, the same
		//     cost CLAUDE.md has for Claude Code).
		// NOT floored: tmp/ (chats, the ripgrep download), projects.json,
		// installation_id, the OAuth credential files (token refresh writes
		// them) and acknowledgments/.
		dirs = under("extensions", "commands", "skills", "agents", "policies")
		files = under("settings.json", ".env", "trustedFolders.json",
			"trusted_hooks.json", "policy_integrity.json", "GEMINI.md")
	case harness.PiName:
		// Nothing. A walled pi runs against tclaude's walled agent directory
		// (harness.PreparePiWalledAgentDir), whose entries are symlinks into
		// the operator's agent directory, and that directory is read-only
		// inside the wall apart from its session store
		// (piLayerPathRequirements). Every file pi loads as configuration
		// or code is therefore already read-only, present or not; the one
		// writable credential is the walled auth.json copy, which reaches
		// the host only as a validated OAuth refresh.
	case harness.VibeName:
		// What Vibe (VibePinnedVersion) loads from its home as settings or
		// code, or takes as a decision somebody made:
		//   - config.toml and config.d/ carry providers, MCP servers and the
		//     default approval policy; hooks.toml hooks; .env the environment;
		//   - trusted_folders.toml is the folder-trust decisions,
		//     auth_mechanism.json how it signs in, and
		//     managed_config_cache.json an organization's settings, which a
		//     later session applies without asking the server again;
		//   - plugins/, tools/, skills/, agents/ and prompts/ are loaded as
		//     they are, and so are the registry's skills (skills.toml names
		//     them, skills-registry-cache/store holds them);
		//   - AGENTS.md goes into every session.
		// NOT floored: logs/ (the conversations), the sign-in tokens, which
		// Vibe refreshes, plugin-data/, and the caches of prices, projects
		// and screens.
		dirs = under("config.d", "plugins", "tools", "skills", "agents", "prompts",
			filepath.Join("skills-registry-cache", "store"))
		//
		// Vibe takes an empty file as none for all but auth_mechanism.json,
		// which it would call malformed.
		files = under("auth_mechanism.json")
		emptyable = under("config.toml", "hooks.toml", ".env", "trusted_folders.toml",
			"managed_config_cache.json", "skills.toml", "AGENTS.md")
	case harness.AgyName:
		// Protect built-in extensions and the CLI settings across launches.
		// Shared Gemini configuration lives outside this writable subtree.
		dirs = under("builtin", "plugins", "skills", "agents")
		files = under("settings.json", "mcp_config.json", "hooks.json")
	case harness.OpenCode2Name:
		// The entire V2 config directory carries provider, permission,
		// plugin and agent settings. Protect even an initially absent tree.
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		config, err := openCode2LayerDir(home, ".config")
		if err != nil {
			return nil, err
		}
		dirs = []string{config}
	case harness.OpenCodeName:
		// Nothing. OpenCode's config surface is ALREADY floored by its own
		// state management: agentd's layout binds the whole ambient config
		// tree read-only (daemon-final) in both legacy-shared and private
		// modes, and in private mode the sandboxed executor reads
		// <stateRoot>/config/opencode instead of the ambient root entirely
		// (pkg/claude/agentd/opencode_state_unix.go). A catalog here would be
		// redundant, would aim at the wrong root under private state, and
		// would materialize junk in the operator's real ~/.config/opencode.
	case harness.ShellName:
		// Shell has no persistent harness policy or executable-code catalog;
		// its dedicated state root remains writable for the launch contract.
	default:
		return nil, fmt.Errorf(
			"harness config floor has no catalog for harness %q", harnessName)
	}
	entries := make([]harnessConfigFloorEntry, 0, len(dirs)+len(files))
	for _, path := range dirs {
		entries = append(entries, harnessConfigFloorEntry{Path: path, IsDir: true})
	}
	for _, path := range files {
		entries = append(entries, harnessConfigFloorEntry{Path: path})
	}
	for _, path := range emptyable {
		entries = append(entries, harnessConfigFloorEntry{Path: path, EmptyIsAbsent: true})
	}
	out := make([]harnessConfigFloorEntry, 0, len(entries))
	for _, entry := range entries {
		canonical, floorable, err := canonicalHarnessConfigFloorPath(entry.Path)
		if err != nil {
			return nil, fmt.Errorf(
				"resolve harness config floor path %q: %w", entry.Path, err)
		}
		if !floorable {
			// Disclosed, not silent, and not launch-breaking. See the doc
			// comment on canonicalHarnessConfigFloorPath for why a symlinked
			// entry cannot be floored faithfully.
			slog.Warn("harness config floor skips a symlinked path; it stays writable",
				"path", canonical, "harness", harnessName, "module", "sandbox")
			continue
		}
		if !entry.IsDir && !entry.EmptyIsAbsent {
			// A FILE the host does not have is left alone. Creating it would
			// mean inventing config content, and no invented body is reliably
			// equivalent to absent: Copilot's mcp-config.json requires an
			// `mcpServers` key, so an empty object there is not an empty
			// configuration but an invalid one, and the read-only bind then
			// makes it unfixable. Worse, this file is written to the REAL home
			// directory before the sandbox starts, so a bad body breaks the
			// harness outside tclaude too.
			//
			// Directories keep being materialized: an empty directory has no
			// schema to violate and is genuinely indistinguishable from absent,
			// and the code-execution surfaces (hooks/, skills/, agents/) are
			// where flooring actually earns its keep.
			//
			// The cost is real and accepted: an absent settings file can still
			// be created and written from inside the sandbox, and is then live
			// for the human's next unsandboxed session. Not full coverage, but
			// the most that stays usable.
			exists, err := harnessConfigFloorFileExists(canonical)
			if err != nil {
				return nil, fmt.Errorf(
					"resolve harness config floor path %q: %w", entry.Path, err)
			}
			if !exists {
				continue
			}
		}
		entry.Path = canonical
		out = append(out, entry)
	}
	return out, nil
}

// canonicalHarnessConfigFloorPath canonicalizes a floor entry through its
// PARENT only, deliberately leaving the final component unresolved, and
// reports whether the entry can be floored at all.
//
// Resolving the final component would defeat the floor for a symlinked entry.
// Dotfile managers commonly point ~/.claude/skills at a repo. Bind the
// RESOLVED target read-only and the name ~/.claude/skills is still an ordinary
// symlink dentry inside the writable state root: the agent deletes it, mkdirs
// a real directory in its place, and the human's next unsandboxed session
// loads whatever it wants. Flooring the literal name instead makes it a
// mountpoint, which cannot be unlinked from inside — the same property that
// protects every non-symlinked entry.
//
// A final component that IS a symlink therefore cannot be floored faithfully:
// binding over it resolves right back to the target. Rather than refuse the
// launch (a hard regression for every dotfiles-managed harness config) or
// pretend (a silent hole), such an entry is skipped with a warning and named
// as a known limitation in docs/sandboxing.md.
//
// Going through the parent also handles the ordinary case that
// canonicalTclaudeLayerStatePath rejects outright: an existing settings FILE
// is not a directory, and that is normal rather than an error.
func canonicalHarnessConfigFloorPath(path string) (string, bool, error) {
	parent, err := canonicalTclaudeLayerStatePath(filepath.Dir(path))
	if err != nil {
		return "", false, err
	}
	resolved := filepath.Join(parent, filepath.Base(path))
	info, err := os.Lstat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			// Nothing there yet. A dir entry gets created; a file entry is
			// dropped by the caller.
			return resolved, true, nil
		}
		return "", false, err
	}
	return resolved, info.Mode()&os.ModeSymlink == 0, nil
}

// harnessConfigFloorPaths resolves the floor for one launch and drops the
// entries an operator explicitly reopened. It returns nil when the composed
// posture opted the whole floor out.
//
// An empty list does NOT prove the floor was opted out. Entries also drop for
// per-path reasons — a symlinked name, an absent file, an operator reopen or
// deny — so a host that symlinks every catalog directory and has none of the
// catalog files yields an empty list from a launch where the floor did apply.
// Read Effective.HarnessConfig, not the length of this list, to tell the two
// apart; that is what HasCapabilities and the lineage guard do.
func harnessConfigFloorPaths(
	harnessName string,
	stateRoot string,
	access sandboxpolicy.HarnessConfigAccess,
	profileFilesystem []sandboxpolicy.FilesystemGrant,
) ([]harnessConfigFloorEntry, error) {
	if !sandboxpolicy.HarnessConfigFloorApplies(access) {
		return nil, nil
	}
	entries, err := harnessConfigFloorCatalog(harnessName, stateRoot)
	if err != nil {
		return nil, err
	}
	protectedRoots, err := sandboxpolicy.ProtectedPaths()
	if err != nil {
		return nil, fmt.Errorf("resolve protected paths for harness config floor: %w", err)
	}
	out := make([]harnessConfigFloorEntry, 0, len(entries))
	for _, entry := range entries {
		skip := false
		for _, protected := range protectedRoots {
			if sandboxpolicy.GuardContainsOrEqual(protected, entry.Path) {
				// The protected wall already hides this more completely than a
				// read-only bind would, and a contract path that intersects it
				// is refused downstream. Nothing to add.
				skip = true
				break
			}
		}
		if skip || harnessConfigFloorReopened(entry.Path, profileFilesystem) {
			continue
		}
		// A profile deny is STRICTER than the floor, so the floor has nothing
		// to add and must not materialize a host path the operator denied.
		if access, covered := sandboxpolicy.EffectiveAccessAt(
			profileFilesystem, entry.Path); covered && access == sandboxpolicy.AccessDeny {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// harnessConfigFloorReopened reports whether the operator explicitly took
// responsibility for one floored path, which drops that entry from the floor.
//
// Only a write grant at EXACTLY this path counts, and the two exclusions on
// either side are what make the axis behave:
//
//   - An ANCESTOR grant does not count. A blanket `~` or state-root write is
//     the ordinary shape of an unrelated profile, and letting it disable the
//     floor would make the default meaningless for exactly the profiles that
//     most need one.
//   - A DESCENDANT grant does not count either. `~/.claude/hooks/mine` asks
//     for one path, not for the directory, so the floor stays on the rest of
//     `~/.claude/hooks` and the narrower RW bind lands on top of it — the
//     mount plan renders ancestors first. tclaudeLayerHarnessStateRule's
//     AllowNarrowerWrite is what keeps that from reading as a contract
//     conflict and refusing the launch.
func harnessConfigFloorReopened(
	path string,
	profileFilesystem []sandboxpolicy.FilesystemGrant,
) bool {
	path = filepath.Clean(path)
	for _, grant := range profileFilesystem {
		if grant.Access != sandboxpolicy.AccessWrite {
			continue
		}
		if filepath.Clean(grant.Path) == path {
			return true
		}
	}
	return false
}

// harnessConfigFloorFileExists reports whether a floor FILE entry is present on
// the host.
//
// Lstat, not Stat. In the ordinary case the distinction is unreachable — a
// symlinked final component was already dropped as unfloorable by
// canonicalHarnessConfigFloorPath — but it decides the TOCTOU case. Swap the
// name for a DANGLING symlink between that check and this one and Stat reports
// "absent", silently dropping the entry and taking the floor off that path;
// Lstat reports "present", so the entry survives to prepareHarnessConfigFloor,
// which refuses the symlink outright. Fail closed, not open.
func harnessConfigFloorFileExists(path string) (bool, error) {
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// prepareHarnessConfigFloor materializes the floored DIRECTORIES before the
// outer layer starts. An absent ~/.claude/hooks under a writable state root is
// a directory the agent can simply create and then write into, so a floor that
// only covered directories that already existed would protect the hosts that
// need it least. An empty directory has no schema to violate, so creating one
// is indistinguishable from absent for every harness.
//
// Nor does an empty file for the harnesses and files in emptyFiles, which are
// created for the same reason.
//
// Other file entries are NOT created here — absent ones were dropped at derivation
// time, for the reasons in harnessConfigFloorCatalog's resolve loop. A file
// reaching this point is only ever inspected, never created — and one that has
// gone missing since is skipped rather than refused, matching what the mount
// renderers do with an absent bind source.
func prepareHarnessConfigFloor(paths []string, dirs, emptyFiles map[string]bool) error {
	protectedRoots, err := sandboxpolicy.ProtectedPaths()
	if err != nil {
		return fmt.Errorf("resolve protected paths for harness config floor: %w", err)
	}
	for _, path := range paths {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "." || !filepath.IsAbs(path) {
			return fmt.Errorf("harness config floor path %q is not absolute", path)
		}
		for _, protected := range protectedRoots {
			if sandboxpolicy.GuardContainsOrEqual(protected, path) {
				return fmt.Errorf(
					"harness config floor path %q is at or below protected root %q",
					path, protected)
			}
		}
		if dirs[path] {
			if err := os.MkdirAll(path, 0o700); err != nil {
				return fmt.Errorf("prepare harness config floor %q: %w", path, err)
			}
			// Lstat, not Stat: a symlinked entry is skipped at derivation
			// time, so reaching one here means it was swapped in the window
			// since. Refuse rather than bind through it.
			info, err := os.Lstat(path)
			if err != nil {
				return fmt.Errorf("inspect harness config floor %q: %w", path, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf(
					"harness config floor path %q became a symlink; refusing to bind through it", path)
			}
			if !info.IsDir() {
				return fmt.Errorf("harness config floor path %q is not a directory", path)
			}
			continue
		}
		if emptyFiles[path] {
			// O_EXCL: never touches what is there, a link included.
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err == nil {
				err = file.Close()
			} else if os.IsExist(err) {
				err = nil
			}
			if err != nil {
				return fmt.Errorf("prepare harness config floor %q: %w", path, err)
			}
		}
		// Never created, never truncated: an operator's real settings file is
		// only ever inspected here.
		//
		// Absent means it was removed in the window since derivation — the same
		// process microseconds earlier, so an editor that truncates-and-rewrites
		// rather than renaming, or a concurrent setup run. Skip rather than
		// refuse: the bwrap renderer already drops a mount whose source is
		// missing (bwrapBindSourceExists), so erroring here would invent a hard
		// launch failure for a condition the rest of the layer treats as
		// benign. The outcome is exactly the posture an absent file gets at
		// derivation — unfloored — reached by a different route.
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				slog.Warn("harness config floor skips a file removed since derivation",
					"path", path, "module", "sandbox")
				continue
			}
			return fmt.Errorf("inspect harness config floor %q: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf(
				"harness config floor path %q is a symlink; refusing to bind it read-only", path)
		}
		if info.IsDir() {
			return fmt.Errorf(
				"harness config floor path %q is a directory but the catalog expects a file", path)
		}
	}
	return nil
}
