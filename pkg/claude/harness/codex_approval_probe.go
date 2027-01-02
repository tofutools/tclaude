package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/common/executil"
)

// CheckPaneApproval checks the installed parser only after profile and resume
// resolution. The catalog must still accept settings saved for another version.
func (codexApproval) CheckPaneApproval(spec SpawnSpec) error {
	policy := spec.ApprovalPolicy
	if policy != ApprovalUntrusted && policy != ApprovalOnFailure {
		return nil
	}
	binary := spec.ExecutablePath
	if binary == "" {
		// A profile can select a different executable inside the pane.
		// Never run profile scripts or search a profile's PATH on the host.
		if _, custom := spec.ShellEnvironment["PATH"]; custom || spec.PreLaunchScript != "" {
			return nil
		}
		var err error
		binary, err = exec.LookPath("codex")
		if err != nil {
			return nil
		}
	}
	if !filepath.IsAbs(binary) {
		return nil
	}
	home, err := os.MkdirTemp("", "tclaude-codex-approval-")
	if err != nil {
		return nil
	}
	defer func() { _ = os.RemoveAll(home) }()
	args := []string{"--ask-for-approval", policy, "--help"}
	if spec.ResumeID != "" {
		args = append([]string{"resume"}, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := executil.CommandContextWithGrace(ctx, 250*time.Millisecond, binary, args...)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=" + os.Getenv("PATH"), "NO_COLOR=1"}
	cmd.WaitDelay = 250 * time.Millisecond
	// A missing executable, wrapper error or unfamiliar diagnostic is
	// inconclusive. Keep the requested flag and let the real launch decide.
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() != 2 {
		return nil
	}
	want := "error: invalid value '" + policy + "' for '--ask-for-approval <APPROVAL_POLICY>'"
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if strings.TrimSpace(line) == want {
			return fmt.Errorf("installed Codex rejects --ask-for-approval %s. Check codex --help and explicitly choose a supported policy or use a compatible Codex version. Saved settings are unchanged", policy)
		}
	}
	return nil
}
