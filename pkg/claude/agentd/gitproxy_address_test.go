package agentd

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
)

// The parser names the server and the repository that git goes to.
func TestParseRemoteURL_AsGitReadsIt(t *testing.T) {
	folder := t.TempDir()
	said := filepath.Join(folder, "said")
	ssh := filepath.Join(folder, "ssh")
	require.NoError(t, os.WriteFile(ssh, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >'"+said+"'\nexit 1\n"), 0o700))
	// What git asks for over https comes here, by the name of the server.
	var connected string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connected = r.Host
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer proxy.Close()
	git := func(address string) {
		cmd := exec.Command("git", "-c", "http.proxy="+proxy.URL, "ls-remote", "--", address)
		cmd.Dir, cmd.Env = folder, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + folder, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
			"GIT_SSH=" + ssh, "GIT_SSH_VARIANT=ssh", "GIT_ALLOW_PROTOCOL=ssh:https"}
		require.Error(t, cmd.Run(), address)
	}
	for address, repository := range map[string]string{
		"git@github.com:some/repo.git":                      "some/repo",
		"github.com:some/repo":                              "some/repo",
		"git@github.com:/some/repo.git":                     "some/repo",
		"me.x+y-z_1@github.com:some/repo":                   "some/repo",
		"ssh://git@github.com/some/repo.git":                "some/repo",
		"ssh://github.com/some/repo":                        "some/repo",
		"ssh://me%40mail.example@github.com/some/repo":      "some/repo",
		"ssh://git@github.com/some/my%20project/repo":       "some/my project/repo",
		"git@github.com:v3/some/my%20project/repo":          "v3/some/my%20project/repo",
		"ssh://git@github.com/some/%C3%A5/repo":             "some/å/repo",
		"https://github.com/some/repo.git":                  "some/repo",
		"https://some@github.com/some/project/_git/re.po-1": "some/project/_git/re.po-1",
		"https://me%40mail.example@github.com/scm/~me/repo": "scm/~me/repo",
	} {
		ref, err := parseRemoteURLFor(address, config.GitProxyConfig{})
		require.NoError(t, err, address)
		assert.Equal(t, "github.com/"+repository, ref.Key(), address)
		require.NoError(t, os.RemoveAll(said))
		connected = ""
		git(address)
		if strings.HasPrefix(address, "https:") {
			assert.Equal(t, "github.com:443", connected, address)
			u, err := url.Parse(address)
			require.NoError(t, err)
			assert.Equal(t, "/"+repository, strings.TrimSuffix(u.Path, ".git"))
			continue
		}
		content, err := os.ReadFile(said)
		require.NoError(t, err, address)
		words := strings.Split(strings.TrimSpace(string(content)), "\n")
		require.GreaterOrEqual(t, len(words), 2)
		server, command := words[len(words)-2], words[len(words)-1]
		assert.Equal(t, "github.com", server[strings.LastIndex(server, "@")+1:], address)
		path, ok := strings.CutPrefix(command, "git-upload-pack '")
		assert.True(t, ok, command)
		assert.Equal(t, repository, strings.TrimSuffix(strings.Trim(path, "/'"), ".git"), address)
	}
}

// An address has only the characters that a remote needs.
func TestParseRemoteURL_Characters(t *testing.T) {
	for _, address := range []string{
		"ssh://a%21b@github.com/some/repo", "a!b@github.com:some/repo", "https://a!b@github.com/some/repo",
		"ssh://github.com/some/repo?a", "https://github.com/some/repo#a", "https://github.com/some/re%21po", "git@github.com:some/re!po",
	} {
		_, err := parseRemoteURLFor(address, config.GitProxyConfig{})
		assert.ErrorIs(t, err, errRemoteCharacters, address)
	}
	for _, address := range []string{" https://github.com/some/repo", "https://github.com/some/repo\n", "https://github.com/some/repo%20"} {
		_, err := parseRemoteURLFor(address, config.GitProxyConfig{})
		assert.Error(t, err, address)
	}
}
