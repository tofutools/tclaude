package agentd_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
)

// lfsUploadWorld is an LFS server that has nothing at first, and a store with the branch's files.
type lfsUploadWorld struct {
	href, verify     string
	header           map[string]string
	status, verified int
	store            string
	maxFile, maxPush int64
	webProxy         string
	failBatch        int // the batch that is answered 500, from 1
	failPut          int // the PUT that is answered 500, from 1
	batches, puts    int
	proxyAsked       []string
	useProxy         bool
	proxies          []string

	got   map[string]string // content by address
	asked []*http.Request
	calls []string // batch, PUT, POST, push, in their order
}

func newLFSUploadWorld(t *testing.T) *lfsUploadWorld {
	return &lfsUploadWorld{href: "https://storage.invalid/up?login=sEcret&oid=", status: 200, verified: 200,
		header: map[string]string{"X-Sign": "s1", "Host": "evil.invalid", "Content-Length": "1"},
		store:  t.TempDir(), maxFile: 1 << 20, maxPush: 1 << 20, got: map[string]string{}}
}

// file puts content in the store and returns the pointer that a commit has for it.
func (l *lfsUploadWorld) file(t *testing.T, path, content string) repogit.LFSPointer {
	t.Helper()
	sum := sha256.Sum256([]byte(content))
	oid := hex.EncodeToString(sum[:])
	require.NoError(t, os.WriteFile(filepath.Join(l.store, oid), []byte(content), 0o600))
	return repogit.LFSPointer{OID: oid, Size: int64(len(content)), Path: path}
}

func (l *lfsUploadWorld) push(t *testing.T, body map[string]any, files ...repogit.LFSPointer) (int, string) {
	t.Helper()
	f, rec := gitProxyWorld(t, []string{"github.com/tofutools"})
	require.NoError(t, db.GrantAgentPermission(gitProxyTestConv, agentd.PermGitPush, "test"))
	rec.remotes["origin"] = lfsHTTPS
	t.Cleanup(agentd.SetProxyExecForTest(func(ctx context.Context, cmd agentd.ProxyCommand) (agentd.ProxyResult, error) {
		if slices.Contains(cmd.Args, "credential") {
			return agentd.ProxyResult{Stdout: "username=u\npassword=p\n"}, nil
		}
		if slices.Contains(cmd.Args, "--get-urlmatch") {
			assert.NotEqual(t, rec.repoRoot, cmd.Dir)
			l.proxyAsked = append(l.proxyAsked, cmd.Args[len(cmd.Args)-1])
			return agentd.ProxyResult{Stdout: l.webProxy}, nil
		}
		if slices.Contains(cmd.Args, "push") {
			l.calls = append(l.calls, "push")
		}
		return rec.exec(ctx, cmd)
	}))
	pointers := func(context.Context, string, string, string) ([]repogit.LFSPointer, bool, error) {
		return files, true, nil
	}
	t.Cleanup(agentd.SetGitProxyLFSStoreForTest(l.store, l.maxFile, l.maxPush))
	t.Cleanup(agentd.SetGitProxyLFSForTest(pointers, false, lfsServerStub(l.serve)))
	res := gitProxyPost(t, f, "/v1/git/push", body)
	left, err := filepath.Glob(filepath.Join(tclcommon.TclaudeDataDir(), "gitproxy", "xfer", "x*"))
	require.NoError(t, err)
	assert.Empty(t, left, "no copy stays")
	return res.Code, res.Body.String()
}

func (l *lfsUploadWorld) serve(r *http.Request) (*http.Response, error) {
	l.asked = append(l.asked, r)
	if l.useProxy {
		u, err := agentd.LFSWebProxyForTest(r)
		if err != nil || u == nil {
			return nil, fmt.Errorf("no web proxy: %w", err)
		}
		l.proxies = append(l.proxies, u.String())
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	answer := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://evil.invalid/"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	if r.URL.String() != lfsHTTPS+".git/info/lfs/objects/batch" {
		l.calls = append(l.calls, r.Method)
		if r.Method == http.MethodPut {
			if l.puts++; l.puts == l.failPut {
				return answer(500, "")
			}
			l.got[r.URL.String()] = string(raw)
			return answer(l.status, "")
		}
		return answer(l.verified, "")
	}
	l.calls = append(l.calls, "batch")
	if l.batches++; l.batches == l.failBatch {
		return answer(500, "")
	}
	var ask struct {
		Operation string
		Objects   []struct {
			OID  string
			Size int64
		}
	}
	if err := json.Unmarshal(raw, &ask); err != nil {
		return nil, err
	}
	var objects []map[string]any
	for _, o := range ask.Objects {
		object := map[string]any{"oid": o.OID, "size": o.Size}
		if l.href != "" && ask.Operation == "upload" {
			actions := map[string]any{"upload": map[string]any{"href": l.href + o.OID, "header": l.header}}
			if l.verify != "" {
				actions["verify"] = map[string]any{"href": l.verify, "header": map[string]string{"X-Verify": "v1"}}
			}
			object["actions"] = actions
		}
		objects = append(objects, object)
	}
	out, err := json.Marshal(map[string]any{"objects": objects})
	if err != nil {
		return nil, err
	}
	return answer(200, string(out))
}

func TestGitProxyPush_UploadsLFSFiles(t *testing.T) {
	l := newLFSUploadWorld(t)
	l.verify = "https://github.com/verify"
	a, b := l.file(t, "a.bin", "content a"), l.file(t, "sub/b.bin", "content bb")
	code, body := l.push(t, map[string]any{}, a, b)
	require.Equal(t, 200, code, body)
	assert.Equal(t, []string{"batch", "batch", "PUT", "POST", "PUT", "POST", "push"}, l.calls, "the files first, then the push")
	assert.Equal(t, map[string]string{l.href + a.OID: "content a", l.href + b.OID: "content bb"}, l.got)
	assert.Contains(t, body, `Uploaded 2 Git LFS files (19 B): \"a.bin\", \"sub/b.bin\".`)
	assert.NotContains(t, body, "Not checked")
	put, verify := l.asked[2], l.asked[3]
	assert.Equal(t, int64(9), put.ContentLength)
	assert.Equal(t, "s1", put.Header.Get("X-Sign"))
	assert.Equal(t, "v1", verify.Header.Get("X-Verify"))
	for _, r := range l.asked[2:] {
		assert.Empty(t, r.Header.Get("Authorization"), "our credential is for the batch interface alone")
		assert.Equal(t, r.URL.Host, r.Host)
	}
	rows, err := db.ListAuditLog(db.AuditLogFilter{})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(rows, func(row db.AuditLogEntry) bool {
		return strings.HasPrefix(row.Detail, `uploaded 2 Git LFS files (19 B), remote=`) && strings.Contains(row.Detail, `"a.bin", "sub/b.bin"`)
	}))
}

func TestGitProxyPush_WithoutAllLFSFilesThereIsNoPush(t *testing.T) {
	for name, c := range map[string]struct {
		change func(l *lfsUploadWorld)
		says   string
		sent   bool
	}{
		"the server doesn't take it": {func(l *lfsUploadWorld) { l.status = 500 }, "lfs_upload_failed", true},
		"a redirect":                 {func(l *lfsUploadWorld) { l.status = 307 }, "lfs_upload_failed", true},
		"not confirmed":              {func(l *lfsUploadWorld) { l.verify, l.verified = "https://github.com/v", 404 }, "lfs_upload_failed", true},
		"confirmed over plain http":  {func(l *lfsUploadWorld) { l.verify = "http://github.com/v" }, "lfs_upload_failed", true},
		"an address over plain http": {func(l *lfsUploadWorld) { l.href = "http://storage.invalid/" }, "lfs_upload_failed", false},
		"an address with a login":    {func(l *lfsUploadWorld) { l.href = "https://a:b@storage.invalid/" }, "lfs_upload_failed", false},
		"too large a file":           {func(l *lfsUploadWorld) { l.maxFile = 8 }, "lfs_too_large", false},
		"too much together":          {func(l *lfsUploadWorld) { l.maxPush = 8 }, "lfs_too_large", false},
		"another content":            {func(l *lfsUploadWorld) { l.change("content b") }, "lfs_upload_failed", false},
		"more content":               {func(l *lfsUploadWorld) { l.change("content a and more") }, "lfs_upload_failed", false},
		"less content":               {func(l *lfsUploadWorld) { l.change("content") }, "lfs_upload_failed", false},
		"not in the repository":      {func(l *lfsUploadWorld) { l.store = filepath.Join(l.store, "none") }, "lfs_files_missing", false},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLFSUploadWorld(t)
			a := l.file(t, "a.bin", "content a")
			c.change(l)
			code, body := l.push(t, map[string]any{}, a)
			assert.GreaterOrEqual(t, code, 400, body)
			assert.Contains(t, body, c.says)
			assert.Contains(t, body, "a.bin")
			assert.NotContains(t, body, "sEcret", "the address can be a login by itself")
			assert.NotContains(t, l.calls, "push")
			assert.Equal(t, c.sent, slices.Contains(l.calls, "PUT"), "%v", l.calls)
		})
	}
}

// change writes other content into every file of the store, under its old name.
func (l *lfsUploadWorld) change(content string) {
	files, _ := filepath.Glob(filepath.Join(l.store, "*"))
	for _, f := range files {
		_ = os.WriteFile(f, []byte(content), 0o600)
	}
}

func TestGitProxyPush_UploadsNothingWhereItMayNotPush(t *testing.T) {
	l := newLFSUploadWorld(t)
	a := l.file(t, "a.bin", "content a")
	code, _ := l.push(t, map[string]any{"branch": "main"}, a)
	assert.Equal(t, http.StatusForbidden, code, "main is protected")
	assert.Empty(t, l.asked)
}

func TestGitProxyPush_AServerThatHasTheFileByNow(t *testing.T) {
	l := newLFSUploadWorld(t)
	l.href = ""
	code, body := l.push(t, map[string]any{}, l.file(t, "a.bin", "content a"))
	assert.Equal(t, 200, code, body)
	assert.Equal(t, []string{"batch", "push"}, l.calls)
	assert.NotContains(t, body, "Uploaded")
}

// auditSays is the detail of the push in the audit.
func auditSays(t *testing.T, part string) {
	t.Helper()
	rows, err := db.ListAuditLog(db.AuditLogFilter{})
	require.NoError(t, err)
	var details []string
	for _, row := range rows {
		details = append(details, row.Detail)
	}
	assert.Contains(t, strings.Join(details, "\n"), part)
}

func TestGitProxyPush_AFailureOnTheWaySaysWhatWentOut(t *testing.T) {
	l := newLFSUploadWorld(t)
	l.failPut = 2
	code, body := l.push(t, map[string]any{}, l.file(t, "a.bin", "content a"), l.file(t, "b.bin", "content b"))
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Contains(t, body, "1 of 2 files are uploaded")
	assert.Contains(t, body, "b.bin")
	assert.Equal(t, []string{"batch", "batch", "PUT", "PUT"}, l.calls)
	auditSays(t, "uploaded 1 Git LFS file (9 B), ")

	l = newLFSUploadWorld(t)
	l.verify, l.verified = "https://github.com/v", 404
	_, _ = l.push(t, map[string]any{}, l.file(t, "a.bin", "content a"))
	auditSays(t, "uploaded 1 Git LFS file (9 B), ")
}

func TestGitProxyPush_MoreLFSFilesThanOneQuestionHolds(t *testing.T) {
	files := func(l *lfsUploadWorld) (list []repogit.LFSPointer) {
		for i := range 101 {
			list = append(list, l.file(t, fmt.Sprintf("%d.bin", i), fmt.Sprintf("content %d", i)))
		}
		return list
	}
	l := newLFSUploadWorld(t)
	code, body := l.push(t, map[string]any{}, files(l)...)
	assert.Equal(t, 200, code, body)
	assert.Len(t, l.got, 101)
	assert.Contains(t, body, "and 96 more")

	l = newLFSUploadWorld(t)
	l.failBatch = 2
	code, body = l.push(t, map[string]any{}, files(l)...)
	assert.Equal(t, http.StatusBadGateway, code, body)
	assert.Equal(t, []string{"batch", "batch"}, l.calls, "no push with files that weren't asked for")
}

func TestGitProxyPush_LFSFilesInPieces(t *testing.T) {
	l := newLFSUploadWorld(t)
	l.header = map[string]string{"Transfer-Encoding": "chunked"}
	code, body := l.push(t, map[string]any{}, l.file(t, "a.bin", "content a"), l.file(t, "empty", ""))
	assert.Equal(t, 200, code, body)
	assert.Equal(t, int64(-1), l.asked[2].ContentLength)
	assert.Equal(t, int64(0), l.asked[3].ContentLength)
}

func TestGitProxyPush_LFSThroughTheOperatorsWebProxy(t *testing.T) {
	l := newLFSUploadWorld(t)
	l.webProxy = "proxy.invalid:3128\n"
	l.useProxy = true
	code, body := l.push(t, map[string]any{}, l.file(t, "a.bin", "content a"))
	assert.Equal(t, 200, code, body)
	assert.Equal(t, []string{"http://proxy.invalid:3128", "http://proxy.invalid:3128", "http://proxy.invalid:3128"}, l.proxies)
	assert.Equal(t, []string{lfsHTTPS + ".git/info/lfs/objects/batch", lfsHTTPS + ".git/info/lfs/objects/batch", "https://storage.invalid/"}, l.proxyAsked, "an upload's address without its path")
}
