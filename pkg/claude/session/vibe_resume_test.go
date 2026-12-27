package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVibeTerminalResumeRefusesModelAndEffort(t *testing.T) {
	const id = "8d3c0d5e-6f1a-4b8e-9a51-2f6f0e2c1a11"
	for _, p := range []NewParams{
		{Harness: "vibe", Resume: id, Model: "mistral-large-4"},
		{Harness: "vibe", Resume: id, Effort: "high"},
	} {
		_, err := resolveNewLaunch(&p, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "keeps the model and effort")
	}
}
