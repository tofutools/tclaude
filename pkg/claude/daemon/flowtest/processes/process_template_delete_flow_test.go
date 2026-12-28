package processes_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/process/store"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

func TestProcessTemplateDeleteRemovesTemplate(t *testing.T) {
	f, root := flowtest.ProcessAuthoringFlow(t)
	fs, err := store.NewFS(root)
	require.NoError(t, err)
	_, err = fs.PutTemplate(t.Context(), flowtest.ProcessRESTTemplate("release", "v1", 20))
	require.NoError(t, err)

	rec := flowtest.ProcessTemplateRequest(t, f, http.MethodDelete, "/v1/process/templates/release", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Deleted string `json:"deleted"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "release", body.Deleted)

	// The list read path is the user-visible surface; assert through it.
	listRec := flowtest.ProcessTemplateRequest(t, f, http.MethodGet, "/v1/process/templates", nil)
	require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())
	var list struct {
		Templates []struct {
			ID string `json:"id"`
		} `json:"templates"`
	}
	require.NoError(t, json.Unmarshal(listRec.Body.Bytes(), &list))
	assert.Empty(t, list.Templates)
}

func TestProcessTemplateDeleteMissingIs404(t *testing.T) {
	f, _ := flowtest.ProcessAuthoringFlow(t)
	rec := flowtest.ProcessTemplateRequest(t, f, http.MethodDelete, "/v1/process/templates/absent", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}

// A malformed id is a client error, not an apparent store fault.
func TestProcessTemplateDeleteRejectsInvalidID(t *testing.T) {
	f, _ := flowtest.ProcessAuthoringFlow(t)
	rec := flowtest.ProcessTemplateRequest(t, f, http.MethodDelete, "/v1/process/templates/Not%20An%20Id", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestProcessTemplateDeleteUnknownIs404(t *testing.T) {
	f := flowtest.NewFlow(t)
	rec := flowtest.ProcessTemplateRequest(t, f, http.MethodDelete, "/v1/process/templates/example", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}
