package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/testhome"
)

func TestMain(m *testing.M) { os.Exit(testhome.Run(m.Run)) }

func TestTclaudeAgentd_HandsTheDaemonItsFiles(t *testing.T) {
	t.Cleanup(func() { agentd.SetFiles(agentd.Files{}) })
	require.Error(t, agentd.CheckFiles(), "agentd has the files by itself: then each edit of the page compiles all of it")
	serve, _, err := rootCmd().Find([]string{"serve"})
	require.NoError(t, err)
	assert.Equal(t, "serve", serve.Name())
	assert.NoError(t, agentd.CheckFiles())
}
