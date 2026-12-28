package agentd_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

type lfsServerStub func(*http.Request) (*http.Response, error)

func (f lfsServerStub) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// lfsPushWorld is a branch with two LFS files at an https and at an ssh remote. The server has those in
// has, wants those with code 404, and gives the other codes as an error.
type lfsPushWorld struct {
	status    int
	has       []string
	codes     map[string]int
	elsewhere bool
	complete  bool
	refuses   int    // the status for the question for an upload
	login     string // git-lfs-authenticate's answer
	asked     []*http.Request
	ssh       [][]string
	// answersFor is the host that the credential is for, when not the one asked for.
	answersFor string
}

func (l *lfsPushWorld) push(t *testing.T, remote string) (code int, body string, pushed bool) {
	t.Helper()
	f, rec := gitProxyWorld(t, []string{"github.com/tofutools"})
	require.NoError(t, db.GrantAgentPermission(gitProxyTestConv, agentd.PermGitPush, "test"))
	rec.remotes["origin"] = remote
	t.Cleanup(agentd.SetProxyExecForTest(func(ctx context.Context, cmd agentd.ProxyCommand) (agentd.ProxyResult, error) {
		if cmd.Tool == "ssh" {
			l.ssh = append(l.ssh, cmd.Args)
			return agentd.ProxyResult{Stdout: l.login}, nil
		}
		if slices.Contains(cmd.Args, "credential") {
			path, err := url.PathUnescape(strings.TrimPrefix(remote, "https://github.com/"))
			assert.NoError(t, err)
			assert.Equal(t, "protocol=https\nhost=github.com\npath="+path+"\n\n", cmd.Stdin)
			assert.NotEqual(t, rec.repoRoot, cmd.Dir)
			return agentd.ProxyResult{Stdout: "protocol=https\nhost=" + cmp.Or(l.answersFor, "github.com") + "\nusername=u\npassword=p\n"}, nil
		}
		return rec.exec(ctx, cmd)
	}))
	pointers := func(_ context.Context, _, commit, remote string) ([]repogit.LFSPointer, bool, error) {
		assert.Equal(t, "1111111111111111111111111111111111111111", commit)
		assert.Equal(t, "origin", remote)
		return []repogit.LFSPointer{{OID: "aa", Size: 1, Path: "a.bin"}, {OID: "bb", Size: 2, Path: "b.bin"}}, l.complete, nil
	}
	t.Cleanup(agentd.SetGitProxyLFSForTest(pointers, l.elsewhere, lfsServerStub(func(r *http.Request) (*http.Response, error) {
		l.asked = append(l.asked, r)
		if l.status == 0 {
			return nil, errors.New("nobody there")
		}
		var ask struct {
			Operation string
			Objects   []struct{ OID string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&ask))
		if ask.Operation == "upload" && l.refuses != 0 {
			return &http.Response{StatusCode: l.refuses, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		if l.refuses == 0 && l.status == 200 {
			assert.Equal(t, "upload", ask.Operation)
		}
		var out []string
		for _, o := range ask.Objects {
			if slices.Contains(l.has, o.OID) {
				out = append(out, fmt.Sprintf(`{"oid":%q,"size":1}`, o.OID))
			} else if code := l.codes[o.OID]; code == 404 && ask.Operation == "upload" {
				out = append(out, fmt.Sprintf(`{"oid":%q,"size":1,"actions":{"upload":{"href":"https://github.com/up"}}}`, o.OID))
			} else if code != 0 {
				out = append(out, fmt.Sprintf(`{"oid":%q,"size":1,"error":{"code":%d,"message":"no"}}`, o.OID, code))
			}
		}
		return &http.Response{StatusCode: l.status, Header: http.Header{"Location": {"https://evil.invalid/"}},
			Body: io.NopCloser(strings.NewReader(`{"objects":[` + strings.Join(out, ",") + `]}`))}, nil
	})))
	res := gitProxyPost(t, f, "/v1/git/push", map[string]any{})
	for _, call := range rec.networkCalls() {
		pushed = pushed || slices.Contains(call.Args, "push")
	}
	return res.Code, res.Body.String(), pushed
}

const lfsHTTPS = "https://github.com/tofutools/tclaude"

func TestGitProxyPush_AsksForLFSFiles(t *testing.T) {
	t.Run("all there", func(t *testing.T) {
		l := &lfsPushWorld{status: 200, has: []string{"aa", "bb"}, complete: true}
		code, body, pushed := l.push(t, lfsHTTPS)
		assert.Equal(t, 200, code, body)
		assert.True(t, pushed)
		assert.NotContains(t, body, `"note"`)
		require.Len(t, l.asked, 1, "nothing in the answer is called")
		assert.Equal(t, lfsHTTPS+".git/info/lfs/objects/batch", l.asked[0].URL.String())
		name, password, _ := l.asked[0].BasicAuth()
		assert.Equal(t, "u:p", name+":"+password)
	})
	t.Run("a space in the address", func(t *testing.T) {
		const remote = "https://github.com/tofutools/My%20Project/_git/repo"
		l := &lfsPushWorld{status: 200, has: []string{"aa", "bb"}, complete: true}
		code, body, pushed := l.push(t, remote)
		assert.Equal(t, 200, code, body)
		assert.True(t, pushed)
		assert.NotContains(t, body, `"note"`)
		require.Len(t, l.asked, 1)
		assert.Equal(t, remote+".git/info/lfs/objects/batch", l.asked[0].URL.String())
	})
	t.Run("one missing", func(t *testing.T) {
		l := &lfsPushWorld{status: 200, has: []string{"aa"}, codes: map[string]int{"bb": 404}, complete: true}
		code, body, pushed := l.push(t, lfsHTTPS+".git")
		assert.Equal(t, http.StatusConflict, code)
		assert.False(t, pushed)
		assert.Contains(t, body, "lfs_files_missing")
		assert.Contains(t, body, "b.bin")
		assert.NotContains(t, body, "a.bin")
		assert.Contains(t, body, "neither the server nor this repository")
	})
	for name, l := range map[string]*lfsPushWorld{
		"nobody answers":       {complete: true},
		"no LFS there":         {status: 404, complete: true},
		"not allowed":          {status: 401, complete: true},
		"sent elsewhere":       {status: 307, complete: true},
		"there may be more":    {status: 200, has: []string{"aa", "bb"}},
		"no upload, all there": {status: 200, refuses: 403, has: []string{"aa", "bb"}, complete: true},
		"files kept elsewhere": {status: 200, codes: map[string]int{"aa": 404, "bb": 404}, elsewhere: true, complete: true},
	} {
		t.Run(name, func(t *testing.T) {
			code, body, pushed := l.push(t, lfsHTTPS)
			assert.Equal(t, 200, code, body)
			assert.True(t, pushed)
			assert.Contains(t, body, `"note":"Not checked`)
			for _, r := range l.asked {
				assert.Equal(t, "github.com", r.URL.Host)
			}
			if l.elsewhere {
				assert.Empty(t, l.asked)
			}
		})
	}
}

func TestGitProxyPush_NotWhenTheServerCantTakeAFile(t *testing.T) {
	for name, l := range map[string]*lfsPushWorld{
		"an error for it":        {status: 200, has: []string{"aa"}, codes: map[string]int{"bb": 422}, complete: true},
		"left out of the answer": {status: 200, has: []string{"aa"}, complete: true},
		"no upload, one lacking": {status: 200, refuses: 403, has: []string{"aa"}, codes: map[string]int{"bb": 404}, complete: true},
	} {
		t.Run(name, func(t *testing.T) {
			code, body, pushed := l.push(t, lfsHTTPS)
			assert.Equal(t, http.StatusBadGateway, code, body)
			assert.False(t, pushed)
			assert.Contains(t, body, "b.bin")
		})
	}
	t.Run("one lacking, and there may be more", func(t *testing.T) {
		l := &lfsPushWorld{status: 200, has: []string{"aa"}, codes: map[string]int{"bb": 404}}
		code, body, pushed := l.push(t, lfsHTTPS)
		assert.Equal(t, http.StatusConflict, code, body)
		assert.False(t, pushed)
		assert.Contains(t, body, "ask the operator")
		assert.Len(t, l.asked, 1, "nothing is uploaded")
	})
}

func TestGitProxyPush_AsksForLFSFilesOverSSH(t *testing.T) {
	const remote = "git@github.com:tofutools/tclaude.git"
	l := &lfsPushWorld{status: 200, codes: map[string]int{"aa": 404, "bb": 404}, complete: true,
		login: `{"href":"https://lfs.github.com/tofutools/tclaude","header":{"Authorization":"RemoteAuth x","Host":"evil.invalid"}}`}
	code, body, pushed := l.push(t, remote)
	assert.Equal(t, http.StatusConflict, code, body)
	assert.False(t, pushed)
	require.Len(t, l.ssh, 1)
	assert.Equal(t, []string{"--", "git@github.com", "git-lfs-authenticate tofutools/tclaude.git upload"}, l.ssh[0][len(l.ssh[0])-3:])
	require.Len(t, l.asked, 1)
	assert.Equal(t, "https://lfs.github.com/tofutools/tclaude/objects/batch", l.asked[0].URL.String())
	assert.Equal(t, "RemoteAuth x", l.asked[0].Header.Get("Authorization"))

	for _, login := range []string{"", "nothing", `{"href":"https://evilgithub.com/x"}`, `{"href":"https://github.com.evil.invalid/x"}`,
		`{"href":"http://github.com/x"}`, `{"href":"https://a@github.com/x"}`} {
		l := &lfsPushWorld{status: 200, codes: map[string]int{"aa": 404}, complete: true, login: login}
		code, body, pushed := l.push(t, remote)
		assert.Equal(t, 200, code, login)
		assert.True(t, pushed, login)
		assert.Contains(t, body, `"note":"Not checked`, login)
		assert.Empty(t, l.asked, login)
	}
	l = &lfsPushWorld{complete: true}
	_, body, _ = l.push(t, "git@github.com:tofutools/my%20project.git")
	assert.Contains(t, body, `"note":"Not checked`)
	assert.Empty(t, l.ssh, "a path that a shell would read otherwise isn't sent")
}

func TestGitProxyPush_CredentialOnlyForTheHostItGoesTo(t *testing.T) {
	l := &lfsPushWorld{status: 200, has: []string{"aa", "bb"}, complete: true, answersFor: "elsewhere.invalid"}
	code, body, _ := l.push(t, lfsHTTPS)
	assert.Equal(t, 200, code, body)
	require.Len(t, l.asked, 1)
	assert.Empty(t, l.asked[0].Header.Get("Authorization"))
}
