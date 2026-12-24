package harness

import (
	"os"
	"path/filepath"
	"strings"
)

// BackupStore is one directory a harness keeps conversations and settings in,
// as a fleet backup (pkg/claude/fleetbackup) needs to know it.
type BackupStore struct {
	// Dir is where this process finds the directory, absolute.
	Dir string
	// Default is where the harness keeps it on a machine that sets none of
	// its environment overrides, relative to the home folder. A backup of a
	// directory outside the home folder is restored there.
	Default string
	// Include lists what to back up, relative to Dir. Empty means everything
	// but Exclude.
	Include []string
	// Exclude lists what to leave out, relative to Dir: caches and logs.
	// Logins are left out by name, see BackupContract.LoginFiles.
	Exclude []string
	// Databases are glob patterns, relative to Dir, of live SQLite files that
	// Include does not name. SQLite files under an included directory are
	// found without being listed.
	Databases []string
}

// BackupContract is what a harness contributes to a fleet backup.
type BackupContract struct {
	// Stores resolves the directories for this process's environment. A
	// directory that cannot be resolved is left out of the answer.
	Stores func() []BackupStore
	// LoginFiles are the base names of files that hold the harness's logins.
	// No file with such a name is backed up from a harness's directories or
	// from the per-agent copies tclaude makes of them.
	LoginFiles []string
}

func backupHome() string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	return home
}

// backupStoreAt is a store at dir, or none when dir did not resolve.
func backupStoreAt(dir string, store BackupStore) []BackupStore {
	if !filepath.IsAbs(dir) {
		return nil
	}
	store.Dir = filepath.Clean(dir)
	return []BackupStore{store}
}

// claudeBackup names what to keep: most of ~/.claude is caches, and
// ~/.claude.json, which holds the login's account, stays behind with it.
var claudeBackup = &BackupContract{
	LoginFiles: []string{".credentials.json"},
	Stores: func() []BackupStore {
		store := BackupStore{Default: ".claude", Include: []string{
			"projects", "file-history", "todos", "tasks", "plans", "history.jsonl",
			"settings.json", "settings.local.json", "keybindings.json", "CLAUDE.md",
			"skills", "agents", "commands", "hooks", "rules", "output-styles", "workflows",
		}}
		home := backupHome()
		if home == "" {
			return nil
		}
		def := filepath.Join(home, ".claude")
		// tclaude itself always reads conversations from ~/.claude, so a
		// configured directory is in addition to it.
		stores := backupStoreAt(def, store)
		if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" && filepath.Clean(dir) != def {
			stores = append(stores, backupStoreAt(dir, store)...)
		}
		return stores
	},
}

// codexBackup leaves logs_*.sqlite and thread_history_*.sqlite out. The
// rollouts under sessions/ are the conversations tclaude reads and resumes;
// the thread history grows to gigabytes.
var codexBackup = &BackupContract{
	LoginFiles: []string{"auth.json"},
	Stores: func() []BackupStore {
		store := BackupStore{Default: ".codex", Include: []string{
			"sessions", "archived_sessions", "session_index.jsonl", "history.jsonl",
			"config.toml", "AGENTS.md", "hooks.json", "hooks", "rules", "skills", "prompts",
		}, Databases: []string{"state_*.sqlite", "goals_*.sqlite", "memories_*.sqlite"}}
		home := backupHome()
		if home == "" {
			return nil
		}
		def := filepath.Join(home, ".codex")
		stores := backupStoreAt(def, store)
		if dir, err := codexConfigDir(); err == nil && filepath.Clean(dir) != def {
			stores = append(stores, backupStoreAt(dir, store)...)
		}
		return stores
	},
}

// copilotBackup treats config.json as a login: Copilot writes its token there
// when the machine has no keychain.
var copilotBackup = &BackupContract{
	LoginFiles: []string{"mcp-oauth-tokens.json"},
	Stores: func() []BackupStore {
		return backupStoreAt(copilotHome(), BackupStore{Default: ".copilot",
			Exclude: []string{"config.json", "logs", "pkg", "ide", "servers", "installed-plugins"}})
	},
}

var geminiBackup = &BackupContract{
	LoginFiles: []string{
		"oauth_creds.json", "google_accounts.json", "gemini-credentials.json",
		"mcp-oauth-tokens.json", "mcp-oauth-tokens-v2.json",
	},
	Stores: func() []BackupStore {
		// .env holds the API key.
		stores := backupStoreAt(geminiDir(), BackupStore{Default: ".gemini", Exclude: []string{".env"}})
		return append(stores, backupStoreAt(geminiSeatbeltRuntimeDir(),
			BackupStore{Default: ".cache/.gemini", Include: []string{"tmp", "projects.json"}})...)
	},
}

var openCodeBackup = &BackupContract{
	LoginFiles: []string{"auth.json", "mcp-auth.json"},
	Stores: func() []BackupStore {
		home := backupHome()
		if home == "" {
			return nil
		}
		xdg := func(env, fallback string) string {
			if dir := os.Getenv(env); filepath.IsAbs(dir) {
				return dir
			}
			return filepath.Join(home, fallback)
		}
		data := xdg("XDG_DATA_HOME", ".local/share")
		stores := backupStoreAt(filepath.Join(data, "opencode"),
			BackupStore{Default: ".local/share/opencode", Exclude: []string{"log", "bin"}})
		// The private state tclaude gives each sandboxed OpenCode agent,
		// conversations included.
		stores = append(stores, backupStoreAt(filepath.Join(data, "tclaude", "opencode-agents"),
			BackupStore{Default: ".local/share/tclaude/opencode-agents"})...)
		return append(stores, backupStoreAt(filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "opencode"),
			BackupStore{Default: ".config/opencode", Exclude: []string{"node_modules"}})...)
	},
}

var piBackup = &BackupContract{
	LoginFiles: []string{"auth.json", "mcp-auth.json", "oauth.json"},
	Stores: func() []BackupStore {
		stores := backupStoreAt(PiAgentDir(), BackupStore{Default: ".pi/agent",
			Exclude: []string{"bin", "node_modules", "npm", "tmp"}})
		dir, configured, err := piConfiguredSessionsDir(nil, "")
		if err == nil && configured {
			stores = append(stores, backupStoreAt(dir, BackupStore{Default: ".pi/agent/sessions"})...)
		}
		return stores
	},
}
