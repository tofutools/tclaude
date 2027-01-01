package harness

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type openCode2Asker struct{}

func (openCode2Asker) PreMintsConvID() bool     { return true }
func (openCode2Asker) NoisyCaptureStderr() bool { return true }

func (openCode2Asker) BuildAskArgv(spec AskSpec) []string {
	id := spec.SessionID
	if spec.ResumeID != "" {
		id = spec.ResumeID
	}
	// Do not turn a missing ID into a new conversation or append a séance
	// to an existing one. V2 has no verified ephemeral replay contract.
	if !IsPrefixedLaunchID(id) || spec.Ephemeral || spec.LaunchPosture != nil || !spec.Print {
		return nil
	}
	return []string{OpenCode2Name, "run", "--standalone", "--session", id, "--agent", "plan", "--", spec.Prompt}
}

// DirectAskLaunch keeps ask on the same standalone store as the pane.
// Check the resolved executable before giving it the prompt or opening state.
func (openCode2Asker) DirectAskLaunch(spec AskSpec) (string, []string, error) {
	if !spec.Print {
		return "", nil, fmt.Errorf("OpenCode 2 ask supports print mode only, use session new for its interactive pane")
	}
	binary, env, err := openCode2DirectCLI()
	if err != nil {
		return "", nil, err
	}
	if spec.ResumeID != "" {
		ok, err := (openCode2ConvStore{}).Exists(spec.ResumeID, "")
		if err != nil {
			return "", nil, err
		}
		if !ok {
			return "", nil, fmt.Errorf("OpenCode 2 ask cannot resume missing history")
		}
	}
	return binary, env, nil
}

func openCode2DirectCLI() (string, []string, error) {
	binary, err := exec.LookPath(OpenCode2Name)
	if err != nil {
		return "", nil, err
	}
	binary, err = filepath.Abs(binary)
	if err != nil {
		return "", nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", nil, fmt.Errorf("OpenCode 2 requires an absolute HOME")
	}
	var env []string
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		switch key {
		case "OPENCODE_DB", "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT", "OPENCODE_CONFIG_DIR", "XDG_DATA_HOME", "XDG_STATE_HOME":
			continue
		}
		env = append(env, pair)
	}
	// Plan alone still permits shell writes. Override Plan itself because
	// project agent permissions can override a top-level denial.
	env = append(env, `OPENCODE_CONFIG_CONTENT={"agent":{"plan":{"permission":{"*":"deny","read":"allow","glob":"allow","grep":"allow"}}}}`,
		"OPENCODE_CONFIG_DIR="+filepath.Join(home, ".config/tclaude-opencode2/opencode"), "XDG_DATA_HOME="+filepath.Join(home, ".local/share/tclaude-opencode2"), "XDG_STATE_HOME="+filepath.Join(home, ".local/state/tclaude-opencode2"))
	if err := checkOpenCode2VersionEnv(binary, env); err != nil {
		return "", nil, err
	}
	return binary, env, nil
}
