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
	"unicode/utf16"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/filelink"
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
	// A check on a dead disk may never return. It keeps its slot, and these
	// bound how many can pile up, in all and for one sender.
	maxFileLinkChecks          = 16
	maxFileLinkChecksPerSender = 4

	maxFileLinkProofRequestBytes = filelink.MaxPaths*2*6*(1024+256) + 4096
)

// fileLinkOffer is the challenge in a send's answer. It depends on the text
// alone.
type fileLinkOffer struct {
	Nonce string   `json:"nonce"`
	Paths []string `json:"paths"`
	// Over are the paths past the limit, which stay plain text.
	Over []string `json:"over,omitempty"`
}

type pendingFileLinks struct {
	sender  string
	nonce   []byte
	links   []filelink.Link
	paths   []string
	expires time.Time
}

var fileLinks = struct {
	sync.Mutex
	pending map[int64]pendingFileLinks // by message id
	checks  map[string]int             // running, by sender
	running int
}{pending: map[int64]pendingFileLinks{}, checks: map[string]int{}}

// fileLinkNow is the clock of the nonce's expiry, a seam for tests.
var fileLinkNow = time.Now

// openFileLink opens a file for a check or a download, a seam for tests.
var openFileLink = openPinnedPath

// offerFileLinks starts the check of the files body names, or returns nil when
// it names none.
func offerFileLinks(messageID int64, sender, body string) *fileLinkOffer {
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
	oldest := messageID
	for id, p := range fileLinks.pending {
		if now.After(p.expires) {
			delete(fileLinks.pending, id)
		} else {
			oldest = min(oldest, id)
		}
	}
	if len(fileLinks.pending) >= maxPendingFileLinks {
		delete(fileLinks.pending, oldest)
	}
	fileLinks.pending[messageID] = pendingFileLinks{
		sender: sender, nonce: nonce, links: links, paths: paths, expires: now.Add(fileLinkNonceTTL),
	}
	return &fileLinkOffer{Nonce: base64.StdEncoding.EncodeToString(nonce), Paths: paths, Over: over}
}

// notifyHumanSent answers a send, with the file link challenge when the body
// names files.
func notifyHumanSent(w http.ResponseWriter, id int64, sender, body string, fields map[string]any) {
	out := map[string]any{"id": id, "delivered": true}
	for k, v := range fields {
		out[k] = v
	}
	if offer := offerFileLinks(id, sender, body); offer != nil {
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
		Nonce  string                    `json:"nonce"`
		Proofs map[string]filelink.Proof `json:"proofs"` // by path as written
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFileLinkProofRequestBytes)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid proof request")
		return
	}
	nonce, _ := base64.StdEncoding.DecodeString(body.Nonce)
	if pending, ok := takeFileLinks(body.ID, sender, nonce); ok {
		startFileLinkCheck(body.ID, pending, body.Proofs)
	}
	writeJSON(w, http.StatusOK, map[string]any{"received": true})
}

// takeFileLinks spends the challenge of a message: it works once, in time, and
// for its sender.
func takeFileLinks(id int64, sender string, nonce []byte) (pendingFileLinks, bool) {
	fileLinks.Lock()
	defer fileLinks.Unlock()
	p, ok := fileLinks.pending[id]
	if !ok || p.sender != sender || !hmac.Equal(p.nonce, nonce) {
		return pendingFileLinks{}, false
	}
	delete(fileLinks.pending, id)
	return p, !fileLinkNow().After(p.expires)
}

func startFileLinkCheck(id int64, p pendingFileLinks, proofs map[string]filelink.Proof) {
	fileLinks.Lock()
	defer fileLinks.Unlock()
	if fileLinks.running >= maxFileLinkChecks || fileLinks.checks[p.sender] >= maxFileLinkChecksPerSender {
		slog.Warn("file links: too many checks still running, so this message keeps plain paths", "message", id)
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
		checkFileLinks(id, p, proofs)
	})
}

// checkFileLinks pins the files whose proof holds and stores them on the
// message, where the dashboard's next poll finds them.
func checkFileLinks(id int64, p pendingFileLinks, proofs map[string]filelink.Proof) {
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
	if err := db.SetHumanMessageFileLinks(id, out); err != nil {
		slog.Warn("file links: store failed", "message", id, "error", err)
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
	switch declaredMediaKind(&db.HumanMessageAttachment{Filename: filepath.Base(path)}) {
	case "video":
		return sniffVideoContainer(header[:n])
	case "audio":
		return sniffAudioContainer(header[:n])
	}
	return ""
}

// handleHumanFileLink serves GET and HEAD of
// /api/human-messages/{id}/file-links/{n}, the operator's click on the nth link
// of a message. The caller has checked the dashboard login. The path comes from
// the message, never from the request.
func handleHumanFileLink(w http.ResponseWriter, r *http.Request, messageID int64, index int) {
	// A peer's operator uses this node's dashboard with their own rights,
	// which do not reach this machine's files.
	if forwarded, _ := r.Context().Value(remoteAuthedCtxKey{}).(bool); forwarded {
		writeError(w, http.StatusForbidden, "not_shared", "file links work only on the node that has the file")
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
	link := m.FileLinks[index]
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
		map[string]string{"filename": sanitizeAttachmentFilename(filepath.Base(link.Path))}))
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

// dashboardFileLink is one file link as the dashboard draws it. Start and End
// count UTF-16 units, as a JavaScript string does.
type dashboardFileLink struct {
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Label       string `json:"label,omitempty"`
	Path        string `json:"path"`
	Filename    string `json:"filename"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
	ContentType string `json:"content_type,omitempty"`
	Video       bool   `json:"video,omitempty"`
	Audio       bool   `json:"audio,omitempty"`
}

func humanFileLinkViews(m *db.HumanMessage) []dashboardFileLink {
	var out []dashboardFileLink
	units, at := 0, 0
	advance := func(to int) int {
		for _, r := range m.Body[at:to] {
			units += utf16.RuneLen(r)
		}
		at = to
		return units
	}
	for i, l := range m.FileLinks {
		if l.Start < at || l.End < l.Start || l.End > len(m.Body) {
			break
		}
		out = append(out, dashboardFileLink{
			Start: advance(l.Start), End: advance(l.End), Label: l.Label,
			Path: l.Path, Filename: filepath.Base(l.Path), SizeBytes: l.Size,
			URL:         "/api/human-messages/" + strconv.FormatInt(m.ID, 10) + "/file-links/" + strconv.Itoa(i),
			ContentType: l.MediaType,
			Video:       strings.HasPrefix(l.MediaType, "video/"),
			Audio:       strings.HasPrefix(l.MediaType, "audio/"),
		})
	}
	return out
}
