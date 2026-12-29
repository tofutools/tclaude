package agent

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/skillroots"
	utilityskills "github.com/tofutools/tclaude/skills"
)

// skillsFS holds the canonical skill files shipped with the binary. The CLI
// `tclaude setup --install-agent-skills` materialises them into each supported
// agent harness's user skill directory on demand, since `go install` strips the
// source tree and we can't symlink something that's no longer on disk.
//
//go:embed skills/agent-drawing-board/SKILL.md
//go:embed skills/agent-coord/SKILL.md skills/agent-rename/SKILL.md skills/agent-task/SKILL.md skills/agent-page/SKILL.md skills/present-pr-to-operator/SKILL.md skills/agent-lifecycle/SKILL.md skills/reincarnate/SKILL.md skills/agent-schedule/SKILL.md skills/agent-remote-control/SKILL.md skills/agent-dir/SKILL.md skills/agent-circles/SKILL.md skills/human-notify/SKILL.md skills/human-clipboard/SKILL.md skills/proxy-git/SKILL.md skills/proxy-linear/SKILL.md skills/proxy-awb/SKILL.md skills/proxy-http/SKILL.md skills/process-templates skills/tclaude-setup/SKILL.md skills/tclaude-fleet/SKILL.md
//go:embed skills/process-runs/SKILL.md
//go:embed skills/taskboard/SKILL.md
//go:embed skills/agent-chat/SKILL.md
var skillsFS embed.FS

// bundledSkills is the registry of generally useful skills shipped with
// tclaude. These are installed by `tclaude setup --install-agent-skills`.
var bundledSkills = []string{
	"agent-coord",
	"agent-rename",
	"agent-task",
	"agent-page",
	"agent-drawing-board",
	"present-pr-to-operator",
	"agent-lifecycle",
	"reincarnate",
	"agent-schedule",
	"agent-remote-control",
	"agent-dir",
	"agent-circles",
	"human-notify",
	"human-clipboard",
	"process-templates",
	"process-runs",
	"taskboard",
	"tclaude-setup",
	"tclaude-fleet",
}

// chatSkills are of no use with the chat switched off (features.chat: false), so
// --install-agent-skills leaves them out then. --install-chat-skills always adds them.
var chatSkills = []string{"agent-chat"}

// bundledProxySkills are useful only when the operator has configured the
// corresponding credential proxy. Keep them out of the default agent-skill
// set so installing the ordinary coordination tools does not advertise
// unavailable proxy capabilities to every agent.
var bundledProxySkillSpecs = []struct {
	name    string
	enabled func(ProxySkills) bool
}{
	{"proxy-git", func(s ProxySkills) bool { return s.Git }},
	{"proxy-linear", func(s ProxySkills) bool { return s.Linear }},
	{"proxy-awb", func(s ProxySkills) bool { return s.AWB }},
	{"proxy-http", func(s ProxySkills) bool { return s.HTTP }},
}

var bundledProxySkills = func() []string {
	skills := make([]string, 0, len(bundledProxySkillSpecs))
	for _, spec := range bundledProxySkillSpecs {
		skills = append(skills, spec.name)
	}
	return skills
}()

// InstalledSkill describes a skill that was written to disk.
type InstalledSkill struct {
	Name string // skill name (also the install directory basename)
	Path string // absolute path to the installed skill directory
}

// InstallSkills writes every ordinary bundled skill into
// ~/.claude/skills/<name>/. Proxy skills have a separate explicit installer.
// When force is false and a destination already exists, that single skill
// is skipped and ErrSkillExists is returned alongside whatever did install
// successfully.
func InstallSkills(force bool) ([]InstalledSkill, error) {
	root, err := skillroots.Claude()
	if err != nil {
		return nil, err
	}
	return installSkillsInRoot(root, force, bundledSkills)
}

// InstallCodexSkills writes every ordinary bundled skill into Codex's
// user-scope skill directories. Codex's current public docs name
// ~/.agents/skills; current Codex CLI skill tooling installs into
// $CODEX_HOME/skills, defaulting to ~/.codex/skills. Install both so /skills
// sees the bundle across layouts.
func InstallCodexSkills(force bool) ([]InstalledSkill, error) {
	return installCodexSkills(force, bundledSkills)
}

// ChatSkillHint says what to run when the chat is on and its skill is not
// installed, "" otherwise.
func ChatSkillHint() string {
	cfg, err := config.Load()
	if err != nil || !cfg.ChatEnabled() {
		return ""
	}
	root, err := skillroots.Claude()
	if err != nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(root, chatSkills[0], "SKILL.md")); !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return "the chat is on, but agents lack its skill: run `tclaude setup --install-chat-skills`"
}

// InstallChatSkills writes the chat's skill into every harness's user-scope skill
// directory, over what is there, whether the chat is on or off.
func InstallChatSkills() ([]InstalledSkill, error) {
	roots, err := skillroots.All()
	if err != nil {
		return nil, err
	}
	var installed []InstalledSkill
	for _, root := range roots {
		got, err := installSkillsInRoot(root, true, chatSkills)
		installed = append(installed, got...)
		if err != nil {
			return installed, err
		}
	}
	return installed, nil
}

// What ChatSkillState finds.
const (
	ChatSkillInstalled = "installed" // every directory has the one of this tclaude
	ChatSkillMissing   = "missing"   // no directory has any
	ChatSkillOutdated  = "outdated"  // another version, or not in every directory
)

// ChatSkillState says whether the harnesses have the chat's skill of this tclaude.
func ChatSkillState() (string, error) {
	roots, err := skillroots.All()
	if err != nil {
		return "", err
	}
	found, current := false, true
	for _, root := range roots {
		for _, name := range chatSkills {
			there, same, err := skillTreeState(name, filepath.Join(root, name))
			if err != nil {
				return "", err
			}
			found = found || there
			current = current && same
		}
	}
	switch {
	case !found:
		return ChatSkillMissing, nil
	case !current:
		return ChatSkillOutdated, nil
	}
	return ChatSkillInstalled, nil
}

// skillTreeState compares what is at dst with the bundled skill: whether any file of it
// is there, and whether all are, as they are bundled.
func skillTreeState(name, dst string) (there, same bool, err error) {
	root := "skills/" + name
	same = true
	err = fs.WalkDir(skillsFS, root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		want, err := fs.ReadFile(skillsFS, p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		got, err := os.ReadFile(filepath.Join(dst, rel))
		if errors.Is(err, fs.ErrNotExist) {
			same = false
			return nil
		}
		if err != nil {
			return err
		}
		there = true
		same = same && bytes.Equal(got, want)
		return nil
	})
	return there, same, err
}

// InstallProxySkills writes the selected optional proxy skills into
// ~/.claude/skills/<name>/. An empty selection is a successful no-op.
func InstallProxySkills(force bool, selection ProxySkills) ([]InstalledSkill, error) {
	skills := selection.names()
	if len(skills) == 0 {
		return nil, nil
	}
	root, err := skillroots.Claude()
	if err != nil {
		return nil, err
	}
	return installSkillsInRoot(root, force, skills)
}

// InstallCodexProxySkills writes the selected optional proxy skills into
// Codex's user-scope skill directories. An empty selection is a successful
// no-op.
func InstallCodexProxySkills(force bool, selection ProxySkills) ([]InstalledSkill, error) {
	skills := selection.names()
	if len(skills) == 0 {
		return nil, nil
	}
	return installCodexSkills(force, skills)
}

// writeUtilitySkillTree copies one optional utility skill from the repo's
// skills/ package into dst.
func writeUtilitySkillTree(name, dst string) error {
	return writeSkillTreeFS(utilityskills.FS, name, dst)
}

// InstallUtilitySkills writes the optional utility skills (repo skills/, e.g.
// demo-recording) into ~/.claude/skills/<name>/. They are opt-in via
// `tclaude setup --install-utility-skills` and not part of --install-all.
func InstallUtilitySkills(force bool) ([]InstalledSkill, error) {
	root, err := skillroots.Claude()
	if err != nil {
		return nil, err
	}
	return installTreesInRoot(root, force, utilityskills.Names, writeUtilitySkillTree)
}

// InstallCodexUtilitySkills writes the optional utility skills into Codex's
// user-scope skill directories.
func InstallCodexUtilitySkills(force bool) ([]InstalledSkill, error) {
	return installCodexTrees(force, utilityskills.Names, writeUtilitySkillTree)
}

// ProxySkills selects which credential-proxy skills to install.
type ProxySkills struct {
	Git    bool
	Linear bool
	AWB    bool
	HTTP   bool
}

func (s ProxySkills) names() []string {
	var skills []string
	for _, spec := range bundledProxySkillSpecs {
		if spec.enabled(s) {
			skills = append(skills, spec.name)
		}
	}
	return skills
}

func installCodexSkills(force bool, skills []string) ([]InstalledSkill, error) {
	return installCodexTrees(force, skills, writeSkillTree)
}

func installCodexTrees(force bool, skills []string, write func(name, dst string) error) ([]InstalledSkill, error) {
	roots, err := codexSkillRoots()
	if err != nil {
		return nil, err
	}

	var installed []InstalledSkill
	var firstExistsErr error
	for _, root := range roots {
		got, err := installTreesInRoot(root, force, skills, write)
		installed = append(installed, got...)
		if err == nil {
			continue
		}
		if errors.Is(err, ErrSkillExists) {
			if firstExistsErr == nil {
				firstExistsErr = ErrSkillExists
			}
			continue
		}
		return installed, err
	}
	if firstExistsErr != nil {
		return installed, firstExistsErr
	}
	return installed, nil
}

func installSkillsInRoot(root string, force bool, skills []string) ([]InstalledSkill, error) {
	return installTreesInRoot(root, force, skills, writeSkillTree)
}

func installTreesInRoot(root string, force bool, skills []string, write func(name, dst string) error) ([]InstalledSkill, error) {
	var installed []InstalledSkill
	var firstExistsErr error
	for _, name := range skills {
		dst := filepath.Join(root, name)
		if err := removeRetiredSkills(root, name); err != nil {
			return installed, err
		}
		if !force {
			if _, err := os.Stat(dst); err == nil {
				if firstExistsErr == nil {
					firstExistsErr = ErrSkillExists
				}
				continue
			}
		}
		if err := write(name, dst); err != nil {
			return installed, err
		}
		installed = append(installed, InstalledSkill{Name: name, Path: dst})
	}
	if firstExistsErr != nil {
		return installed, firstExistsErr
	}
	return installed, nil
}

func codexSkillRoots() ([]string, error) {
	return skillroots.Codex()
}

// writeSkillTree copies the embedded skills/<name>/ subtree into dst.
func writeSkillTree(name, dst string) error {
	return writeSkillTreeFS(skillsFS, "skills/"+name, dst)
}

// writeSkillTreeFS copies the root subtree of fsys into dst.
func writeSkillTreeFS(fsys fs.FS, root, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dst, err)
	}
	return fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o644)
	})
}

// ErrSkillExists is returned by InstallSkills when at least one
// destination directory already exists and force was not set. Whatever
// did install successfully is still returned alongside the error.
var ErrSkillExists = errSkillExists{}

type errSkillExists struct{}

func (errSkillExists) Error() string {
	return "at least one skill already installed; pass force=true to overwrite"
}
