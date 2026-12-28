package agentd

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// File links: a notification can name a file on this machine by its path, and
// the operator downloads it from where it lies.
//
// The daemon reads files a sandboxed agent cannot, so a path in an agent's text
// becomes a link only once the agent showed it can read that file itself:
//
//  1. The send answers with a one-time nonce and the paths found in the text.
//     The disk is not touched, so the answer says nothing about the files and
//     cannot be held up by them.
//  2. The CLI reads each file inside the agent's sandbox and posts a proof
//     (filelink.Prove). That post always gets the same answer, before any file
//     is opened. A passed proof is not reported either: it would confirm a
//     guess at the content of a file the agent cannot read.
//  3. The daemon checks the proofs in the background and pins the files that
//     passed on the message. A download serves only a file that still matches.

const (
	fileLinkNonceTTL = time.Minute
	// maxPendingFileLinks bounds the challenges waiting for a proof; the
	// oldest gives way.
	maxPendingFileLinks = 256
	// One sender's own oldest gives way first, so that it does not cost others theirs.
	maxPendingFileLinksPerSender = 32
	// A check on a dead disk may never return. It keeps its slot, and these
	// bound how many can pile up, in all and for one sender.
	maxFileLinkChecks          = 16
	maxFileLinkChecksPerSender = 4

	maxFileLinkProofRequestBytes = filelink.MaxPaths*2*6*(1024+256) + 4096
)

type pendingFileLinks struct {
	sender  string
	nonce   []byte
	links   []filelink.Link
	paths   []string
	expires time.Time
	// store puts the links on the message or on the posts.
	store func([]db.HumanFileLink) error
	// show tells the readers to look again, nil for a message, which the dashboard polls. It
	// runs when showFileLinksAfter has passed, whatever the check found and how long it took:
	// the sender can see that it ran.
	show func()
}

var fileLinks = struct {
	sync.Mutex
	pending map[string]pendingFileLinks // by message or post
	checks  map[string]int              // running, by sender
	running int
}{pending: map[string]pendingFileLinks{}, checks: map[string]int{}}

// fileLinkNow is the clock of the nonce's expiry, a seam for tests.
var fileLinkNow = time.Now

// showFileLinksAfter is long for a check. What takes longer shows the next time the posts are
// read. A var for tests.
var showFileLinksAfter = 2 * time.Second

// openFileLink opens a file for a check or a download, a seam for tests.
var openFileLink = openPinnedPath

// offerFileLinks starts the check of the files body names, or returns nil when
// it names none. store gets those that passed.
func offerFileLinks(key, sender, body string, store func([]db.HumanFileLink) error, show func()) *core.FileLinkOffer {
	links := filelink.Find(body)
	paths, over := filelink.Paths(links, filelink.MaxPaths)
	if len(paths) == 0 {
		return nil
	}
	nonce := make([]byte, filelink.NonceBytes)
	_, _ = rand.Read(nonce)
	now := fileLinkNow()
	fileLinks.Lock()
	defer fileLinks.Unlock()
	oldest, own, owns := "", "", 0
	older := func(k, than string) bool {
		return than == "" || fileLinks.pending[k].expires.Before(fileLinks.pending[than].expires)
	}
	for k, p := range fileLinks.pending {
		if now.After(p.expires) {
			delete(fileLinks.pending, k)
			continue
		}
		if older(k, oldest) {
			oldest = k
		}
		if p.sender == sender {
			if owns++; older(k, own) {
				own = k
			}
		}
	}
	if owns >= maxPendingFileLinksPerSender {
		delete(fileLinks.pending, own)
	} else if len(fileLinks.pending) >= maxPendingFileLinks {
		delete(fileLinks.pending, oldest)
	}
	fileLinks.pending[key] = pendingFileLinks{
		sender: sender, nonce: nonce, links: links, paths: paths, expires: now.Add(fileLinkNonceTTL), store: store, show: show,
	}
	return &core.FileLinkOffer{Nonce: base64.StdEncoding.EncodeToString(nonce), Paths: paths, Over: over}
}

func notificationLinksKey(id int64) string { return strconv.FormatInt(id, 10) }

// notifyHumanSent answers a send, with the file link challenge when the body
// names files.
func notifyHumanSent(w http.ResponseWriter, id int64, sender, body string, fields map[string]any) {
	out := map[string]any{"id": id, "delivered": true}
	for k, v := range fields {
		out[k] = v
	}
	store := func(links []db.HumanFileLink) error { return db.SetHumanMessageFileLinks(id, links) }
	if offer := offerFileLinks(notificationLinksKey(id), sender, body, store, nil); offer != nil {
		out["file_links"] = offer
	}
	writeJSON(w, http.StatusOK, out)
}

// handleNotifyHumanFileProofs serves POST /v1/notify-human/file-proofs. Every
// well-formed request gets the same answer, whatever becomes of it. The nonce
// is the authority: it went to the sender of this one message, whose right to
// send was checked then.
func handleNotifyHumanFileProofs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	sender, _, ok := authedCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		ID     int64                     `json:"id"`
		Post   string                    `json:"post"` // instead of the id
		Nonce  string                    `json:"nonce"`
		Proofs map[string]filelink.Proof `json:"proofs"` // by path as written
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFileLinkProofRequestBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid proof request")
		return
	}
	nonce, _ := base64.StdEncoding.DecodeString(body.Nonce)
	key := body.Post
	if key == "" {
		key = notificationLinksKey(body.ID)
	}
	if pending, ok := takeFileLinks(key, sender, nonce); ok {
		startFileLinkCheck(key, pending, body.Proofs)
		if pending.show != nil {
			goBackground(func() {
				time.Sleep(showFileLinksAfter)
				pending.show()
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"received": true})
}

// takeFileLinks spends the challenge of a message: it works once, in time, and
// for its sender.
func takeFileLinks(key string, sender string, nonce []byte) (pendingFileLinks, bool) {
	fileLinks.Lock()
	defer fileLinks.Unlock()
	p, ok := fileLinks.pending[key]
	if !ok || p.sender != sender || !hmac.Equal(p.nonce, nonce) {
		return pendingFileLinks{}, false
	}
	delete(fileLinks.pending, key)
	return p, !fileLinkNow().After(p.expires)
}

func startFileLinkCheck(key string, p pendingFileLinks, proofs map[string]filelink.Proof) {
	fileLinks.Lock()
	defer fileLinks.Unlock()
	if fileLinks.running >= maxFileLinkChecks || fileLinks.checks[p.sender] >= maxFileLinkChecksPerSender {
		slog.Warn("file links: too many checks still running, so this message keeps plain paths", "message", key)
		return
	}
	fileLinks.running++
	fileLinks.checks[p.sender]++
	goBackground(func() {
		defer func() {
			fileLinks.Lock()
			defer fileLinks.Unlock()
			fileLinks.running--
			if fileLinks.checks[p.sender]--; fileLinks.checks[p.sender] == 0 {
				delete(fileLinks.checks, p.sender)
			}
		}()
		checkFileLinks(key, p, proofs)
	})
}

// checkFileLinks pins the files whose proof holds and stores them on the
// message or post, where the dashboard's next poll finds them.
func checkFileLinks(key string, p pendingFileLinks, proofs map[string]filelink.Proof) {
	pins := map[string]db.HumanFileLink{}
	for _, path := range p.paths {
		if pin, ok := pinFileLink(p.nonce, proofs[path]); ok {
			pins[path] = pin
		}
	}
	var out []db.HumanFileLink
	for _, l := range p.links {
		if pin, ok := pins[l.Path]; ok && len(out) < filelink.MaxLinks {
			pin.Start, pin.End, pin.Label = l.Start, l.End, l.Label
			out = append(out, pin)
		}
	}
	if len(out) == 0 {
		return
	}
	if err := p.store(out); err != nil {
		slog.Warn("file links: store failed", "message", key, "error", err)
	}
}

// pinFileLink checks one proof against the file the daemon finds at the place
// the sender resolved its path to, which is also the path the operator sees.
func pinFileLink(nonce []byte, proof filelink.Proof) (db.HumanFileLink, bool) {
	if !filelink.Clean(proof.Path) {
		return db.HumanFileLink{}, false
	}
	f, before, err := openFileLink(proof.Path)
	if err != nil {
		return db.HumanFileLink{}, false
	}
	defer func() { _ = f.Close() }()
	want, err := filelink.Prove(nonce, proof.Path, f, before.Size())
	if err != nil || !hmac.Equal([]byte(want), []byte(proof.MAC)) {
		return db.HumanFileLink{}, false
	}
	pin := db.HumanFileLink{Path: proof.Path, MediaType: fileLinkMediaType(proof.Path, f)}
	after, err := f.Stat()
	if err != nil || !pinFileInfo(&pin, before) || !fileLinkMatches(pin, after) {
		return db.HumanFileLink{}, false
	}
	return pin, true
}

// fileLinkMediaType is the type to play a file as: one of the video and audio
// containers its first bytes can confirm, never what the name claims alone.
func fileLinkMediaType(path string, f io.ReaderAt) string {
	header := make([]byte, 16)
	n, _ := f.ReadAt(header, 0)
	switch core.DeclaredMediaKind(&db.HumanMessageAttachment{Filename: filepath.Base(path)}) {
	case "video":
		return core.SniffVideoContainer(header[:n])
	case "audio":
		return core.SniffAudioContainer(header[:n])
	}
	return ""
}

// handleHumanFileLink serves GET and HEAD of
// /api/human-messages/{id}/file-links/{n}, the operator's click on the nth link
// of a message. The caller has checked the dashboard login. The path comes from
// the message, never from the request.
func handleHumanFileLink(w http.ResponseWriter, r *http.Request, messageID int64, index int) {
	if !fileLinksHere(w, r) {
		return
	}
	m, err := db.GetHumanMessage(messageID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "read message")
		return
	}
	if m == nil || index >= len(m.FileLinks) {
		writeError(w, http.StatusNotFound, "not_found", "no such file link")
		return
	}
	serveFileLink(w, r, m.FileLinks[index])
}

// fileLinksHere refuses a peer's operator, who uses this node's dashboard with their own
// rights, which do not reach this machine's files.
func fileLinksHere(w http.ResponseWriter, r *http.Request) bool {
	if forwarded, _ := r.Context().Value(remoteAuthedCtxKey{}).(bool); forwarded || requestFromPeerNode(r) {
		writeError(w, http.StatusForbidden, "not_shared", "file links work only on the node that has the file")
		return false
	}
	return true
}

// serveFileLink serves the file if it is still the one that was checked.
func serveFileLink(w http.ResponseWriter, r *http.Request, link db.HumanFileLink) {
	f, info, err := openFileLink(link.Path)
	if err != nil {
		if isGoneError(err) {
			writeError(w, http.StatusGone, "gone", "this file is gone")
		} else {
			writeError(w, http.StatusConflict, "changed", "this file changed since the message was sent")
		}
		return
	}
	defer func() { _ = f.Close() }()
	if !fileLinkMatches(link, info) {
		writeError(w, http.StatusConflict, "changed", "this file changed since the message was sent")
		return
	}
	contentType := link.MediaType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment",
		map[string]string{"filename": core.SanitizeAttachmentFilename(filepath.Base(link.Path))}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	// The pinned size bounds the read, so what is appended meanwhile is not
	// served.
	http.ServeContent(w, r, "", time.Time{}, io.NewSectionReader(f, 0, link.Size))
}

func parseHumanFileLinkPath(path string) (messageID int64, index int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(path, "/api/human-messages/"), "/")
	if len(parts) != 3 || parts[1] != "file-links" {
		return 0, 0, false
	}
	messageID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || messageID <= 0 {
		return 0, 0, false
	}
	index, err = strconv.Atoi(parts[2])
	return messageID, index, err == nil && index >= 0
}

func humanFileLinkViews(m *db.HumanMessage) []core.DashboardFileLink {
	return core.FileLinkViews(m.Body, m.FileLinks, "/api/human-messages/"+strconv.FormatInt(m.ID, 10)+"/file-links/")
}
