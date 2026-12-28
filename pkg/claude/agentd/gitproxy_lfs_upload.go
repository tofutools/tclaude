package agentd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
)

// The upload of the LFS files that a push brings and the server lacks, by a
// small client of the daemon's own: LFS's batch interface and its "basic"
// transfer. git-lfs itself would read the repository's configuration.
//
// A file is only ever sent as a copy in a folder of the daemon's, and only when
// the copy's sha256 is the name that the pushed commit gives. The agent can
// write the folder that it comes from; what it can't do is have something sent
// that it couldn't name.

// Variables for the tests.
var (
	gitProxyLFSMaxFile  int64 = 2 << 30
	gitProxyLFSMaxPush  int64 = 5 << 30
	gitProxyLFSSendTime       = 15 * time.Minute
)

// lfsAction is where the server's answer wants something, and how.
type lfsAction struct {
	Href   string            `json:"href"`
	Header map[string]string `json:"header"`
}

// openLFSObject opens the repository's copy of an LFS file: a regular file, by
// its id, with no link followed on the way.
var openLFSObject = func(ctx context.Context, s *gitProxySession, oid string) (*os.File, error) {
	if len(oid) != sha256.Size*2 {
		return nil, fs.ErrNotExist
	}
	if s.lfsFolder == nil {
		common, exit, ran := s.gitProbeStrict(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if !ran || exit != 0 || !filepath.IsAbs(common) {
			return nil, errors.New("no git folder found")
		}
		_, folder, fault := s.repositoryFolder(common)
		if fault != nil {
			return nil, errors.New(fault.Msg)
		}
		s.lfsFolder = folder
	}
	return s.lfsFolder.OpenFile("lfs", "objects", oid[:2], oid[2:4], oid)
}

func (s *gitProxySession) closeLFSFolder() {
	if s.lfsFolder != nil {
		_ = s.lfsFolder.Close()
		s.lfsFolder = nil
	}
}

// SetGitProxyLFSStoreForTest reads LFS files from dir, by id, with the given limits.
func SetGitProxyLFSStoreForTest(dir string, maxFile, maxPush int64) func() {
	open, file, push := openLFSObject, gitProxyLFSMaxFile, gitProxyLFSMaxPush
	openLFSObject = func(_ context.Context, _ *gitProxySession, oid string) (*os.File, error) {
		return os.Open(filepath.Join(dir, oid))
	}
	gitProxyLFSMaxFile, gitProxyLFSMaxPush = maxFile, maxPush
	return func() { openLFSObject, gitProxyLFSMaxFile, gitProxyLFSMaxPush = open, file, push }
}

// lfsUploads bounds the uploads of all agents together: each has a copy of up to
// gitProxyLFSMaxFile on the daemon's disk.
var lfsUploads = make(chan struct{}, 2)

// Somebody else's git in that repository isn't confined as the proxy's is.
const lfsAskOperator = "Nothing was pushed: ask the operator to push this branch. Their git runs with this repository's own " +
	"configuration and hooks, which can name programs, so they should look at those first."

// uploadLFSFiles sends the server what it wants of the pointers' files; first is
// its answer for the first gitProxyLFSBatch of them. Any failure is a fault: a
// push without one of them would leave a branch that can't be checked out, and
// a later push wouldn't look for it again.
func (s *gitProxySession) uploadLFSFiles(ctx context.Context, remote resolvedRemote, server *lfsServer,
	pointers []repogit.LFSPointer, first map[string]lfsObject, complete bool) *proxyFault {
	ctx, cancel := context.WithTimeout(ctx, gitProxyLFSSendTime)
	defer cancel()
	var wanted []repogit.LFSPointer
	failed := func(p repogit.LFSPointer, err error) *proxyFault {
		err = lfsPlainError(err)
		slog.Info("git proxy: uploading an LFS file failed", "remote", remote.PushRef.Key(), "oid", p.OID, "error", err, "module", "agentd")
		next := "Pushing again goes on with the files that are missing then."
		if ctx.Err() != nil {
			next = "A file that takes longer than the proxy waits (" + gitProxyLFSSendTime.String() + ") begins anew each time: then ask the operator."
		}
		return faultf(http.StatusBadGateway, "lfs_upload_failed",
			"the Git LFS file %s could not be uploaded: %v. Nothing was pushed; %d of %d files are uploaded. %s",
			lfsNames([]repogit.LFSPointer{p}), err, len(s.lfsSent), len(wanted), next)
	}
	// All that can be known before is said before anything is sent.
	answers := first
	for some := range slices.Chunk(pointers, gitProxyLFSBatch) {
		if answers == nil {
			var err error
			if answers, err = server.batch(ctx, "upload", some); err != nil {
				return failed(some[0], err)
			}
		}
		for _, p := range some {
			upload, _, err := lfsWants(answers, p)
			if err != nil {
				return failed(p, err)
			}
			if upload != nil {
				wanted = append(wanted, p)
			}
		}
		answers = nil
	}
	if len(wanted) == 0 {
		return nil
	}
	if !complete {
		return faultf(http.StatusConflict, "lfs_files_missing",
			"the server lacks Git LFS files of this branch, which brings too much for the proxy to find them all. "+lfsAskOperator)
	}
	defer s.closeLFSFolder()
	var total int64
	var absent []repogit.LFSPointer
	for _, w := range wanted {
		if w.Size > gitProxyLFSMaxFile {
			return faultf(http.StatusRequestEntityTooLarge, "lfs_too_large",
				"the Git LFS file %s has %s; the proxy uploads at most %s for one file. "+lfsAskOperator,
				lfsNames([]repogit.LFSPointer{w}), humanBytes(w.Size), humanBytes(gitProxyLFSMaxFile))
		}
		total += w.Size
		file, err := openLFSObject(ctx, s, w.OID)
		if err != nil {
			slog.Info("git proxy: an LFS file can't be read", "oid", w.OID, "error", err, "module", "agentd")
			absent = append(absent, w)
			continue
		}
		_ = file.Close()
	}
	if len(absent) > 0 {
		return faultf(http.StatusConflict, "lfs_files_missing",
			"neither the server nor this repository (.git/lfs/objects) has Git LFS files of this branch: %s. "+
				"Pushed without them, the branch can't be checked out. If this repository hasn't fetched from %s yet, fetch first: "+
				"files of commits that are there already aren't asked for. Otherwise get them from a clone or another remote that has them, "+
				"or commit the files again.",
			lfsNames(absent), remote.Name)
	}
	if total > gitProxyLFSMaxPush {
		return faultf(http.StatusRequestEntityTooLarge, "lfs_too_large",
			"the Git LFS files of this branch have %s together (%s); the proxy uploads at most %s for one push. "+lfsAskOperator,
			humanBytes(total), lfsNames(wanted), humanBytes(gitProxyLFSMaxPush))
	}

	select {
	case lfsUploads <- struct{}{}:
		defer func() { <-lfsUploads }()
	case <-ctx.Done():
		return failed(wanted[0], errors.New("other uploads took all the time"))
	}
	folder, fault := lfsCopyFolder()
	if fault != nil {
		return fault
	}
	defer func() { _ = os.RemoveAll(folder) }()
	// Asked again: an address for an upload may hold for minutes only.
	for some := range slices.Chunk(wanted, gitProxyLFSBatch) {
		answers, err := server.batch(ctx, "upload", some)
		if err != nil {
			return failed(some[0], err)
		}
		for _, p := range some {
			upload, verify, err := lfsWants(answers, p)
			if err == nil && upload != nil {
				err = s.uploadLFSFile(ctx, folder, p, upload, verify)
			}
			if err != nil {
				return failed(p, err)
			}
		}
	}
	return nil
}

// lfsWants is how the server wants the file; upload is nil when it has it.
func lfsWants(answers map[string]lfsObject, p repogit.LFSPointer) (upload, verify *lfsAction, err error) {
	answer, ok := answers[p.OID]
	switch {
	case !ok:
		return nil, nil, errors.New("the server left it out of its answer")
	case answer.Error != nil:
		return nil, nil, fmt.Errorf("the server answered %d for it", answer.Error.Code)
	case answer.Actions == nil:
		return nil, nil, nil
	}
	return answer.Actions.Upload, answer.Actions.Verify, nil
}

func (s *gitProxySession) uploadLFSFile(ctx context.Context, folder string, p repogit.LFSPointer, upload, verify *lfsAction) error {
	file, err := s.copyLFSFile(ctx, folder, p)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if err := lfsSend(ctx, http.MethodPut, upload, "application/octet-stream", file, p.Size); err != nil {
		return err
	}
	s.lfsSent = append(s.lfsSent, p) // the server has the content now, confirmed or not
	if verify == nil {
		return nil
	}
	body, err := json.Marshal(lfsObject{OID: p.OID, Size: p.Size})
	if err != nil {
		return err
	}
	if err := lfsSend(ctx, http.MethodPost, verify, lfsMediaType, bytes.NewReader(body), int64(len(body))); err != nil {
		return fmt.Errorf("the server doesn't confirm it: %w", err)
	}
	return nil
}

// lfsCopyFolder is among the transfer folders, so that one which a dead daemon
// left behind is swept with them.
func lfsCopyFolder() (string, *proxyFault) {
	base := tclcommon.TclaudeDataDir()
	if base == "" {
		return "", faultf(http.StatusInternalServerError, "io", "could not determine tclaude private data directory")
	}
	root := filepath.Join(base, "gitproxy", "xfer")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", faultf(http.StatusInternalServerError, "io", "create transfer directory: %v", err)
	}
	dir, err := os.MkdirTemp(root, "x")
	if err != nil {
		return "", faultf(http.StatusInternalServerError, "io", "create transfer directory: %v", err)
	}
	return dir, nil
}

// copyLFSFile returns a copy that is exactly what p names, at its beginning. It
// has no name on the disk any more: its room is free once it is closed, or the
// daemon gone.
func (s *gitProxySession) copyLFSFile(ctx context.Context, folder string, p repogit.LFSPointer) (_ *os.File, err error) {
	from, err := openLFSObject(ctx, s, p.OID)
	if err != nil {
		return nil, errors.New("it can't be read from .git/lfs/objects")
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenFile(filepath.Join(folder, p.OID), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, errors.New("no room for a copy in the daemon's folder")
	}
	defer func() {
		if err != nil {
			_ = to.Close()
		}
	}()
	if err := os.Remove(to.Name()); err != nil {
		return nil, errors.New("the daemon's folder can't be written")
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(to, sum), io.LimitReader(readerUntilDone{ctx, from}, p.Size+1))
	switch {
	case ctx.Err() != nil:
		return nil, lfsPlainError(ctx.Err())
	case err != nil:
		return nil, errors.New("copying it failed")
	case n != p.Size || hex.EncodeToString(sum.Sum(nil)) != p.OID:
		return nil, errors.New("the file in .git/lfs/objects isn't the one that the commit names")
	}
	if _, err := to.Seek(0, io.SeekStart); err != nil {
		return nil, errors.New("copying it failed")
	}
	return to, nil
}

type readerUntilDone struct {
	ctx context.Context
	io.Reader
}

func (r readerUntilDone) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

// lfsSend does what the server's answer asks for: https only, no redirect, and
// no header but the answer's. The credential for the batch interface isn't
// among them, also when it is the same host.
func lfsSend(ctx context.Context, method string, to *lfsAction, contentType string, body io.Reader, size int64) error {
	u, err := url.Parse(to.Href)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return errors.New("the server names an address that isn't plain https")
	}
	// The body is ours to close, and to read only once.
	req, err := http.NewRequestWithContext(ctx, method, u.String(), io.NopCloser(body))
	if err != nil {
		return errors.New("the server names an address that can't be used")
	}
	req.ContentLength = size
	if size == 0 {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", contentType)
	if contentType == lfsMediaType {
		req.Header.Set("Accept", lfsMediaType)
	}
	for name, value := range to.Header {
		switch http.CanonicalHeaderKey(name) {
		case "Host", "Content-Length", "Connection", "Upgrade", "Te", "Trailer":
		case "Transfer-Encoding":
			if strings.EqualFold(value, "chunked") && size > 0 {
				req.ContentLength = -1
			}
		default:
			req.Header.Set(name, value)
		}
	}
	res, err := lfsHTTPClient.Do(req)
	if err != nil {
		return lfsPlainError(err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	_ = res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("the server answered %d", res.StatusCode)
	}
	return nil
}

// lfsPlainError leaves out the address: an upload's can be a login by itself.
func lfsPlainError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("it took too long")
	}
	if u := (*url.Error)(nil); errors.As(err, &u) {
		return u.Err
	}
	return err
}

func lfsNames(files []repogit.LFSPointer) string {
	var names []string
	for i, p := range files {
		if i == gitProxyLFSNamed {
			names = append(names, fmt.Sprintf("and %d more", len(files)-gitProxyLFSNamed))
			break
		}
		names = append(names, strconv.Quote(clipRunes(p.Path, 80)))
	}
	return strings.Join(names, ", ")
}

// lfsSentLine is for the answer and the audit: how much, and which; "" when
// nothing was uploaded.
func (s *gitProxySession) lfsSentLine() (count, names string) {
	if len(s.lfsSent) == 0 {
		return "", ""
	}
	var total int64
	for _, p := range s.lfsSent {
		total += p.Size
	}
	files := "files"
	if len(s.lfsSent) == 1 {
		files = "file"
	}
	return fmt.Sprintf("%d Git LFS %s (%s)", len(s.lfsSent), files, humanBytes(total)), lfsNames(s.lfsSent)
}

// auditPush sets the audit's detail. What was uploaded stands before the branch,
// whose name the agent chose and which can fill the line.
func (s *gitProxySession) auditPush(r *http.Request, detail string) {
	if count, names := s.lfsSentLine(); count != "" {
		detail = "uploaded " + count + ", " + detail + ": " + names
	}
	setAuditDetail(r, detail)
}
