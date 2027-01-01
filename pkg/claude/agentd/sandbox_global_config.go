package agentd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// sandboxGlobalFilesystemRuleJSON is one read-only filesystem row inherited
// from a harness-level config file. These rows are deliberately separate from
// sandboxProfileJSON.Filesystem: the dashboard may explain the effective
// launch context without accidentally persisting ambient config into a named
// profile.
type sandboxGlobalFilesystemRuleJSON struct {
	Path      string                                  `json:"path"`
	Access    string                                  `json:"access"`
	Harnesses []string                                `json:"harnesses"`
	Origins   []sandboxGlobalFilesystemRuleOriginJSON `json:"origins"`
}

type sandboxGlobalFilesystemRuleOriginJSON struct {
	Harness string `json:"harness"`
	Source  string `json:"source"`
	Setting string `json:"setting"`
	Access  string `json:"access"`
	Note    string `json:"note,omitempty"`
}

type sandboxGlobalFilesystemRulesJSON struct {
	HarnessNotes map[string]string                 `json:"harness_notes,omitempty"`
	Filesystem   []sandboxGlobalFilesystemRuleJSON `json:"filesystem"`
	Warnings     []string                          `json:"warnings"`
}

type sandboxGlobalFilesystemRuleCandidate struct {
	path   string
	access string
	origin sandboxGlobalFilesystemRuleOriginJSON
}

type sandboxGlobalAccessRuleOriginJSON struct {
	Harness string `json:"harness"`
	Source  string `json:"source"`
	Setting string `json:"setting"`
	Note    string `json:"note,omitempty"`
}

type sandboxGlobalAccessRuleJSON struct {
	Mode   string                            `json:"mode,omitempty"`
	Entry  any                               `json:"entry,omitempty"`
	Origin sandboxGlobalAccessRuleOriginJSON `json:"origin"`
}

type sandboxGlobalAccessRulesJSON struct {
	HarnessNotes map[string]string             `json:"harness_notes,omitempty"`
	Network      []sandboxGlobalAccessRuleJSON `json:"network"`
	UnixSockets  []sandboxGlobalAccessRuleJSON `json:"unix_sockets"`
	Warnings     []string                      `json:"warnings"`
}

type sandboxAccessTemplateJSON struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Group   string `json:"group,omitempty"`
	Mode    string `json:"mode"`
	Entries any    `json:"entries"`
	Note    string `json:"note"`
	Warning string `json:"warning,omitempty"`
}

// A native global layer must be declared even when the harness deliberately
// contributes none. These notes explain empty per-harness projections to API
// and dashboard consumers instead of suggesting Claude settings apply to all.
var sandboxGlobalConfigSupport = map[string]string{
	harness.DefaultName:   "",
	harness.CodexName:     "",
	harness.GeminiName:    "Gemini tools.sandbox selects a fixed or container posture, not per-path global OS rules; use a tclaude-layer profile for path rules",
	harness.CopilotName:   "Copilot's native global sandbox confines commands rather than built-in file edits; use a tclaude-layer profile for OS path rules",
	harness.OpenCodeName:  "OpenCode global permissions are soft tool controls rather than an OS filesystem baseline; use a tclaude-layer profile for OS path rules",
	harness.ShellName:     "Shell has no harness-global sandbox policy; use a tclaude-layer profile",
	harness.PiName:        "pi has no sandbox and no global sandbox policy; use a tclaude-layer profile",
	harness.OpenCode2Name: "OpenCode 2 has no global OS sandbox policy",
	harness.AgyName:       "Antigravity has no verified global OS sandbox policy",
	harness.VibeName:      "Vibe has no sandbox and no global sandbox policy; use a tclaude-layer profile",
}

func sandboxGlobalHarnessNotes() map[string]string {
	notes := map[string]string{}
	for _, name := range harness.Names() {
		reason, declared := sandboxGlobalConfigSupport[name]
		if !declared {
			reason = "Global sandbox config support is not declared for this harness"
		}
		if reason != "" {
			notes[name] = reason
		}
	}
	return notes
}

func sandboxGlobalAccessRules(home string) sandboxGlobalAccessRulesJSON {
	out := sandboxGlobalAccessRulesJSON{
		HarnessNotes: sandboxGlobalHarnessNotes(),
		Network:      []sandboxGlobalAccessRuleJSON{},
		UnixSockets:  []sandboxGlobalAccessRuleJSON{},
		Warnings:     []string{},
	}
	path := session.ClaudeSettingsPath()
	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case os.IsNotExist(err):
		case err != nil:
			out.Warnings = append(out.Warnings, "Could not read Claude Code's global sandbox access settings: "+err.Error())
		default:
			var settings struct {
				Sandbox struct {
					Network struct {
						AllowedDomains      []string `json:"allowedDomains"`
						AllowUnixSockets    []string `json:"allowUnixSockets"`
						AllowAllUnixSockets bool     `json:"allowAllUnixSockets"`
					} `json:"network"`
				} `json:"sandbox"`
			}
			if err := json.Unmarshal(data, &settings); err != nil {
				out.Warnings = append(out.Warnings, "Could not parse Claude Code's global sandbox access settings: settings.json is not valid JSON.")
			} else {
				source := displaySandboxGlobalPath(home, sandboxGlobalPathIdentity(home, path))
				for _, domain := range settings.Sandbox.Network.AllowedDomains {
					domain = strings.TrimSpace(domain)
					if domain == "" {
						continue
					}
					includeSubdomains := strings.HasPrefix(domain, "*.")
					domain = strings.TrimPrefix(domain, "*.")
					out.Network = append(out.Network, sandboxGlobalAccessRuleJSON{
						Mode:  "list",
						Entry: sandboxpolicy.NetworkAllowEntry{Domain: domain, IncludeSubdomains: includeSubdomains},
						Origin: sandboxGlobalAccessRuleOriginJSON{
							Harness: "claude", Source: source, Setting: "sandbox.network.allowedDomains",
							Note: "Inherited by Claude Code when its built-in sandbox is enabled.",
						},
					})
				}
				if settings.Sandbox.Network.AllowAllUnixSockets {
					out.UnixSockets = append(out.UnixSockets, sandboxGlobalAccessRuleJSON{
						Mode: "open",
						Origin: sandboxGlobalAccessRuleOriginJSON{
							Harness: "claude", Source: source, Setting: "sandbox.network.allowAllUnixSockets",
							Note: "Claude Code permits ambient Unix sockets globally.",
						},
					})
				}
				for _, socketPath := range settings.Sandbox.Network.AllowUnixSockets {
					socketPath = strings.TrimSpace(socketPath)
					if socketPath == "" {
						continue
					}
					out.UnixSockets = append(out.UnixSockets, sandboxGlobalAccessRuleJSON{
						Mode:  "list",
						Entry: sandboxpolicy.SocketAllowEntry{Path: socketPath},
						Origin: sandboxGlobalAccessRuleOriginJSON{
							Harness: "claude", Source: source, Setting: "sandbox.network.allowUnixSockets",
							Note: "Inherited by Claude Code when its built-in sandbox is enabled.",
						},
					})
				}
			}
		}
	}
	for _, socketPath := range sandboxpolicy.AgentdSocketFloor() {
		out.UnixSockets = append(out.UnixSockets, sandboxGlobalAccessRuleJSON{
			Mode:  "list",
			Entry: sandboxpolicy.SocketAllowEntry{Path: socketPath},
			Origin: sandboxGlobalAccessRuleOriginJSON{
				Harness: "codex", Source: "generated tclaude-agent-<launch-id>.config.toml",
				Setting: "permissions.tclaude-agent-<launch-id>.network.unix_sockets",
				Note:    "Generated from tclaude's canonical managed Codex baseline; the same agentd floor is non-removable for every profile.",
			},
		})
	}
	return out
}

func sandboxNetworkTemplates() []sandboxAccessTemplateJSON {
	return sandboxNetworkPacks()
}

func sandboxNetworkPacks() []sandboxAccessTemplateJSON {
	packs := sandboxpolicy.NetworkPackCatalog()
	out := make([]sandboxAccessTemplateJSON, 0, len(packs))
	for _, pack := range packs {
		out = append(out, sandboxAccessTemplateJSON{
			ID: pack.ID, Label: pack.Label, Group: pack.Group, Mode: "list",
			Entries: pack.Entries, Note: pack.Note, Warning: pack.Warning,
		})
	}
	return out
}

func sandboxSocketTemplates() []sandboxAccessTemplateJSON {
	templates := []sandboxAccessTemplateJSON{{
		ID: "sockets-agentd-only", Label: "tclaude agentd only", Mode: "closed",
		Entries: []sandboxpolicy.SocketAllowEntry{},
		Note:    "The agentd socket floor is injected outside editable policy and remains reachable in every mode.",
	}}
	if path := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK")); filepath.IsAbs(path) {
		templates = append(templates, sandboxAccessTemplateJSON{
			ID: "sockets-ssh-agent", Label: "Current SSH agent", Mode: "list",
			Entries: []sandboxpolicy.SocketAllowEntry{{Path: path}},
			Note:    "Captured from this daemon's SSH_AUTH_SOCK environment value; verify it remains valid for future launches.",
			Warning: "SSH agent socket paths often rotate between logins.",
		})
	} else {
		templates = append(templates, sandboxAccessTemplateJSON{
			ID: "sockets-ssh-agent", Label: "Current SSH agent", Mode: "list",
			Entries: []sandboxpolicy.SocketAllowEntry{},
			Note:    "SSH_AUTH_SOCK is not an absolute path in the daemon environment, so no socket entry was guessed.",
			Warning: "Set or select the current absolute SSH_AUTH_SOCK path before using this preset.",
		})
	}
	return templates
}

// sandboxGlobalFilesystemRules reads the filesystem portions of the harness
// baselines that compose beneath a named sandbox profile:
//
//   - tclaude's generated Claude host-control deny;
//   - Claude Code's user settings.json sandbox block; and
//   - the canonical baseline rendered into every managed Codex launch profile.
//
// Gemini's tools.sandbox selects a fixed/container posture, not granular path
// rules. Copilot's native policy only confines shell commands, and OpenCode's
// config permissions are soft tool controls rather than an OS filesystem
// baseline. These harnesses therefore contribute no global OS rule layer;
// their tclaude-layer rules are supplied by the selected profile instead.
// A missing config is an empty layer, not an error. A malformed config is
// reported as an inline warning while the other harness remains useful. This
// feed is explanatory only and must never make the editor unable to save its
// own independent profile payload.
func sandboxGlobalFilesystemRules(home string) sandboxGlobalFilesystemRulesJSON {
	home, err := sandboxpolicy.CanonicalCommonRuleHome(home)
	if err != nil {
		return sandboxGlobalFilesystemRulesJSON{Warnings: []string{"Could not resolve the home directory used by global sandbox config."}}
	}

	candidates := make([]sandboxGlobalFilesystemRuleCandidate, 0)
	warnings := make([]string, 0)
	claudeManagedRules, claudeManagedWarning := readClaudeManagedFilesystemRules()
	candidates = append(candidates, claudeManagedRules...)
	if claudeManagedWarning != "" {
		warnings = append(warnings, claudeManagedWarning)
	}
	claudeRules, claudeWarning := readClaudeGlobalFilesystemRules(home)
	candidates = append(candidates, claudeRules...)
	if claudeWarning != "" {
		warnings = append(warnings, claudeWarning)
	}
	codexRules, codexWarning := readCodexGlobalFilesystemRules()
	candidates = append(candidates, codexRules...)
	if codexWarning != "" {
		warnings = append(warnings, codexWarning)
	}

	return sandboxGlobalFilesystemRulesJSON{
		HarnessNotes: sandboxGlobalHarnessNotes(),
		Filesystem:   mergeSandboxGlobalFilesystemRules(home, candidates),
		Warnings:     warnings,
	}
}

func readClaudeManagedFilesystemRules() ([]sandboxGlobalFilesystemRuleCandidate, string) {
	tmuxSocketPath, err := harness.ClaudeTmuxSocketDenyPath()
	if err != nil {
		return nil, "Could not render the managed Claude host-control baseline: " + err.Error()
	}
	return []sandboxGlobalFilesystemRuleCandidate{{
		path: tmuxSocketPath, access: "deny",
		origin: sandboxGlobalFilesystemRuleOriginJSON{
			Harness: "claude", Source: "generated claude --settings launch override",
			Setting: "sandbox.filesystem.denyRead + denyWrite",
			Note: "Canonical host-control baseline added to every tclaude-managed Claude launch unless sandbox mode is off; " +
				"Linux masks only this socket when Claude's inherited sandbox is enabled. Claude's built-in macOS config has no exact connect deny; allowAllUnixSockets false activates the broader allowUnixSockets allowlist.",
		},
	}}, ""
}

func readClaudeGlobalFilesystemRules(home string) ([]sandboxGlobalFilesystemRuleCandidate, string) {
	path := session.ClaudeSettingsPath()
	if path == "" {
		return nil, "Could not locate Claude Code's global settings.json."
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, ""
	}
	if err != nil {
		return nil, "Could not read Claude Code's global sandbox settings: " + err.Error()
	}
	var settings struct {
		Sandbox struct {
			Enabled    *bool `json:"enabled"`
			Filesystem struct {
				AllowRead  []string `json:"allowRead"`
				AllowWrite []string `json:"allowWrite"`
				DenyRead   []string `json:"denyRead"`
				DenyWrite  []string `json:"denyWrite"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		// Parser diagnostics can include source excerpts. The settings file may
		// carry credentials outside the sandbox block, so never return the raw
		// diagnostic through an agent-readable endpoint.
		return nil, "Could not parse Claude Code's global sandbox settings: settings.json is not valid JSON."
	}

	note := "Applies when the Claude Code sandbox is enabled."
	if settings.Sandbox.Enabled != nil {
		if *settings.Sandbox.Enabled {
			note = "Claude Code's global sandbox is enabled."
		} else {
			note = "Configured globally, but inactive unless the launch forces the Claude Code sandbox on."
		}
	}
	source := displaySandboxGlobalPath(home, sandboxGlobalPathIdentity(home, path))
	filesystem := settings.Sandbox.Filesystem
	candidates := make([]sandboxGlobalFilesystemRuleCandidate, 0,
		len(filesystem.AllowRead)+len(filesystem.AllowWrite)+len(filesystem.DenyRead)+len(filesystem.DenyWrite))
	appendRules := func(paths []string, access, setting string) {
		for _, rulePath := range paths {
			if strings.TrimSpace(rulePath) == "" {
				continue
			}
			candidates = append(candidates, sandboxGlobalFilesystemRuleCandidate{
				path: rulePath, access: access,
				origin: sandboxGlobalFilesystemRuleOriginJSON{
					Harness: "claude", Source: source, Setting: setting, Note: note,
				},
			})
		}
	}
	appendRules(filesystem.AllowRead, "read", "sandbox.filesystem.allowRead")
	appendRules(filesystem.AllowWrite, "write", "sandbox.filesystem.allowWrite")

	// A paired denyRead + denyWrite is the same read/write denial represented by
	// one named-profile `deny` row and one Codex `none` entry. Collapse only the
	// exact pair; one-sided Claude rules remain explicit below.
	denyRead := sandboxGlobalPathSet(home, filesystem.DenyRead)
	denyWrite := sandboxGlobalPathSet(home, filesystem.DenyWrite)
	for identity, rulePath := range denyRead {
		if _, ok := denyWrite[identity]; !ok {
			appendRules([]string{rulePath}, "deny-read", "sandbox.filesystem.denyRead")
			continue
		}
		appendRules([]string{rulePath}, "deny", "sandbox.filesystem.denyRead + denyWrite")
		delete(denyWrite, identity)
	}
	for _, rulePath := range denyWrite {
		appendRules([]string{rulePath}, "deny-write", "sandbox.filesystem.denyWrite")
	}
	return candidates, ""
}

func readCodexGlobalFilesystemRules() ([]sandboxGlobalFilesystemRuleCandidate, string) {
	rules, err := harness.CodexManagedBaselineFilesystemRules()
	if err != nil {
		return nil, "Could not render the managed Codex sandbox baseline: " + err.Error()
	}
	candidates := make([]sandboxGlobalFilesystemRuleCandidate, 0, len(rules))
	for _, rule := range rules {
		if strings.TrimSpace(rule.Path) == "" {
			continue
		}
		access := ""
		switch strings.TrimSpace(rule.Access) {
		case "read":
			access = "read"
		case "write":
			access = "write"
		case "none":
			access = "deny"
		default:
			continue
		}
		candidates = append(candidates, sandboxGlobalFilesystemRuleCandidate{
			path: rule.Path, access: access,
			origin: sandboxGlobalFilesystemRuleOriginJSON{
				Harness: "codex", Source: "generated tclaude-agent-<launch-id>.config.toml",
				Setting: "permissions.tclaude-agent-<launch-id>.filesystem",
				Note:    "Generated from tclaude's canonical managed baseline for each Codex launch.",
			},
		})
	}
	return candidates, ""
}

func sandboxGlobalPathSet(home string, paths []string) map[string]string {
	out := make(map[string]string, len(paths))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		out[sandboxGlobalPathIdentity(home, path)] = path
	}
	return out
}

func mergeSandboxGlobalFilesystemRules(home string, candidates []sandboxGlobalFilesystemRuleCandidate) []sandboxGlobalFilesystemRuleJSON {
	byKey := make(map[string]*sandboxGlobalFilesystemRuleJSON, len(candidates))
	for _, candidate := range candidates {
		identity := sandboxGlobalPathIdentity(home, candidate.path)
		accessKey := candidate.access
		if accessKey == "read" || accessKey == "write" {
			// Write access includes read access. Use one effective allow row for
			// the path while retaining every read/write origin for provenance.
			accessKey = "allow"
		}
		key := identity + "\x00" + accessKey
		rule := byKey[key]
		if rule == nil {
			rule = &sandboxGlobalFilesystemRuleJSON{
				Path: displaySandboxGlobalPath(home, identity), Access: candidate.access,
			}
			byKey[key] = rule
		} else if candidate.access == "write" {
			rule.Access = "write"
		}
		candidateOrigin := candidate.origin
		candidateOrigin.Access = candidate.access
		duplicate := false
		for _, existingOrigin := range rule.Origins {
			if existingOrigin == candidateOrigin {
				duplicate = true
				break
			}
		}
		if !duplicate {
			rule.Origins = append(rule.Origins, candidateOrigin)
		}
	}

	out := make([]sandboxGlobalFilesystemRuleJSON, 0, len(byKey))
	for _, rule := range byKey {
		harnessSet := map[string]bool{}
		for _, origin := range rule.Origins {
			harnessSet[origin.Harness] = true
		}
		for _, name := range harness.Names() {
			if harnessSet[name] {
				rule.Harnesses = append(rule.Harnesses, name)
			}
		}
		sort.Slice(rule.Origins, func(i, j int) bool {
			if rule.Origins[i].Harness != rule.Origins[j].Harness {
				return rule.Origins[i].Harness < rule.Origins[j].Harness
			}
			if rule.Origins[i].Setting != rule.Origins[j].Setting {
				return rule.Origins[i].Setting < rule.Origins[j].Setting
			}
			return rule.Origins[i].Access < rule.Origins[j].Access
		})
		out = append(out, *rule)
	}
	accessOrder := map[string]int{"deny": 0, "deny-read": 1, "deny-write": 2, "read": 3, "write": 4}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return accessOrder[out[i].Access] < accessOrder[out[j].Access]
	})
	return out
}

func sandboxGlobalPathIdentity(home, path string) string {
	path = strings.TrimSpace(path)
	if path == "~" {
		path = home
	} else if strings.HasPrefix(path, "~/") {
		path = filepath.Join(home, path[2:])
	} else if filepath.IsAbs(path) {
		// os.UserHomeDir may retain a symlink spelling while the catalog home is
		// canonical. Rewrite that lexical prefix before comparing it with Claude
		// `~/…` rules so both harnesses get one row and one provenance badge.
		if rawHome, err := os.UserHomeDir(); err == nil {
			rawHome = filepath.Clean(rawHome)
			if rel, relErr := filepath.Rel(rawHome, filepath.Clean(path)); relErr == nil &&
				(rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
				path = filepath.Join(home, rel)
			}
		}
	}
	path = filepath.Clean(path)
	if filepath.IsAbs(path) {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = filepath.Clean(resolved)
		}
	}
	return path
}

func displaySandboxGlobalPath(home, path string) string {
	path = filepath.Clean(path)
	home = filepath.Clean(home)
	if path == home {
		return "~"
	}
	if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "~/" + filepath.ToSlash(rel)
	}
	return path
}
