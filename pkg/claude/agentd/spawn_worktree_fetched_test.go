package agentd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

func TestFetchedFor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	assert.Nil(t, fetchedFor(nil), "the operator, or an agent without a sandbox")

	mayFetch := fetchedFor([]string{})
	require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{}}))
	assert.Error(t, mayFetch("https://github.com/some/repo.git"), "the Git proxy is off")

	require.NoError(t, config.Save(&config.Config{Agent: &config.AgentConfig{
		GitProxy: &config.GitProxyConfig{AllowedRemotes: []string{"github.com/some/*"}}}}))
	for _, address := range []string{"https://github.com/some/repo.git", "git@github.com:some/repo.git", "ssh://git@github.com/some/repo"} {
		assert.NoError(t, mayFetch(address), address)
	}
	for _, address := range []string{
		"https://github.com/other/repo.git", "https://elsewhere.example/some/repo.git", "git@localhost:some/repo.git",
		"ssh://127.0.0.1/some/repo", "http://github.com/some/repo.git", "https://github.com:444/some/repo.git",
		"/some/repo", "../some/repo", "some/repo", "~/some/repo", "file:///some/repo", "ext::sh -c true", "fd::7", "",
		"https://github.com/some/repo.git\nfile:///some/repo",
	} {
		assert.Error(t, mayFetch(address), address)
	}
}
