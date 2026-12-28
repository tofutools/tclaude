package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
	"github.com/tofutools/tclaude/pkg/common/executil"
)

// Git LFS uploads a repository's large files in a pre-push hook, and the proxy
// runs no hook. A server that doesn't check takes the push without them, and
// then nobody can check the branch out. So before a push the proxy asks the
// server for the files that the branch brings, and uploads those it lacks
// (gitproxy_lfs_upload.go).
//
// The address follows from the push URL that passed the allow-list. What the
// repository says about LFS (lfs.url, .lfsconfig) is never called: where there
// is such an address, the push goes ahead unchecked.

const (
	gitProxyLFSTimeout   = 30 * time.Second // the search and the first question
	gitProxyLFSBatch     = 100              // objects in one request, as git-lfs does it
	gitProxyLFSMaxAnswer = 4 << 20
	gitProxyLFSNamed     = 5
	lfsMediaType         = "application/vnd.git-lfs+json"
)

// Seams: the flow tests' repositories aren't real ones, and their servers are far away.
var (
	newLFSPointers = repogit.NewLFSPointers
	lfsElsewhere   = repogit.LFSElsewhere
)

// SetGitProxyLFSForTest swaps what the repository and the server say.
func SetGitProxyLFSForTest(pointers func(ctx context.Context, dir, commit, remote string) ([]repogit.LFSPointer, bool, error),
	elsewhere bool, server http.RoundTripper) func() {
	prevPointers, prevElsewhere, prevServer := newLFSPointers, lfsElsewhere, lfsHTTPClient.Transport
	newLFSPointers, lfsHTTPClient.Transport = pointers, server
	lfsElsewhere = func(context.Context, string, string) (bool, error) { return elsewhere, nil }
	return func() {
		newLFSPointers, lfsElsewhere, lfsHTTPClient.Transport = prevPointers, prevElsewhere, prevServer
	}
}

// lfsFilesBeforePush uploads the LFS files that the branch brings and the server
// lacks. A fault means no push. note is for the answer: what was uploaded, or
// that it couldn't be checked.
func (s *gitProxySession) lfsFilesBeforePush(ctx context.Context, remote resolvedRemote, commit string) (note string, fault *proxyFault) {
	ctx = context.WithValue(ctx, lfsSessionKey{}, s)
	askCtx, cancel := context.WithTimeout(ctx, gitProxyLFSTimeout)
	defer cancel()
	pointers, complete, err := newLFSPointers(askCtx, s.repoRoot, commit, remote.Name)
	if err != nil {
		slog.Info("git proxy: looking for LFS files failed", "error", err, "module", "agentd")
		return "Not checked: whether this branch has Git LFS files that the server lacks.", nil
	}
	const unchecked = "Not checked: whether the server has all Git LFS files of this branch."
	if len(pointers) == 0 {
		if !complete {
			return unchecked, nil
		}
		return "", nil
	}
	elsewhere, err := lfsElsewhere(askCtx, s.repoRoot, commit)
	if err == nil && elsewhere {
		return "Not checked: whether the Git LFS files of this branch are uploaded, since this repository keeps them in a place of its own. The proxy doesn't upload there.", nil
	}
	// The question for an upload is answered with what the server wants, and so
	// with what it lacks. Only here, before anything is known, can no answer mean
	// a push without the check: from now on the server has LFS and answers.
	var server *lfsServer
	var first map[string]lfsObject
	if err == nil {
		server, err = s.lfsServer(askCtx, remote, "upload")
	}
	if err == nil {
		first, err = server.batch(askCtx, "upload", pointers[:min(len(pointers), gitProxyLFSBatch)])
	}
	if err != nil {
		err = lfsPlainError(err)
		slog.Info("git proxy: asking for LFS files failed", "remote", remote.PushRef.Key(), "error", err, "module", "agentd")
		if lacking := s.lfsLacking(askCtx, remote, pointers[:min(len(pointers), gitProxyLFSBatch)]); len(lacking) > 0 {
			return "", faultf(http.StatusBadGateway, "lfs_upload_failed",
				"the server lacks Git LFS files of this branch and doesn't take them from the proxy (%v): %s. Nothing was pushed: "+
					"without them the branch can't be checked out. Tell your operator; the account may lack the right or the room for LFS files.",
				err, lfsNames(lacking))
		}
		return unchecked, nil
	}
	if fault := s.uploadLFSFiles(ctx, remote, server, pointers, first, complete); fault != nil {
		return "", fault
	}
	if count, names := s.lfsSentLine(); count != "" {
		note = "Uploaded " + count + ": " + names + "."
	}
	if !complete {
		note = strings.TrimSpace(note + " " + unchecked)
	}
	return note, nil
}

// lfsLacking is for a server that doesn't answer the question for an upload. It
// may still have LFS and take the push, for an account that can't upload, say.
// Then it answers the question for a download. Without an answer: none.
func (s *gitProxySession) lfsLacking(ctx context.Context, remote resolvedRemote, pointers []repogit.LFSPointer) (lacking []repogit.LFSPointer) {
	server, err := s.lfsServer(ctx, remote, "download")
	if err != nil {
		return nil
	}
	answers, err := server.batch(ctx, "download", pointers)
	if err != nil {
		return nil
	}
	for _, p := range pointers {
		if answer := answers[p.OID]; answer.Error != nil && (answer.Error.Code == http.StatusNotFound || answer.Error.Code == http.StatusGone) {
			lacking = append(lacking, p)
		}
	}
	return lacking
}

// lfsServer is a repository's LFS interface, with what it wants to be shown.
type lfsServer struct {
	url    string
	header http.Header
}

// lfsServer finds it for the push URL. operation is "download" or "upload":
// over ssh the server gives a login for one of them.
func (s *gitProxySession) lfsServer(ctx context.Context, remote resolvedRemote, operation string) (*lfsServer, error) {
	if remote.PushRef.Scheme == "ssh" {
		return s.lfsServerBySSH(ctx, remote, operation)
	}
	u, err := url.Parse(remote.PushURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return nil, errors.New("not an https address")
	}
	user := u.User.Username()
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	credentialPath := strings.TrimPrefix(u.Path, "/")
	repository := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(repository, ".git") {
		repository += ".git"
	}
	u.Path, u.RawPath = repository+"/info/lfs", ""
	server := &lfsServer{url: u.String(), header: http.Header{}}
	if name, password, ok := s.gitCredential(ctx, u.Host, credentialPath, user); ok {
		r := http.Request{Header: server.header}
		r.SetBasicAuth(name, password)
	}
	return server, nil
}

// gitCredential asks git for the credential that a push to the host would use:
// same pins, same helpers, and a folder of the daemon's, so no configuration of
// the agent's repository.
func (s *gitProxySession) gitCredential(ctx context.Context, host, path, user string) (name, password string, ok bool) {
	xfer, fault := newGitProxyXfer(ctx, s, xferBorrowObjects)
	if fault != nil {
		return "", "", false
	}
	defer xfer.cleanup()
	// One line each: git takes the last host that it reads.
	if strings.ContainsFunc(host+path+user, unicode.IsControl) {
		return "", "", false
	}
	ask := "protocol=https\nhost=" + host + "\npath=" + path + "\n"
	if user != "" {
		ask += "username=" + user + "\n"
	}
	res, err := xfer.gitWith(ctx, s, gitOpts{Stdin: ask + "\n"}, "credential", "fill")
	if err != nil || res.ExitCode != 0 {
		return "", "", false
	}
	for line := range strings.Lines(res.Stdout) {
		key, value, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		switch key {
		case "protocol", "host":
			if want := map[string]string{"protocol": "https", "host": host}[key]; value != want {
				return "", "", false
			}
		case "username":
			name = value
		case "password":
			password = value
		}
	}
	return name, password, password != ""
}

var (
	lfsSSHUser = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	lfsSSHPath = regexp.MustCompile(`^/?[A-Za-z0-9_~][A-Za-z0-9._~/+-]*$`)
)

// lfsServerBySSH asks the server for its LFS address and a login, with the
// command that git-lfs uses for it.
func (s *gitProxySession) lfsServerBySSH(ctx context.Context, remote resolvedRemote, operation string) (*lfsServer, error) {
	var user, path string
	if u, err := url.Parse(remote.PushURL); err == nil && strings.EqualFold(u.Scheme, "ssh") {
		user, path = u.User.Username(), u.Path
	} else {
		before, after, _ := strings.Cut(remote.PushURL, ":")
		if at := strings.LastIndex(before, "@"); at >= 0 {
			user = before[:at]
		}
		path = after
	}
	if user != "" && !lfsSSHUser.MatchString(user) || !lfsSSHPath.MatchString(path) {
		return nil, errors.New("an ssh address with unusual characters")
	}
	to := remote.PushRef.Host
	if user != "" {
		to = user + "@" + to
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return nil, err
	}
	if ssh, err = filepath.Abs(ssh); err != nil {
		return nil, err
	}
	hooks, err := gitProxyHooksDir() // an empty folder of the daemon's
	if err != nil {
		return nil, err
	}
	res, err := proxyExec(ctx, ProxyCommand{Tool: "ssh", Path: ssh, Dir: hooks, Env: gitProxyEnv(),
		Args: append(gitProxySSHOptions(s.policy), "--", to, "git-lfs-authenticate "+path+" "+operation)})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("git-lfs-authenticate: exit %d", res.ExitCode)
	}
	var login struct {
		Href   string            `json:"href"`
		Header map[string]string `json:"header"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &login); err != nil {
		return nil, errors.New("git-lfs-authenticate: an answer that can't be read")
	}
	// The server names the address. It stays with the host that was allowed: github.com has lfs.github.com.
	u, err := url.Parse(login.Href)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil ||
		!strings.HasSuffix("."+strings.ToLower(u.Hostname()), "."+remote.PushRef.Host) {
		return nil, errors.New("git-lfs-authenticate: an address elsewhere")
	}
	server := &lfsServer{url: strings.TrimRight(login.Href, "/"), header: http.Header{}}
	if auth := login.Header["Authorization"]; auth != "" {
		server.header.Set("Authorization", auth)
	}
	return server, nil
}

type lfsSessionKey struct{}

const lfsBatchPath = "/objects/batch"

// lfsWebProxy is the web proxy that the push's git would use for the address:
// none from the environment, none from the repository, only what the operator's
// own configuration sets for this address (http.<address>.proxy).
func lfsWebProxy(r *http.Request) (*url.URL, error) {
	s, _ := r.Context().Value(lfsSessionKey{}).(*gitProxySession)
	if s == nil {
		return nil, nil
	}
	// An upload's address without its path: it can be a login by itself, and an
	// argv can be read by others.
	address := url.URL{Scheme: "https", Host: r.URL.Host, Path: "/"}
	if strings.HasSuffix(r.URL.Path, lfsBatchPath) {
		address.Path = r.URL.Path
	}
	res, err := proxyExec(r.Context(), ProxyCommand{Tool: "git", Path: s.gitPath, Dir: executil.NeutralDir, Env: gitProxyEnv(),
		Args: append(append([]string(nil), s.pins...), "config", "--get-urlmatch", "http.proxy", address.String())})
	if err != nil {
		return nil, errors.New("the web proxy's setting can't be read")
	}
	proxy := strings.TrimSpace(res.Stdout)
	if res.ExitCode != 0 || proxy == "" {
		return nil, nil
	}
	if !strings.Contains(proxy, "://") {
		proxy = "http://" + proxy
	}
	u, err := url.Parse(proxy)
	if err != nil {
		return nil, errors.New("the web proxy's address can't be read")
	}
	return u, nil
}

// LFSWebProxyForTest is lfsWebProxy.
func LFSWebProxyForTest(r *http.Request) (*url.URL, error) { return lfsWebProxy(r) }

type lfsObject struct {
	OID   string `json:"oid"`
	Size  int64  `json:"size"`
	Error *struct {
		Code int `json:"code"`
	} `json:"error,omitempty"`
	Actions *struct {
		Upload *lfsAction `json:"upload"`
		Verify *lfsAction `json:"verify"`
	} `json:"actions,omitempty"`
}

// lfsHTTPClient goes where it was sent and nowhere else.
var lfsHTTPClient = &http.Client{
	Transport:     &http.Transport{Proxy: lfsWebProxy, TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 64 << 10, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// batch asks about objects; for "upload" the server answers which ones it wants,
// and where. The answer is by OID.
func (l *lfsServer) batch(ctx context.Context, operation string, pointers []repogit.LFSPointer) (map[string]lfsObject, error) {
	ask := struct {
		Operation string      `json:"operation"`
		Transfers []string    `json:"transfers"`
		Objects   []lfsObject `json:"objects"`
	}{Operation: operation, Transfers: []string{"basic"}}
	for _, p := range pointers {
		ask.Objects = append(ask.Objects, lfsObject{OID: p.OID, Size: p.Size})
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.url+lfsBatchPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header = l.header.Clone()
	req.Header.Set("Accept", lfsMediaType)
	req.Header.Set("Content-Type", lfsMediaType)
	res, err := lfsHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, gitProxyLFSMaxAnswer+1))
	if err != nil {
		return nil, err
	}
	var answer struct {
		Objects []lfsObject `json:"objects"`
	}
	if len(raw) > gitProxyLFSMaxAnswer {
		return nil, errors.New("too long an answer")
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, errors.New("an answer that can't be read")
	}
	out := make(map[string]lfsObject, len(answer.Objects))
	for _, o := range answer.Objects {
		out[o.OID] = o
	}
	return out, nil
}
