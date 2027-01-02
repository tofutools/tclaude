package harness

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

// OpenCode2Name has its own PATH entry. Upstream calls both binaries opencode.
const OpenCode2Name = "opencode2"

func init() {
	Register(&Harness{
		Name:                          OpenCode2Name,
		ManualPaneOnly:                true,
		Sandbox:                       openCode2Sandbox{},
		TclaudeLayerMode:              OpenCode2SandboxOff,
		NoticeReady:                   openCode2NoticeReady,
		Backup:                        openCode2Backup,
		DisplayName:                   "OpenCode 2",
		Spawn:                         openCode2Spawner{},
		Ask:                           openCode2Asker{},
		Convs:                         openCode2ConvStore{},
		History:                       openCode2History{},
		Models:                        openCode2Models{},
		CheckVersion:                  checkOpenCode2Version,
		FreshPromptOnly:               true,
		PinCheckedExecutable:          true,
		LaunchEnrollment:              true,
		PresetSessionID:               PresetSessionIDPrefixed,
		MintFreshSessionID:            true,
		BuiltinOSSandboxAbsenceReason: "OpenCode 2 has no built-in OS sandbox",
	})
}

var openCode2Version = regexp.MustCompile(`^(?:opencode )?v?2\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$`)

func checkOpenCode2Version(binary string) error {
	return checkOpenCode2VersionEnv(binary, nil)
}

func checkOpenCode2VersionEnv(binary string, env []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("check OpenCode 2 version at %s: %w", binary, err)
	}
	if !openCode2Version.MatchString(strings.TrimSpace(string(out))) {
		return fmt.Errorf("expected OpenCode 2 at %s, got %q; install the v2 binary as opencode2 and keep opencode for v1", binary, firstLine(string(out)))
	}
	return nil
}

type openCode2Spawner struct{}

func (openCode2Spawner) Binary() string { return OpenCode2Name }

// Standalone runs a private server for the lifetime of the pane. V2's default
// service, store and configuration must never open the user's V1 database.
func (s openCode2Spawner) BuildCommand(spec SpawnSpec) string {
	binary := spec.ExecutablePath
	if binary == "" {
		binary = s.Binary()
	}
	rawBinary := binary
	binary = clcommon.ShellQuoteArg(binary)
	// OPENCODE_DB alone still imports legacy credentials from the data root.
	// Keep data and state separate, but leave XDG_CONFIG_HOME and XDG_CACHE_HOME
	// alone so tools such as git, gh and Go retain their configuration and caches.
	prefix := spec.EnvExports + spec.PreLaunchScript +
		`unset OPENCODE_DB OPENCODE_CONFIG OPENCODE_CONFIG_CONTENT; ` +
		`export OPENCODE_CONFIG_DIR="$HOME/.config/tclaude-opencode2/opencode" ` +
		`XDG_DATA_HOME="$HOME/.local/share/tclaude-opencode2" XDG_STATE_HOME="$HOME/.local/state/tclaude-opencode2"; `
	id := spec.SessionID
	if spec.OpenCode2PrivatePort != 0 {
		if spec.ResumeID != "" {
			id = spec.ResumeID
		}
		args := []string{"--session", id}
		if spec.InitialPrompt != "" {
			args = append(args, "--prompt="+spec.InitialPrompt)
		}
		return prefix + OpenCode2PrivateCommand(rawBinary, spec.OpenCode2PrivatePort, spec.ResumeID, args...)
	}
	if spec.ResumeID != "" {
		id = spec.ResumeID
		// --session is create-or-open. Refuse missing history before invoking the TUI.
		prefix += binary + " session export --standalone " + clcommon.ShellQuoteArg(id) + " >/dev/null && "
	}
	cmd := prefix + binary + " --standalone --session " + clcommon.ShellQuoteArg(id)
	if spec.InitialPrompt != "" {
		cmd += " " + clcommon.ShellQuoteArg("--prompt="+spec.InitialPrompt)
	}
	return cmd
}

// The interactive v2 root command accepts neither --model nor --effort.
type openCode2Models struct{}

func (openCode2Models) Models() []string       { return nil }
func (openCode2Models) EffortLevels() []string { return nil }
func (openCode2Models) ValidateModel(v string) (string, error) {
	if strings.TrimSpace(v) != "" {
		return "", fmt.Errorf("select the model inside OpenCode 2")
	}
	return "", nil
}
func (openCode2Models) ValidateEffort(v string) (string, error) {
	if strings.TrimSpace(v) != "" {
		return "", fmt.Errorf("select the model variant inside OpenCode 2")
	}
	return "", nil
}
