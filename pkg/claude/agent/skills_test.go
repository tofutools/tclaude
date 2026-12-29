package agent

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	utilityskills "github.com/tofutools/tclaude/skills"
	"gopkg.in/yaml.v3"
)

func TestInstallCodexSkillsInstallsBothUserRoots(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, "custom-codex")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", codexHome)

	installed, err := InstallCodexSkills(true)

	require.NoError(t, err)
	assert.Len(t, installed, len(bundledSkills)*2)
	assert.DirExists(t, filepath.Join(home, ".agents", "skills", "agent-coord"))
	assert.DirExists(t, filepath.Join(codexHome, "skills", "agent-coord"))
	assert.NoDirExists(t, filepath.Join(home, ".agents", "skills", "proxy-git"))
	assert.NoDirExists(t, filepath.Join(codexHome, "skills", "proxy-linear"))
}

func TestInstallCodexProxySkillsInstallsOnlyProxySkillsInBothUserRoots(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, "custom-codex")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", codexHome)

	installed, err := InstallCodexProxySkills(true, ProxySkills{Git: true, Linear: true, AWB: true, HTTP: true})

	require.NoError(t, err)
	assert.Len(t, installed, len(bundledProxySkills)*2)
	for _, root := range []string{filepath.Join(home, ".agents", "skills"), filepath.Join(codexHome, "skills")} {
		assert.DirExists(t, filepath.Join(root, "proxy-git"))
		assert.DirExists(t, filepath.Join(root, "proxy-linear"))
		assert.DirExists(t, filepath.Join(root, "proxy-http"))
		assert.NoDirExists(t, filepath.Join(root, "agent-coord"))
	}
}

func TestProxySkillsNamesSelectsEnabledFamilies(t *testing.T) {
	assert.Equal(t, []string{"proxy-git", "proxy-awb"}, (ProxySkills{Git: true, AWB: true}).names())
	assert.Equal(t, []string{"proxy-http"}, (ProxySkills{HTTP: true}).names())
	assert.Empty(t, (ProxySkills{}).names())
}

func TestInstallProxySkillsEmptySelectionDoesNotResolveRoots(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("CODEX_HOME", "")

	installed, err := InstallProxySkills(true, ProxySkills{})
	require.NoError(t, err)
	assert.Empty(t, installed)

	installed, err = InstallCodexProxySkills(true, ProxySkills{})
	require.NoError(t, err)
	assert.Empty(t, installed)
}

func TestBundledSkillFrontmatterIsValidYAML(t *testing.T) {
	// Every agent gets all descriptions at its start, and a harness cuts a list that is
	// too long: they say what a skill is for and when to use it. Codex allows 1024.
	const maxDescriptionChars = 400

	type frontmatter struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}

	for _, name := range append(append(append([]string{}, bundledSkills...), chatSkills...), bundledProxySkills...) {
		t.Run(name, func(t *testing.T) {
			data, err := skillsFS.ReadFile("skills/" + name + "/SKILL.md")
			require.NoError(t, err)

			raw, err := skillFrontmatter(data)
			require.NoError(t, err)

			var got frontmatter
			require.NoError(t, yaml.Unmarshal([]byte(raw), &got))
			assert.Equal(t, name, got.Name)
			assert.NotEmpty(t, got.Description)
			assert.LessOrEqual(t, utf8.RuneCountInString(got.Description), maxDescriptionChars)
		})
	}
}

// The bundled skills must document the spawn default-resolution chain, the
// policy-bound-spawn warning (TCL-304), and caller-dependent approval narrowing
// (TCL-585), so an agent can predict the launch it is delegating.
func TestBundledSkillsDocumentSpawnResolution(t *testing.T) {
	coord, err := skillsFS.ReadFile("skills/agent-coord/SKILL.md")
	require.NoError(t, err)
	body := string(coord)
	assert.Contains(t, body, "group's default spawn profile")
	assert.Contains(t, body, "global (dashboard) default spawn profile")
	assert.Contains(t, body, "silently flip vendor")
	assert.Contains(t, body, "resolved through that full chain first")
	assert.Contains(t, body, "incompatible explicit flag is a loud error")
	assert.Contains(t, body, "echo discloses the skip")
	assert.Contains(t, body, "tclaude agent profiles default show")
	assert.Contains(t, body, "tclaude agent groups ls")
	assert.Contains(t, body, "narrowed to caller posture")
	assert.Contains(t, body, "never silently reduced")

	circles, err := skillsFS.ReadFile("skills/agent-circles/SKILL.md")
	require.NoError(t, err)
	assert.Contains(t, string(circles), "carries its own `harness`")
}

func TestBundledLifecycleSkillsDocumentHarnessSpecificReincarnationPolicy(t *testing.T) {
	for _, name := range []string{"agent-coord", "agent-lifecycle", "reincarnate"} {
		t.Run(name, func(t *testing.T) {
			data, err := skillsFS.ReadFile("skills/" + name + "/SKILL.md")
			require.NoError(t, err)
			body := strings.Join(strings.Fields(string(data)), " ")
			assert.Contains(t, body, "automatic compaction")
			assert.Contains(t, body, "Do not reincarnate a Codex agent merely to free context space")
		})
	}

	lifecycle, err := skillsFS.ReadFile("skills/agent-lifecycle/SKILL.md")
	require.NoError(t, err)
	normalized := strings.Join(strings.Fields(string(lifecycle)), " ")
	assert.Contains(t, normalized, "The same harness policy applies to a target agent")
	assert.Contains(t, normalized, "Let Codex workers reach full context and auto-compact")
}

func TestProcessTemplateSkillPinsSafeAuthoringContract(t *testing.T) {
	data, err := skillsFS.ReadFile("skills/process-templates/SKILL.md")
	require.NoError(t, err)
	body := string(data)

	for _, required := range []string{
		"process.templates.read",
		"process.templates.manage",
		"--ask-human 30s",
		"one-shot",
		"--expect-source-hash",
		"process_template_conflict",
		"never blind-overwrite",
		"apiVersion: tclaude.dev/v1alpha1",
		"kind: ProcessTemplate",
		"explicit `type` on every node",
		"uniform `performer` blocks",
		"top-level `start`",
		"inline `next`",
		"For a new template, omit `layout`",
		"preserve the entire existing `layout`",
		"Saving still executes nothing",
		"stable actor identity",
	} {
		assert.Contains(t, body, required)
	}

	start := strings.Index(body, "```yaml\n")
	require.NotEqual(t, -1, start, "skill carries a generation-from-scratch example")
	start += len("```yaml\n")
	end := strings.Index(body[start:], "\n```")
	require.NotEqual(t, -1, end)
	parsed, err := model.Parse([]byte(body[start : start+end]))
	require.NoError(t, err)
	assert.False(t, parsed.Diagnostics.HasErrors(), "skill example diagnostics: %v", parsed.Diagnostics)
}

func skillFrontmatter(data []byte) (string, error) {
	const marker = "---\n"
	text := string(data)
	if !strings.HasPrefix(text, marker) {
		return "", fmt.Errorf("missing opening frontmatter marker")
	}
	rest := strings.TrimPrefix(text, marker)
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", fmt.Errorf("missing closing frontmatter marker")
	}
	return rest[:end], nil
}

func TestInstallUtilitySkillsInstallsOnlyUtilitySkills(t *testing.T) {
	home := t.TempDir()
	codexHome := filepath.Join(home, "custom-codex")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", codexHome)

	installed, err := InstallUtilitySkills(true)
	require.NoError(t, err)
	require.Len(t, installed, len(utilityskills.Names))
	codexInstalled, err := InstallCodexUtilitySkills(true)
	require.NoError(t, err)
	assert.Len(t, codexInstalled, len(utilityskills.Names)*2)

	for _, root := range []string{filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".agents", "skills"), filepath.Join(codexHome, "skills")} {
		assert.FileExists(t, filepath.Join(root, "demo-recording", "SKILL.md"))
		assert.NoDirExists(t, filepath.Join(root, "agent-coord"))
	}
}

func TestUtilitySkillFrontmatterIsValidYAML(t *testing.T) {
	for _, name := range utilityskills.Names {
		t.Run(name, func(t *testing.T) {
			data, err := utilityskills.FS.ReadFile(name + "/SKILL.md")
			require.NoError(t, err)
			raw, err := skillFrontmatter(data)
			require.NoError(t, err)
			var got struct {
				Name        string `yaml:"name"`
				Description string `yaml:"description"`
			}
			require.NoError(t, yaml.Unmarshal([]byte(raw), &got))
			assert.Equal(t, name, got.Name)
			assert.NotEmpty(t, got.Description)
			assert.LessOrEqual(t, utf8.RuneCountInString(got.Description), 1024)
		})
	}
}

// Every skill directory in the source tree must be registered (and so
// embedded and installed): a SKILL.md that is never listed silently ships to
// nobody.
func TestEverySkillDirectoryIsRegistered(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("skills", "*", "SKILL.md"))
	require.NoError(t, err)
	require.NotEmpty(t, dirs)
	registered := append(append(append([]string{}, bundledSkills...), chatSkills...), bundledProxySkills...)
	for _, file := range dirs {
		name := filepath.Base(filepath.Dir(file))
		assert.Contains(t, registered, name, "skills/%s is not in bundledSkills, chatSkills or bundledProxySkillSpecs", name)
		_, err := skillsFS.ReadFile("skills/" + name + "/SKILL.md")
		assert.NoError(t, err, "skills/%s/SKILL.md is not in the //go:embed list", name)
	}
}
