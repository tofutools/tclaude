package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
)

func TestTclaude_HandsTheDaemonItsFiles(t *testing.T) {
	agentd.SetFiles(agentd.Files{}) // another test may have built the commands before
	require.Error(t, agentd.CheckFiles())
	serve, _, err := Cmd().Find([]string{"agentd", "serve"})
	require.NoError(t, err)
	assert.Equal(t, "serve", serve.Name())
	assert.NoError(t, agentd.CheckFiles())
}
