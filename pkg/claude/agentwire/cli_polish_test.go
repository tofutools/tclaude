package agentwire

import (
	"github.com/stretchr/testify/assert"
	"testing"
)

// On the command line a permission denial names --ask-human, not the API's
// header.
func TestDaemonErrorNamesTheAskHumanFlag(t *testing.T) {
	err := &DaemonError{Status: 403, Msg: `caller is not granted permission "taskboard.write" (grant via …; or call again with X-Tclaude-Ask-Human: <duration> to ask the human via popup)`}
	assert.Contains(t, err.Error(), "or call again with --ask-human <duration> to ask the human")
	assert.NotContains(t, err.Error(), "X-Tclaude-Ask-Human")
}
