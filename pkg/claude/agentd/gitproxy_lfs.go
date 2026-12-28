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
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// Git LFS uploads a repository's large files in a pre-push hook, and the proxy
// runs no hook. A server that doesn't check takes the push without them, and
// then nobody can check the branch out. So before a push the proxy asks the
// server for the files that the branch brings.
//
// The address follows from the push URL that passed the allow-list. What the
// repository says about LFS (lfs.url, .lfsconfig) is never called: where there
// is such an address, the push goes ahead unchecked. The proxy only asks: it
// calls none of the addresses in the answer.

const (
	gitProxyLFSTimeout   = 30 * time.Second
	gitProxyLFSBatch     = 100 // objects in one request, as git-lfs does it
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

// lfsFilesBeforePush refuses a push whose LFS files the server says it lacks.
// note is for the answer to a push that goes ahead unchecked.
func (s *gitProxySession) lfsFilesBeforePush(ctx context.Context, remote resolvedRemote, commit, branch string) (note string, fault *proxyFault) {
	ctx, cancel := context.WithTimeout(ctx, gitProxyLFSTimeout)
	defer cancel()
	pointers, complete, err := newLFSPointers(ctx, s.repoRoot, commit, remote.Name)
	if err != nil {
		slog.Info("git proxy: looking for LFS files failed", "error", err, "module", "agentd")
		return "Not checked: whether this branch has Git LFS files that the server lacks.", nil
	}
	const unchecked = "Not checked: whether the server has all Git LFS files of this branch. The proxy doesn't upload them."
	if len(pointers) == 0 {
		if !complete {
			return unchecked, nil
		}
		return "", nil
	}
	var missing []repogit.LFSPointer
	elsewhere, err := lfsElsewhere(ctx, s.repoRoot, commit)
	if err == nil && elsewhere {
		return "Not checked: whether the Git LFS files of this branch are uploaded, since this repository keeps them at an address of its own. The proxy doesn't upload them.", nil
	}
	if err == nil {
		missing, err = s.lfsMissing(ctx, remote, pointers)
	}
	if len(missing) > 0 {
		var names []string
		for i, p := range missing {
			if i == gitProxyLFSNamed {
				names = append(names, fmt.Sprintf("and %d more", len(missing)-gitProxyLFSNamed))
				break
			}
			names = append(names, strconv.Quote(p.Path))
		}
		return "", faultf(http.StatusConflict, "lfs_files_missing",
			"the server lacks Git LFS files of this branch, and the proxy doesn't upload them: %s. "+
				"Pushed without them, the branch can't be checked out. If this repository hasn't fetched from %s yet, "+
				"fetch first: files of commits that are there already aren't asked for. Otherwise the operator can upload them with "+
				"`git lfs push --all %s %s` in this repository. That runs with the repository's own git configuration, "+
				"which can name programs, so they should look at it first.",
			strings.Join(names, ", "), remote.Name, remote.Name, shellSingleQuote(branch))
	}
	if err != nil {
		slog.Info("git proxy: asking for LFS files failed", "remote", remote.PushRef.Key(), "error", err, "module", "agentd")
	}
	if err != nil || !complete {
		return unchecked, nil
	}
	return "", nil
}

// lfsMissing is which of the pointers' files the server says it doesn't have.
// With an error, the others weren't all asked for.
func (s *gitProxySession) lfsMissing(ctx context.Context, remote resolvedRemote, pointers []repogit.LFSPointer) ([]repogit.LFSPointer, error) {
	server, err := s.lfsServer(ctx, remote, "download")
	if err != nil {
		return nil, err
	}
	var missing []repogit.LFSPointer
	for len(pointers) > 0 {
		some := pointers[:min(len(pointers), gitProxyLFSBatch)]
		pointers = pointers[len(some):]
		objects, err := server.batch(ctx, "download", some)
		if err != nil {
			return missing, err
		}
		for _, p := range some {
			answer, ok := objects[p.OID]
			switch {
			case !ok:
				return missing, errors.New("the server left a file out of its answer")
			case answer.Error == nil:
			case answer.Error.Code == http.StatusNotFound || answer.Error.Code == http.StatusGone:
				missing = append(missing, p)
			default:
				return missing, fmt.Errorf("the server answered %d for a file", answer.Error.Code)
			}
		}
	}
	return missing, nil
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

type lfsObject struct {
	OID   string `json:"oid"`
	Size  int64  `json:"size"`
	Error *struct {
		Code int `json:"code"`
	} `json:"error,omitempty"`
}

// lfsHTTPClient goes where it was sent and nowhere else.
var lfsHTTPClient = &http.Client{
	Transport:     &http.Transport{TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 64 << 10, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// batch asks about objects: whether they are there ("download"), or which ones
// the server wants ("upload"). The answer is by OID.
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.url+"/objects/batch", bytes.NewReader(body))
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
