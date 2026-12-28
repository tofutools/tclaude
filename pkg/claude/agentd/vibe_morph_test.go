package agentd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

func TestVibeMorphRefusesModelAndEffortChanges(t *testing.T) {
	h := harness.MustGet(harness.VibeName)
	model := "mistral-large-4"
	effort := "high"

	_, err := resolveMorphTarget(h, morphRequest{Model: &model}, nil, false)
	assert.ErrorContains(t, err, "cannot change them")
	_, err = resolveMorphTarget(h, morphRequest{Effort: &effort}, nil, false)
	assert.ErrorContains(t, err, "cannot change them")
	_, err = resolveMorphTarget(h, morphRequest{}, &db.SpawnProfile{Name: "p", Model: model}, false)
	assert.ErrorContains(t, err, "cannot change them", "a profile's model is a model change too")

	_, err = resolveMorphTarget(h, morphRequest{}, &db.SpawnProfile{Name: "p"}, false)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "cannot change them", "a profile without a model is not refused for the model")
}
