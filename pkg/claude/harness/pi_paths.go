package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// pi's on-disk layout, observed at PiMinimumVersion:
//
//	<agent dir>   = $PI_CODING_AGENT_DIR, else ~/.pi/agent
//	<sessions>    = $PI_CODING_AGENT_SESSION_DIR, else settings.json
//	                "sessionDir" (relative to the working directory), else
//	                <agent dir>/sessions
//	session file  = <sessions>/--<cwd with separators as ->--/<ISO time>_<id>.jsonl
//
// A `--session-dir` flag outranks all of them, but tclaude never passes one.
const (
	PiAgentDirEnvVar   = "PI_CODING_AGENT_DIR"
	PiSessionDirEnvVar = "PI_CODING_AGENT_SESSION_DIR"
)

// piAgentDir resolves the agent directory for a launch environment. getenv nil
// means the ambient environment.
func piAgentDir(getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if dir := strings.TrimSpace(getenv(PiAgentDirEnvVar)); dir != "" {
		return expandPiHome(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pi", "agent"), nil
}

// PiAgentDir is pi's agent directory for the ambient environment: its
// settings, credentials and sessions. "" when no home resolves.
func PiAgentDir() string {
	dir, err := piAgentDir(nil)
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	return dir
}

// PiSessionsDir is where pi stores sessions for a process started in cwd,
// under the ambient environment.
func PiSessionsDir(cwd string) (string, error) {
	return piSessionsDir(nil, cwd)
}

// piSessionsDir resolves where pi stores sessions for a process started in cwd.
func piSessionsDir(getenv func(string) string, cwd string) (string, error) {
	dir, _, err := piConfiguredSessionsDir(getenv, cwd)
	return dir, err
}

// piConfiguredSessionsDir is piSessionsDir, also reporting whether the
// directory was configured (environment or settings) rather than the agent
// directory's default.
func piConfiguredSessionsDir(getenv func(string) string, cwd string) (string, bool, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if dir := strings.TrimSpace(getenv(PiSessionDirEnvVar)); dir != "" {
		dir, err := piResolveDir(dir, cwd)
		return dir, true, err
	}
	agentDir, err := piAgentDir(getenv)
	if err != nil {
		return "", false, err
	}
	if raw, err := os.ReadFile(filepath.Join(agentDir, "settings.json")); err == nil {
		var settings struct {
			SessionDir string `json:"sessionDir"`
		}
		if json.Unmarshal(raw, &settings) == nil && strings.TrimSpace(settings.SessionDir) != "" {
			dir, err := piResolveDir(settings.SessionDir, cwd)
			return dir, true, err
		}
	}
	return filepath.Join(agentDir, "sessions"), false, nil
}

// piNewSessionDir is the directory pi starts a new session in for a process
// in cwd: a configured session directory as is, otherwise the default store's
// per-cwd subdirectory (session-manager getDefaultSessionDir).
func piNewSessionDir(getenv func(string) string, cwd string) (string, error) {
	dir, configured, err := piConfiguredSessionsDir(getenv, cwd)
	if err != nil || configured {
		return dir, err
	}
	return filepath.Join(dir, PiSessionDirName(cwd)), nil
}

// PiSessionDirName is the default store's subdirectory for a working
// directory: the path without its leading separator, with every separator
// and colon turned into a dash, between double dashes.
func PiSessionDirName(cwd string) string {
	trimmed := filepath.Clean(cwd)
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		trimmed = trimmed[1:]
	}
	return "--" + strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(trimmed) + "--"
}

// piSessionFileName is the name pi gives a session file: its creation time
// with ':' and '.' as dashes, then the id.
func piSessionFileName(created time.Time, id string) string {
	return strings.NewReplacer(":", "-", ".", "-").Replace(rfc3339ms(created)) + "_" + id + ".jsonl"
}

func piResolveDir(dir, cwd string) (string, error) {
	dir, err := expandPiHome(strings.TrimSpace(dir))
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) && cwd != "" {
		dir = filepath.Join(cwd, dir)
	}
	return filepath.Clean(dir), nil
}

func expandPiHome(dir string) (string, error) {
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, strings.TrimPrefix(dir, "~")), nil
	}
	return dir, nil
}

// piFindSessionFile returns the absolute path of the session file for id, or
// "" when none is found. pi names files <timestamp>_<id>.jsonl, in a per-cwd
// subdirectory by default and flat under a custom session dir; both are
// searched. An id carrying glob or path syntax never matches.
func piFindSessionFile(sessionsDir, id string) string {
	if !filepath.IsLocal(id) || sessionsDir == "" || strings.ContainsAny(id, `*?[]\/`) {
		return ""
	}
	var matches []string
	for _, pattern := range []string{
		filepath.Join(sessionsDir, "*", "*_"+id+".jsonl"),
		filepath.Join(sessionsDir, "*_"+id+".jsonl"),
	} {
		found, _ := filepath.Glob(pattern)
		matches = append(matches, found...)
	}
	if len(matches) == 0 {
		return ""
	}
	// A session id is unique within a store; should a copy ever exist twice,
	// prefer a stable choice over directory order.
	sort.Strings(matches)
	return matches[0]
}

// piConfiguredModelWindow is the context window models.json in pi's agent
// directory declares for a `provider/model`: a custom provider's own limit,
// which is what pi measures that model against. 0 when it declares none.
func piConfiguredModelWindow(getenv func(string) string, model string) int64 {
	provider, id, ok := strings.Cut(model, "/")
	if !ok || provider == "" || id == "" {
		return 0
	}
	agentDir, err := piAgentDir(getenv)
	if err != nil {
		return 0
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "models.json"))
	if err != nil {
		return 0
	}
	var config struct {
		Providers map[string]struct {
			Models []struct {
				ID            string `json:"id"`
				ContextWindow int64  `json:"contextWindow"`
			} `json:"models"`
		} `json:"providers"`
	}
	if json.Unmarshal(raw, &config) != nil {
		return 0
	}
	for _, m := range config.Providers[provider].Models {
		if m.ID == id && m.ContextWindow > 0 && m.ContextWindow <= 10_000_000 {
			return m.ContextWindow
		}
	}
	return 0
}
