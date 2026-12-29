//ci:whole-tree
//ci:reads none
//
// This guard reads the workflows, which no import leads to. The marker runs it on
// every change.

package treeguards

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// maxPRJobs is how many jobs one pull request may start at most. GitHub runs about
// 20 of ours at a time, so each further job makes this PR, the next one and the
// release wait for a runner. Before you add a job, join two others or drop one:
// more often than not a step in an existing job, or a faster test, does it. Fewer
// jobs are fine, and the limit can stay as it is then.
const maxPRJobs = 29

// codeQLJobs are those of GitHub's default setup, which no file here names.
const codeQLJobs = 4

// macJobs run on a Mac, and only when a PR asks for it or somebody starts them by hand.
var macJobs = map[string]bool{
	"ci.yml/sandbox-v2-seatbelt-smoke":   true,
	"group-route-feasibility.yml/darwin": true,
}

// computedMatrix are the matrices that a workflow works out when it runs, with how
// many jobs they come to in a PR at most.
var computedMatrix = map[string]func(t *testing.T, root string) int{
	"ci.yml/test":         linuxShards,
	"copilot-lab.yml/lab": func(*testing.T, string) int { return 1 }, // Linux only in a PR
}

func TestPullRequestStartsNoMoreJobsThanAllowed(t *testing.T) {
	root := moduleRoot(t)
	files, err := filepath.Glob(filepath.Join(root, ".github/workflows/*.y*ml"))
	require.NoError(t, err)
	total, counted := codeQLJobs, []string{fmt.Sprintf("CodeQL %d", codeQLJobs)}
	sawCI := false
	for _, file := range files {
		workflow := readWorkflow(t, file)
		if !workflow.startsOnPullRequest() {
			continue
		}
		n := workflow.jobs(t, root)
		total += n
		sawCI = sawCI || workflow.name == "ci.yml" && n > 1
		counted = append(counted, fmt.Sprintf("%s %d", workflow.name, n))
	}
	list := strings.Join(counted, ", ")
	require.True(t, sawCI, "ci.yml's jobs were not counted, so this test sees nothing (%s)", list)
	require.LessOrEqual(t, total, maxPRJobs, "a pull request may start too many jobs: join two or drop one, see maxPRJobs (%s)", list)
}

type ciWorkflow struct {
	name string
	On   yaml.Node `yaml:"on"`
	Jobs map[string]struct {
		Uses     string `yaml:"uses"`
		Strategy struct {
			Matrix yaml.Node `yaml:"matrix"`
		} `yaml:"strategy"`
	} `yaml:"jobs"`
}

func readWorkflow(t *testing.T, file string) ciWorkflow {
	t.Helper()
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	workflow := ciWorkflow{name: filepath.Base(file)}
	require.NoError(t, yaml.Unmarshal(raw, &workflow), file)
	require.NotEmpty(t, workflow.Jobs, "%s: no jobs", file)
	return workflow
}

// startsOnPullRequest looks at all three forms of `on`: a name, a list and a map.
func (w ciWorkflow) startsOnPullRequest() bool {
	if w.On.Kind == yaml.ScalarNode {
		return strings.HasPrefix(w.On.Value, "pull_request")
	}
	for i, node := range w.On.Content {
		isName := w.On.Kind == yaml.SequenceNode || i%2 == 0
		if isName && strings.HasPrefix(node.Value, "pull_request") {
			return true
		}
	}
	return false
}

// jobs counts what the workflow starts, whatever its conditions and paths say.
func (w ciWorkflow) jobs(t *testing.T, root string) int {
	t.Helper()
	total := 0
	for name, job := range w.Jobs {
		id := w.name + "/" + name
		if macJobs[id] {
			continue
		}
		each := 1
		if called, ok := strings.CutPrefix(job.Uses, "./"); ok {
			each = readWorkflow(t, filepath.Join(root, called)).jobs(t, root)
		}
		total += each * matrixSize(t, root, id, job.Strategy.Matrix)
	}
	return total
}

func matrixSize(t *testing.T, root, id string, matrix yaml.Node) int {
	t.Helper()
	if matrix.IsZero() {
		return 1
	}
	if size, ok := computedMatrix[id]; ok {
		return size(t, root)
	}
	require.Equal(t, yaml.MappingNode, matrix.Kind, "%s: say in computedMatrix how many jobs this comes to", id)
	size, include := 1, 0
	for i := 0; i < len(matrix.Content); i += 2 {
		key, value := matrix.Content[i].Value, matrix.Content[i+1]
		require.Equal(t, yaml.SequenceNode, value.Kind, "%s: say in computedMatrix how many jobs %s comes to", id, key)
		if key == "include" {
			include = len(value.Content)
			continue
		}
		require.NotEqual(t, "exclude", key, "%s: say in computedMatrix how many jobs this comes to", id)
		size *= len(value.Content)
	}
	if include > 0 {
		require.Len(t, matrix.Content, 2, "%s: include beside a list may add jobs or not, so say in computedMatrix how many", id)
		return include
	}
	return size
}

// linuxShards are the test jobs of a full run, as scripts/ci/classify-changes.py names them.
func linuxShards(t *testing.T, root string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "scripts/ci/classify-changes.py"))
	require.NoError(t, err)
	list := regexp.MustCompile(`(?m)^LINUX_SHARDS = \(([^)]*)\)$`).FindSubmatch(raw)
	require.NotNil(t, list, "LINUX_SHARDS is not where this test looks for it")
	return strings.Count(string(list[1]), `"`) / 2
}
