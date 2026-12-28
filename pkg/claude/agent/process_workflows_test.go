//ci:reads docs/pwf/examples/

package agent

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// inspect verifies a workflow file offline and shows a reviewer what it
// would do: the commands it runs and the steps that are not portable.
func TestProcessTemplatesInspectSummarizesTheSpecExample(t *testing.T) {
	src := filepath.Join("..", "..", "..", "docs", "pwf", "examples", "ship-feature")
	file := filepath.Join(t.TempDir(), "ship.pwf")
	require.NoError(t, zipDirForTest(src, file))

	var out, errOut bytes.Buffer
	rc := runProcessTemplatesInspect(&processTemplatesInspectParams{File: file}, nil, &out, &errOut)
	require.Equal(t, rcOK, rc, errOut.String())
	text := out.String()
	assert.Contains(t, text, "Workflow: Ship a feature")
	assert.Contains(t, text, "issue (string, required)")
	assert.Contains(t, text, "ship-feature:merge [git]: gh pr merge --squash")
	assert.Contains(t, text, `Not portable: ship-feature:build name agent "checkout"`)
	assert.Contains(t, text, "Signature: valid by key example")

	require.NoError(t, os.WriteFile(file, []byte("not a zip"), 0o644))
	out.Reset()
	errOut.Reset()
	assert.Equal(t, rcInvalidArg, runProcessTemplatesInspect(&processTemplatesInspectParams{File: file}, nil, &out, &errOut))
	assert.Contains(t, errOut.String(), "pwf: invalid ZIP")
}

func zipDirForTest(dir, dst string) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	})
	if err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(dst, buf.Bytes(), 0o644)
}

// The import choices travel as the query the daemon reviews them under.
func TestWorkflowImportChoices(t *testing.T) {
	q, err := workflowImportChoices(&processTemplatesImportParams{MapRole: []string{"dev=engineer", " reviewer = qa "}, Rename: true, Group: "webshop"})
	require.NoError(t, err)
	assert.Equal(t, "group=webshop&map=dev%3Dengineer&map=reviewer%3Dqa&rename=1", q.Encode())
	_, err = workflowImportChoices(&processTemplatesImportParams{MapRole: []string{"dev"}})
	assert.ErrorContains(t, err, "<workflow role>=<local role>")
}
