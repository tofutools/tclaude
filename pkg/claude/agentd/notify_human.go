package agentd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// humanMsgNotify is the OS-notification seam for notify-human: a desktop
// banner companion to the dashboard Messages tab. Production routes it
// through notify.SendHumanMessage (which self-gates on config and no-ops
// when disabled); flow tests swap in a recorder via
// SetHumanMessageNotifierForTest. The handler fires it through
// goBackground so a slow platform send (WSL spawns PowerShell) never
// blocks the request.
var humanMsgNotify = notify.SendHumanMessage

// humanQuestionNotify is humanMsgNotify for a message that waits on the
// operator's answer (notify.SendHumanQuestion); link is the dashboard path
// that answers it.
var humanQuestionNotify = notify.SendHumanQuestion

// notifyHumanRequest is the POST /v1/notify-human body.
type notifyHumanRequest struct {
	Body    string `json:"body"`
	Subject string `json:"subject"`
	Action  string `json:"action,omitempty"`
	notifyHumanDecision
}

type notifyHumanAttachmentMetadata struct {
	Body    string `json:"body"`
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Action  string `json:"action,omitempty"`
	notifyHumanDecision
}

// notifyHumanDecision turns a notification into a decision put to the
// operator: they pick one of Options (as buttons in the companion window
// and the Messages tab) and the pick comes back to the agent as mail.
type notifyHumanDecision struct {
	Options     []string `json:"options,omitempty"`
	Recommended int      `json:"recommended,omitempty"` // 1-based, 0 none
	// OptionAttachments pairs each option with the picture it stands for:
	// one entry per option, the 1-based place of its file among the
	// message's attachments, 0 for none.
	OptionAttachments []int `json:"option_attachments,omitempty"`
}

// checkOptionAttachments holds the pairs to the attachments that arrived.
func (d *notifyHumanDecision) checkOptionAttachments(attachments int) error {
	if len(d.OptionAttachments) == 0 {
		return nil
	}
	if len(d.OptionAttachments) != len(d.Options) {
		return fmt.Errorf("option_attachments needs one entry per option: %d options, %d entries", len(d.Options), len(d.OptionAttachments))
	}
	used := map[int]int{}
	for i, at := range d.OptionAttachments {
		if at < 0 || at > attachments {
			return fmt.Errorf("option %d names attachment %d, but the message has %d", i+1, at, attachments)
		}
		// One picture per option: a shared one would say nothing about which.
		if other, ok := used[at]; ok && at > 0 {
			return fmt.Errorf("options %d and %d name the same attachment %d", other, i+1, at)
		}
		used[at] = i + 1
	}
	return nil
}

const (
	minDecisionOptions   = 2
	maxDecisionOptions   = 6
	maxDecisionOptionLen = 120
)

// normalize trims the options and checks them: 2–6 distinct, single-line,
// at most maxDecisionOptionLen bytes each, and a recommendation in range.
func (d *notifyHumanDecision) normalize() error {
	if len(d.Options) == 0 {
		if d.Recommended != 0 {
			return fmt.Errorf("recommended needs options")
		}
		return nil
	}
	if len(d.Options) < minDecisionOptions || len(d.Options) > maxDecisionOptions {
		return fmt.Errorf("a decision takes %d to %d options, got %d", minDecisionOptions, maxDecisionOptions, len(d.Options))
	}
	seen := map[string]bool{}
	for i, o := range d.Options {
		o = strings.TrimSpace(o)
		switch {
		case o == "":
			return fmt.Errorf("option %d is empty", i+1)
		case len(o) > maxDecisionOptionLen:
			return fmt.Errorf("option %d is too long: %d bytes, max %d", i+1, len(o), maxDecisionOptionLen)
		case strings.ContainsFunc(o, decisionOptionBreaks):
			return fmt.Errorf("option %d must be a single line without control characters", i+1)
		case seen[o]:
			return fmt.Errorf("option %d repeats %q", i+1, o)
		}
		seen[o] = true
		d.Options[i] = o
	}
	if d.Recommended < 0 || d.Recommended > len(d.Options) {
		return fmt.Errorf("recommended must be between 1 and %d", len(d.Options))
	}
	return nil
}

// decisionOptionBreaks reports what would break an option's single line. The
// Unicode line and paragraph separators are not control characters.
func decisionOptionBreaks(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

// Size caps for a human notification. A notification is a short
// message, not a document — bounding it keeps one looping or
// misbehaving sender from bloating the human_messages table and the
// /api/snapshot payload (every message ships in every 2s snapshot).
const (
	maxNotifyHumanBodyLen    = 16 * 1024
	maxNotifyHumanSubjectLen = 256
)

// maxNotifyHumanRequestBytes bounds the raw POST body the daemon will
// buffer for /v1/notify-human, enforced by http.MaxBytesReader *before*
// the JSON decode. maxNotifyHumanBodyLen / maxNotifyHumanSubjectLen cap
// the *decoded* strings; this caps the *wire* bytes — so a malicious
// local agent cannot stream a multi-GB body into daemon memory before
// the decoded-length check ever runs (the actual DoS the size caps
// imply they address).
//
// JSON escaping inflates content — `"` and `\` double, and control or
// HTML-significant chars expand to a 6-byte \uXXXX — so the wire cap is
// the decoded caps times 6 plus headroom for the JSON envelope. That is
// loose enough that no legitimate body (even a maximally-escaped one) is
// rejected pre-decode, yet still orders of magnitude below the multi-GB
// range that is the real concern.
const maxNotifyHumanRequestBytes = 6*(maxNotifyHumanBodyLen+maxNotifyHumanSubjectLen) + 1024

const maxNotifyHumanAttachmentBytes = 256 << 20

const maxNotifyHumanAttachmentContentTypeBytes = 256

// maxNotifyHumanAttachmentsPerMessage bounds how many separate files one
// notification may publish. The CLI packages anything larger as a single
// archive (see notifyHumanAutoZipFileCount), so this is the daemon-side floor
// under that policy — a message stays a message, not a file browser.
const maxNotifyHumanAttachmentsPerMessage = 20

var (
	humanMessageAttachmentsMu             sync.Mutex
	humanMessageAttachmentCleanupInterval = 10 * time.Minute
	humanMessageAttachmentUploadTimeout   = 5 * time.Minute
	humanMessageAttachmentUploadSlot      = make(chan struct{}, 1)
)

// humanMessageAttachmentStartUploadTimer is a test seam around the upload's
// real timeout. The returned function preserves time.Timer.Stop semantics at
// the only level the handler needs: best-effort cancellation after io.Copy.
var humanMessageAttachmentStartUploadTimer = func(timeout time.Duration, onTimeout func()) func() {
	timer := time.AfterFunc(timeout, onTimeout)
	return func() { _ = timer.Stop() }
}

// limitUploadTime ends the reading of an upload that takes too long. Closing the
// body is not enough: that waits for a read that waits for a silent sender.
func limitUploadTime(w http.ResponseWriter, body io.Closer) (stop func(), timedOut *atomic.Bool) {
	timedOut = &atomic.Bool{}
	return humanMessageAttachmentStartUploadTimer(humanMessageAttachmentUploadTimeout, func() {
		timedOut.Store(true)
		if http.NewResponseController(w).SetReadDeadline(time.Now()) != nil {
			_ = body.Close()
		}
	}), timedOut
}

// handleNotifyHuman serves POST /v1/notify-human — the daemon side of
// `tclaude agent notify-human`. It gates via requireNotifyHumanPermission,
// then persists the message to the human_messages table, where the
// dashboard Messages tab surfaces it.
//
// from_title / group_name are snapshotted at insert (notifyHumanCaller*)
// so a later rename or deletion of the sending agent cannot blank an
// already-delivered message.
func handleNotifyHuman(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	callerConv, ok := requireNotifyHumanPermission(w, r)
	if !ok {
		return
	}
	// Cap the buffered request body before decoding — see
	// maxNotifyHumanRequestBytes. An over-cap body fails the Decode below
	// with http.MaxBytesReader's error, handled as a 400 like any other
	// malformed request.
	r.Body = http.MaxBytesReader(w, r.Body, maxNotifyHumanRequestBytes)
	var body notifyHumanRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	body.Body = strings.TrimSpace(body.Body)
	body.Subject = strings.TrimSpace(body.Subject)
	if body.Body == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "body is required")
		return
	}
	if len(body.Body) > maxNotifyHumanBodyLen {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			fmt.Sprintf("body too long: %d bytes, max %d", len(body.Body), maxNotifyHumanBodyLen))
		return
	}
	if len(body.Subject) > maxNotifyHumanSubjectLen {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			fmt.Sprintf("subject too long: %d bytes, max %d", len(body.Subject), maxNotifyHumanSubjectLen))
		return
	}
	if err := body.normalize(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	// A message without files has no pictures to pair.
	if err := body.checkOptionAttachments(0); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	if len(body.Options) > 0 && callerConv == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a decision needs an agent to send the pick back to; options are for agents")
		return
	}
	if !checkNotifyHumanAction(w, callerConv, body.Action, len(body.Options) > 0) {
		return
	}
	m, fromTitle, groupName := newHumanMessageRow(callerConv, body.Subject, body.Body, "", "", "")
	m.Options, m.Recommended, m.Action = body.Options, body.Recommended, body.Action
	id, err := db.InsertHumanMessage(m)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io",
			"failed to record message: "+err.Error())
		return
	}
	dispatchHumanFor(notify.DecisionLink(id), m.Options)(callerConv, fromTitle, groupName, body.Subject, body.Body)
	mirrorHumanMessage(id)
	notifyHumanSent(w, id, callerConv, body.Body, nil)
}

// handleNotifyHumanAttachment receives the published artifact(s) plus base64url
// JSON metadata in X-Tclaude-Notify-Metadata. Keeping metadata out of the binary
// body lets the daemon stream/cap the files and avoids exposing an agent
// filesystem path to the dashboard.
//
// Two body shapes are accepted. A raw body is one artifact named by
// metadata.name — the original single-file (and CLI-built zip) upload.
// A multipart/form-data body carries several artifacts, one per file part,
// each keeping its own filename and content type: the CLI sends a small file
// set that way so the dashboard can show — and preview — each file instead of
// one opaque export.zip.
func handleNotifyHumanAttachment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	callerConv, ok := requireNotifyHumanPermission(w, r)
	if !ok {
		return
	}
	rawMeta, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Tclaude-Notify-Metadata"))
	if err != nil || len(rawMeta) > maxNotifyHumanRequestBytes {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid attachment metadata")
		return
	}
	var meta notifyHumanAttachmentMetadata
	if err := json.Unmarshal(rawMeta, &meta); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid attachment metadata: "+err.Error())
		return
	}
	meta.Body = strings.TrimSpace(meta.Body)
	meta.Subject = strings.TrimSpace(meta.Subject)
	meta.Name = sanitizeExportFilename(meta.Name)
	if err := meta.normalize(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	if len(meta.Options) > 0 && callerConv == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a decision needs an agent to send the pick back to; options are for agents")
		return
	}
	if !checkNotifyHumanAction(w, callerConv, meta.Action, len(meta.Options) > 0) {
		return
	}
	// The body may be empty here — and only here. This route always carries at
	// least one published file, so a subject plus the attachment is already a
	// complete message; the bodiless notification is "here is the artifact,
	// this is what it is". A message with neither is still nothing to read.
	if meta.Body == "" && meta.Subject == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a body or a subject is required")
		return
	}
	if len(meta.Body) > maxNotifyHumanBodyLen {
		writeError(w, http.StatusBadRequest, "invalid_arg", "body is too long")
		return
	}
	if len(meta.Subject) > maxNotifyHumanSubjectLen {
		writeError(w, http.StatusBadRequest, "invalid_arg", "subject is too long")
		return
	}
	multipartBoundary, err := notifyHumanMultipartBoundary(r.Header.Get("Content-Type"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	var singleContentType string
	if multipartBoundary == "" {
		singleContentType, err = normalizeHumanMessageAttachmentContentType(r.Header.Get("Content-Type"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
	}
	select {
	case humanMessageAttachmentUploadSlot <- struct{}{}:
		defer func() { <-humanMessageAttachmentUploadSlot }()
	case <-r.Context().Done():
		writeError(w, http.StatusRequestTimeout, "cancelled", "attachment upload cancelled")
		return
	}
	if r.ContentLength > maxNotifyHumanAttachmentBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "attachment exceeds the 256 MiB limit")
		return
	}
	agentID, _ := db.AgentIDForConv(callerConv)
	humanMessageAttachmentsMu.Lock()
	err = checkHumanMessageAttachmentQuota(agentID, callerConv, max(r.ContentLength, 0), 1)
	humanMessageAttachmentsMu.Unlock()
	if err != nil {
		writeHumanMessageAttachmentQuotaError(w, err)
		return
	}
	incoming := humanMessageAttachmentsIncomingDir()
	if err := os.MkdirAll(incoming, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "io", "create attachment directory: "+err.Error())
		return
	}
	// One deadline and one byte budget for the whole upload, however many parts
	// it carries: a multipart body must not buy a sender extra time or bytes.
	stopUploadTimer, timedOut := limitUploadTime(w, r.Body)
	capped := http.MaxBytesReader(w, r.Body, maxNotifyHumanAttachmentBytes)
	var attachments []*db.HumanMessageAttachment
	if multipartBoundary == "" {
		attachments, err = receiveSingleNotifyHumanAttachment(capped, incoming, meta.Name, singleContentType)
	} else {
		attachments, err = receiveMultipartNotifyHumanAttachments(multipart.NewReader(capped, multipartBoundary), incoming, nil)
	}
	stopUploadTimer()
	if err != nil {
		removeStoredAttachmentFiles(attachments)
		writeNotifyHumanAttachmentUploadError(w, err, timedOut.Load())
		return
	}
	// Best-effort on platforms/filesystems that permit directory fsync. The
	// per-file sync above is mandatory; reconciliation repairs a missing or
	// truncated referenced file after a system crash if directory durability
	// lagged.
	_ = syncDirectory(incoming)
	var written int64
	for _, a := range attachments {
		written += a.SizeBytes
	}
	humanMessageAttachmentsMu.Lock()
	defer humanMessageAttachmentsMu.Unlock()
	if err := checkHumanMessageAttachmentQuota(agentID, callerConv, written, len(attachments)); err != nil {
		removeStoredAttachmentFiles(attachments)
		writeHumanMessageAttachmentQuotaError(w, err)
		return
	}
	message, fromTitle, groupName := newHumanMessageRow(callerConv, meta.Subject, meta.Body, "", "", "")
	if err := meta.checkOptionAttachments(len(attachments)); err != nil {
		removeStoredAttachmentFiles(attachments)
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	message.Options, message.Recommended, message.Action = meta.Options, meta.Recommended, meta.Action
	message.OptionAttachments = meta.OptionAttachments
	id, err := db.InsertHumanMessageWithAttachments(message, attachments)
	if err != nil {
		removeStoredAttachmentFiles(attachments)
		writeError(w, http.StatusInternalServerError, "io", "record attachment: "+err.Error())
		return
	}
	dispatchHumanFor(notify.DecisionLink(id), message.Options)(callerConv, fromTitle, groupName, meta.Subject, meta.Body)
	mirrorHumanMessage(id)
	names := make([]string, 0, len(attachments))
	for _, a := range attachments {
		names = append(names, a.Filename)
	}
	notifyHumanSent(w, id, callerConv, meta.Body, map[string]any{"attachment": names[0], "attachments": names})
}

// errBadNotifyHumanUpload marks a malformed upload — the sender's fault, so it
// answers 400 rather than being reported as a daemon failure.
var errBadNotifyHumanUpload = errors.New("malformed attachment upload")

// errTooManyNotifyHumanAttachments is the per-message file-count refusal. The
// CLI zips large sets itself, so hitting this means a sender bypassed that.
var errTooManyNotifyHumanAttachments = fmt.Errorf("%w: a message carries at most %d files"+
	" — package a larger set as one archive",
	errBadNotifyHumanUpload, maxNotifyHumanAttachmentsPerMessage)

func notifyHumanMultipartBoundary(contentType string) (string, error) {
	if strings.TrimSpace(contentType) == "" {
		return "", nil
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", fmt.Errorf("invalid content type: %w", err)
	}
	if !strings.HasPrefix(mediaType, "multipart/") {
		return "", nil
	}
	boundary := params["boundary"]
	if boundary == "" {
		return "", fmt.Errorf("multipart upload is missing its boundary")
	}
	return boundary, nil
}

func receiveSingleNotifyHumanAttachment(body io.Reader, incoming, name, contentType string) ([]*db.HumanMessageAttachment, error) {
	a, err := storeNotifyHumanAttachment(body, incoming, name, contentType, nil)
	if a == nil {
		return nil, err
	}
	return []*db.HumanMessageAttachment{a}, err
}

func receiveMultipartNotifyHumanAttachments(reader *multipart.Reader, incoming string, share func(path string, size int64) bool) ([]*db.HumanMessageAttachment, error) {
	var out []*db.HumanMessageAttachment
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// A body the daemon cannot parse is a malformed request; an
			// over-budget one still unwraps to MaxBytesError and stays a 413.
			return out, fmt.Errorf("%w: %w", errBadNotifyHumanUpload, err)
		}
		if part.FileName() == "" {
			_ = part.Close()
			continue // non-file form field: no artifact to store
		}
		if len(out) >= maxNotifyHumanAttachmentsPerMessage {
			_ = part.Close()
			return out, errTooManyNotifyHumanAttachments
		}
		contentType, err := normalizeHumanMessageAttachmentContentType(part.Header.Get("Content-Type"))
		if err != nil {
			_ = part.Close()
			return out, fmt.Errorf("%w: %w", errBadNotifyHumanUpload, err)
		}
		a, storeErr := storeNotifyHumanAttachment(part, incoming, sanitizeExportFilename(part.FileName()), contentType, share)
		_ = part.Close()
		if a != nil {
			out = append(out, a)
		}
		if storeErr != nil {
			return out, storeErr
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: it carried no files", errBadNotifyHumanUpload)
	}
	return out, nil
}

// storeNotifyHumanAttachment streams one artifact into the daemon's private
// directory and returns its (not yet committed) metadata. A non-nil attachment
// is returned even alongside an error so the caller can clean up the partial
// file it names. share, unless nil, may put a file that is stored already in the place of the
// new one, which then need not reach the disk.
func storeNotifyHumanAttachment(src io.Reader, incoming, name, declaredType string, share func(path string, size int64) bool) (*db.HumanMessageAttachment, error) {
	f, err := os.CreateTemp(incoming, "artifact-*")
	if err != nil {
		return nil, fmt.Errorf("create attachment file: %w", err)
	}
	a := &db.HumanMessageAttachment{Filename: name, ContentType: declaredType, StoragePath: f.Name()}
	if err = f.Chmod(0o600); err == nil {
		a.SizeBytes, err = io.Copy(f, src)
		if err == nil && (share == nil || !share(f.Name(), a.SizeBytes)) {
			err = f.Sync()
		}
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	return a, err
}

func removeStoredAttachmentFiles(attachments []*db.HumanMessageAttachment) {
	for _, a := range attachments {
		if a != nil && a.StoragePath != "" {
			_ = os.Remove(a.StoragePath)
		}
	}
}

func writeNotifyHumanAttachmentUploadError(w http.ResponseWriter, err error, timedOut bool) {
	if timedOut {
		writeError(w, http.StatusRequestTimeout, "timeout", "attachment upload timed out")
		return
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "attachment exceeds the 256 MiB limit")
		return
	}
	// A malformed body is the sender's error, not the daemon's — the single-body
	// path already answers 400 for the same mistakes.
	if errors.Is(err, errBadNotifyHumanUpload) {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "io", "store attachment: "+err.Error())
}

func humanMessageAttachmentsBaseDir() string {
	return filepath.Join(config.DataDir(), "human-message-files")
}

func humanMessageAttachmentsIncomingDir() string {
	return filepath.Join(humanMessageAttachmentsBaseDir(), ".incoming")
}

func normalizeHumanMessageAttachmentContentType(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "application/octet-stream"
	}
	if len(raw) > maxNotifyHumanAttachmentContentTypeBytes {
		return "", fmt.Errorf("content type too long (max %d bytes)", maxNotifyHumanAttachmentContentTypeBytes)
	}
	mediaType, params, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", fmt.Errorf("invalid content type: %w", err)
	}
	canonical := mime.FormatMediaType(mediaType, params)
	if canonical == "" || len(canonical) > maxNotifyHumanAttachmentContentTypeBytes {
		return "", fmt.Errorf("invalid content type")
	}
	return canonical, nil
}

// checkHumanMessageAttachmentQuota rejects an upload of incoming bytes spread
// over incomingFiles new rows when it would push the daemon-wide or per-sender
// storage past its limit.
func checkHumanMessageAttachmentQuota(agentID, convID string, incoming int64, incomingFiles int) error {
	totalBytes, senderBytes, totalCount, senderCount, err := db.HumanMessageAttachmentUsage(agentID, convID)
	if err != nil {
		return fmt.Errorf("check attachment quota: %w", err)
	}
	if incomingFiles < 1 {
		incomingFiles = 1
	}
	return humanMessageAttachmentLimits.check(
		attachmentLimits{
			attachmentBytesPerAgent: senderBytes, attachmentBytesTotal: totalBytes,
			attachmentFilesPerAgent: int64(senderCount), attachmentFilesTotal: int64(totalCount),
		},
		attachmentLimits{
			attachmentBytesPerAgent: incoming, attachmentBytesTotal: incoming,
			attachmentFilesPerAgent: int64(incomingFiles), attachmentFilesTotal: int64(incomingFiles),
		})
}

func writeHumanMessageAttachmentQuotaError(w http.ResponseWriter, err error) {
	var quota *attachmentQuotaError
	if errors.As(err, &quota) {
		writeError(w, http.StatusRequestEntityTooLarge, "quota", quota.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "io", err.Error())
}

func quotaWouldExceed(current, incoming, limit int64) bool {
	return incoming < 0 || current > limit-incoming
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func removeHumanMessageAttachmentPaths(paths []string) {
	humanMessageAttachmentsMu.Lock()
	defer humanMessageAttachmentsMu.Unlock()
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("human message attachment: remove failed; reconciler will retry",
				"path", path, "error", err)
		}
	}
}

// startHumanMessageAttachmentCleanup reconciles private files against the DB
// immediately at daemon startup and periodically thereafter. It recovers both
// sides of the filesystem/SQLite crash boundary: an upload that wrote bytes but
// never committed metadata, and a deletion whose post-commit Remove failed.
func startHumanMessageAttachmentCleanup(stop <-chan struct{}) {
	go func() {
		runHumanMessageAttachmentCleanup()
		ticker := time.NewTicker(humanMessageAttachmentCleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				runHumanMessageAttachmentCleanup()
			}
		}
	}()
}

func runHumanMessageAttachmentCleanup() {
	humanMessageAttachmentsMu.Lock()
	defer humanMessageAttachmentsMu.Unlock()
	attachments, err := db.ListHumanMessageAttachments()
	if err != nil {
		slog.Warn("human message attachment: reconciliation list failed", "error", err)
		return // fail closed: never delete files without an authoritative mark set
	}
	referenced := make(map[string]struct{}, len(attachments))
	for _, attachment := range attachments {
		path := filepath.Clean(attachment.StoragePath)
		info, statErr := os.Stat(path)
		valid := statErr == nil && info.Mode().IsRegular() && info.Size() == attachment.SizeBytes
		if valid {
			referenced[path] = struct{}{}
			continue
		}
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			slog.Warn("human message attachment: validate referenced file failed",
				"message", attachment.MessageID, "path", path, "error", statErr)
			referenced[path] = struct{}{} // transient error: fail closed
			continue
		}
		if err := db.DeleteHumanMessageAttachment(attachment.ID); err != nil {
			slog.Warn("human message attachment: drop broken metadata failed",
				"message", attachment.MessageID, "path", path, "error", err)
			referenced[path] = struct{}{}
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("human message attachment: remove broken file failed", "path", path, "error", err)
		}
	}
	base := humanMessageAttachmentsBaseDir()
	var dirs []string
	err = filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != base {
				dirs = append(dirs, path)
			}
			return nil
		}
		if _, ok := referenced[filepath.Clean(path)]; ok {
			return nil
		}
		if filepath.Clean(filepath.Dir(path)) == filepath.Clean(humanMessageAttachmentsIncomingDir()) {
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) < 2*humanMessageAttachmentUploadTimeout {
				return nil // an upload may still be streaming; stale crash remnants age out
			}
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("human message attachment: remove orphan failed", "path", path, "error", err)
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("human message attachment: reconciliation walk failed", "error", err)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // succeeds only when the legacy directory is empty
	}
}

// recordHumanMessage is the daemon-internal half of notify-human. Process
// obligations and escalations use it without inventing an authorization
// bypass: the permission gate remains exclusively at the external HTTP
// boundary, while trusted daemon code shares the same persistence and desktop
// notification path.
func recordHumanMessage(fromConv, subject, body string) (int64, error) {
	return recordHumanMessageWithProcess(fromConv, subject, body, "", "", "")
}

func recordHumanMessageWithProcess(fromConv, subject, body, runID, nodeID, commandID string) (int64, error) {
	id, fromTitle, groupName, err := insertHumanMessageRow(fromConv, subject, body, runID, nodeID, commandID)
	if err != nil {
		return 0, err
	}
	dispatchHumanMessageNotification(fromConv, fromTitle, groupName, subject, body)
	return id, nil
}

func insertHumanMessageRow(fromConv, subject, body, runID, nodeID, commandID string) (int64, string, string, error) {
	m, fromTitle, groupName := newHumanMessageRow(fromConv, subject, body, runID, nodeID, commandID)
	id, err := db.InsertHumanMessage(m)
	if err != nil {
		return 0, "", "", err
	}
	return id, fromTitle, groupName, nil
}

func newHumanMessageRow(fromConv, subject, body, runID, nodeID, commandID string) (*db.HumanMessage, string, string) {
	fromTitle := notifyHumanCallerTitle(fromConv)
	groupName := notifyHumanCallerGroup(fromConv)
	return &db.HumanMessage{
		FromConv:         fromConv,
		FromTitle:        fromTitle,
		GroupName:        groupName,
		Subject:          subject,
		Body:             body,
		CreatedAt:        time.Now(),
		ProcessRunID:     runID,
		ProcessNodeID:    nodeID,
		ProcessCommandID: commandID,
	}, fromTitle, groupName
}

func dispatchHumanMessageNotification(fromConv, fromTitle, groupName, subject, body string) {
	dispatchHumanNote(humanMsgNotify, fromConv, fromTitle, groupName, subject, body)
}

// dispatchHumanQuestionNotification is dispatchHumanMessageNotification for
// a message that waits on the operator's answer: a decision card, or a
// process step waiting on a person.
// link is the dashboard path its push opens: an agent's decision's form
// (notify.DecisionLink), or "" for the Messages tab (a process card, which
// the To decide queue does not hold).
func dispatchHumanQuestionNotification(link, fromConv, fromTitle, groupName, subject, body string) {
	dispatchHumanNote(func(sender, title, group, subject, body string) {
		humanQuestionNotify(link, sender, title, group, subject, body)
	}, fromConv, fromTitle, groupName, subject, body)
}

// dispatchHumanFor picks the dispatch for a message: a question when it
// offers the operator options to choose from.
func dispatchHumanFor(link string, options []string) func(fromConv, fromTitle, groupName, subject, body string) {
	if len(options) > 0 {
		return func(fromConv, fromTitle, groupName, subject, body string) {
			dispatchHumanQuestionNotification(link, fromConv, fromTitle, groupName, subject, body)
		}
	}
	return dispatchHumanMessageNotification
}

func dispatchHumanNote(send func(string, string, string, string, string), fromConv, fromTitle, groupName, subject, body string) {
	if fromConv != "" {
		forwardAwayHumanMessage(fromConv, fromTitle, subject, body)
	}
	// Also raise a desktop notification (off the request goroutine — a
	// platform send can spawn a subprocess). Self-gates on config, so this
	// is a no-op unless the human opted in. The per-agent / per-group
	// notification filters apply here too: a muted sender's ping still
	// lands in the Messages tab (with the unread badge), it just skips
	// the OS banner. Checked outside the seam so flow tests observe it.
	senderSession := notifyHumanSenderSessionID(fromConv)
	goBackground(func() {
		if fromConv != "" && !notify.AllowedForConv(fromConv) {
			return
		}
		send(senderSession, fromTitle, groupName, subject, body)
	})
}

// notifyHumanSenderSessionID resolves the caller conv-id to its tclaude
// session ID so the desktop notification can click-to-focus the sending
// agent's terminal — the OS-notification twin of the dashboard's
// per-message Focus button. Empty for the human path (callerConv == "")
// or when the sender has no recorded session; the notification still
// fires, just non-clickable.
func notifyHumanSenderSessionID(callerConv string) string {
	if callerConv == "" {
		return ""
	}
	if row, err := db.FindSessionByConvID(callerConv); err == nil && row != nil {
		return row.ID
	}
	return ""
}

// requireNotifyHumanPermission gates POST /v1/notify-human. The caller
// passes if ANY of:
//
//   - they are the human, or hold the human.notify slug (config default
//     / per-conv grant / sudo), or clear the X-Tclaude-Ask-Human popup;
//   - they own at least one group — a group owner is a trusted
//     coordinating role and gets human.notify by default, slug or not.
//
// The owner default is realised as a structural bypass at the
// permUndecided level (via requirePermissionEx), so the universal
// precedence holds: a permAllow grant passes, and an explicit deny
// override is authoritative and suppresses the owner default too — deny
// always wins, the same as every other gate. Returns (callerConvID, ok);
// callerConvID is "" for the human path. On failure the response is
// already written.
func requireNotifyHumanPermission(w http.ResponseWriter, r *http.Request) (string, bool) {
	return requirePermission(w, r, PermHumanNotify)
}

// notifyHumanCallerTitle resolves a caller conv-id to its display title
// for the message's sender attribution. Empty for the human path
// (callerConv == "") or when the conv has no resolvable title.
func notifyHumanCallerTitle(callerConv string) string {
	if callerConv == "" {
		return ""
	}
	title := agent.FreshTitle(callerConv)
	if title == agent.UnknownTitle {
		return ""
	}
	return agent.ShownTitle(title, cmp.Or(peerAgentID(callerConv), callerConv))
}

// notifyHumanCallerGroup returns one group name the caller belongs to,
// for the message's "which project" context. Empty when the caller is
// ungrouped or is the human. When the caller is in several groups the
// first is used — the attribution is a hint, not an audit.
func notifyHumanCallerGroup(callerConv string) string {
	if callerConv == "" {
		return ""
	}
	groups, err := db.ListGroupsForConv(callerConv)
	if err != nil || len(groups) == 0 {
		return ""
	}
	return groups[0].Name
}

// dashboardHumanMessage is the wire shape of one Messages-tab row in the
// dashboard snapshot.
type dashboardHumanMessage struct {
	ID        int64  `json:"id"`
	FromConv  string `json:"from_conv"`
	FromAgent string `json:"from_agent"`
	FromTitle string `json:"from_title"`
	Group     string `json:"group"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	Read      bool   `json:"read"`
	// Attachment is the first published file, kept for surfaces that show a
	// single download card; Attachments carries the full set.
	Attachment  *dashboardHumanMessageAttachment   `json:"attachment,omitempty"`
	Attachments []*dashboardHumanMessageAttachment `json:"attachments,omitempty"`
	// A decision put to the operator: its options, the agent's recommended
	// one (1-based, 0 none) and, once answered, the pick.
	Options     []string `json:"options,omitempty"`
	Recommended int      `json:"recommended,omitempty"`
	// OptionAttachments is the id of each option's picture among
	// Attachments, 0 for an option without one; absent when none has one.
	OptionAttachments []int64 `json:"option_attachments,omitempty"`
	Decision          string  `json:"decision,omitempty"`
	DecidedAt         string  `json:"decided_at,omitempty"`
	// A decision dismissed without an answer: when, by whom ("operator" or
	// "agent") and why.
	DismissedAt   string `json:"dismissed_at,omitempty"`
	DismissedBy   string `json:"dismissed_by,omitempty"`
	DismissReason string `json:"dismiss_reason,omitempty"`
	// Action is the message's one action link, a Collab surface like a
	// decision. Not offered on a peer's view of this node.
	Action *dashboardHumanMessageAction `json:"action,omitempty"`
	// FileLinks are the files on this machine the body links
	// (human_file_links.go). Never in a peer's view of this node.
	FileLinks []dashboardFileLink `json:"file_links,omitempty"`
	// ProcessRun is the run a process decision is about: a run concern's
	// card has no agent sender, the daemon answers it (process_oversight_card.go).
	ProcessRun string `json:"process_run,omitempty"`
	// ProcessCard is set on a card for what a run waits on you for
	// (process_waiting_cards.go).
	ProcessCard *dashboardProcessCard `json:"process_card,omitempty"`
}

// dashboardProcessCard is what the dashboard needs of a waiting card beyond
// its message: the options that finish a person's step as done and the
// outputs they need, which are filled in in the run instead.
type dashboardProcessCard struct {
	Outputs []string `json:"outputs,omitempty"`
	Passing []string `json:"passing,omitempty"`
}

// dashboardHumanMessageAttachment is one downloadable file on a notification.
// URL is the download route for this exact file; Previewable is the daemon's
// verdict (raster image, content-sniff confirmed) on whether the dashboard may
// render it inline instead of only offering a download. Markdown is the
// equivalent verdict for the Markdown document viewer, and Video for the
// in-dashboard video player.
type dashboardHumanMessageAttachment struct {
	ID          int64  `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
	Previewable bool   `json:"previewable,omitempty"`
	Markdown    bool   `json:"markdown,omitempty"`
	Video       bool   `json:"video,omitempty"`
	Audio       bool   `json:"audio,omitempty"`
	// Width and Height are a picture's, in a post of the chat, so that its place is there first.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
}

func dashboardHumanMessageAttachmentView(messageID int64, a *db.HumanMessageAttachment) *dashboardHumanMessageAttachment {
	if a == nil {
		return nil
	}
	return &dashboardHumanMessageAttachment{
		ID:          a.ID,
		Filename:    a.Filename,
		ContentType: a.ContentType,
		SizeBytes:   a.SizeBytes,
		URL:         humanMessageAttachmentURL(messageID, a.ID),
		Previewable: humanMessageAttachmentPreviewable(a),
		Markdown:    humanMessageAttachmentMarkdown(a),
		Video:       humanMessageAttachmentVideoType(a) != "",
		Audio:       humanMessageAttachmentAudioType(a) != "",
	}
}

// humanMessageAttachmentURL is the download route for one published file. The
// legacy /attachment route stays as an alias for a message's first file.
func humanMessageAttachmentURL(messageID, attachmentID int64) string {
	return fmt.Sprintf("/api/human-messages/%d/attachments/%d", messageID, attachmentID)
}

// humanMessageAttachmentPreviewable is deliberately decided by the daemon,
// not by the browser-facing Content-Type alone. Agents control that header;
// accepting image/* here would let a non-image payload opt into the preview
// surface. Keep this raster-only until the dashboard has an explicit safe SVG
// policy, and require the bytes to match the declared type as well.
func humanMessageAttachmentPreviewable(a *db.HumanMessageAttachment) bool {
	if a == nil {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(a.ContentType)
	if err != nil {
		return false
	}
	if _, ok := previewableHumanImageTypes[mediaType]; !ok {
		return false
	}
	cacheKey := humanMessageAttachmentPreviewCacheKey(a.StoragePath, mediaType)
	humanMessageAttachmentPreviewCache.Lock()
	previewable, ok := humanMessageAttachmentPreviewCache.entries[cacheKey]
	humanMessageAttachmentPreviewCache.Unlock()
	if ok {
		return previewable
	}

	// Attachment paths are daemon-owned and immutable after upload. Cache a
	// completed probe so the 2-second dashboard snapshot poll does not reopen
	// every historical image. A cached positive result intentionally survives
	// file cleanup: the preview then reaches the authenticated route and shows
	// its missing-file state instead of tearing the thumbnail out of the UI.
	f, err := os.Open(a.StoragePath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var header [32]byte
	n, err := io.ReadFull(f, header[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false
	}
	previewable = humanImageHeaderMatches(mediaType, header[:n])
	humanMessageAttachmentPreviewCache.Lock()
	if len(humanMessageAttachmentPreviewCache.entries) >= maxHumanMessageAttachmentPreviewCacheEntries {
		for key := range humanMessageAttachmentPreviewCache.entries {
			delete(humanMessageAttachmentPreviewCache.entries, key)
			break
		}
	}
	humanMessageAttachmentPreviewCache.entries[cacheKey] = previewable
	humanMessageAttachmentPreviewCache.Unlock()
	return previewable
}

var previewableHumanImageTypes = map[string]struct{}{
	"image/avif": {},
	"image/gif":  {},
	"image/jpeg": {},
	"image/png":  {},
	"image/webp": {},
}

// humanMessageAttachmentMarkdown is the daemon's verdict on whether the
// dashboard should offer its Markdown document viewer for this file. It is
// decided here for the same reason Previewable is: the browser-facing
// Content-Type comes from the publishing agent, so it is a claim, not evidence.
//
// The bar is lower than an image's, because the viewer treats the file as text
// either way — markdown-it parses with HTML disabled and the dashboard builds
// the document out of allowlisted elements, so a mislabelled payload renders as
// visible characters rather than as markup. What the checks below are for is
// avoiding a useless offer: a binary shown as mojibake, or a file large enough
// to lock the tab up while it renders. Either way the download stays.
func humanMessageAttachmentMarkdown(a *db.HumanMessageAttachment) bool {
	if a == nil || a.SizeBytes > maxMarkdownHumanAttachmentBytes {
		return false
	}
	if !declaresMarkdown(a) {
		return false
	}
	cacheKey := humanMessageAttachmentMarkdownCacheKey(a.StoragePath)
	humanMessageAttachmentPreviewCache.Lock()
	markdown, ok := humanMessageAttachmentPreviewCache.entries[cacheKey]
	humanMessageAttachmentPreviewCache.Unlock()
	if ok {
		return markdown
	}

	// Same caching contract as the image probe: attachment paths are
	// daemon-owned and immutable after upload, so one completed sniff serves
	// every later dashboard poll, and a cached positive survives file cleanup
	// so the viewer reaches the authenticated route and shows its own
	// missing-file state.
	f, err := os.Open(a.StoragePath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var header [512]byte
	n, err := io.ReadFull(f, header[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false
	}
	markdown = looksLikeUTF8Text(header[:n], n == len(header))
	humanMessageAttachmentPreviewCache.Lock()
	if len(humanMessageAttachmentPreviewCache.entries) >= maxHumanMessageAttachmentPreviewCacheEntries {
		for key := range humanMessageAttachmentPreviewCache.entries {
			delete(humanMessageAttachmentPreviewCache.entries, key)
			break
		}
	}
	humanMessageAttachmentPreviewCache.entries[cacheKey] = markdown
	humanMessageAttachmentPreviewCache.Unlock()
	return markdown
}

// declaresMarkdown reports whether the attachment presents itself as Markdown,
// by media type or by the extension a human reads in the filename. Either alone
// is enough: `tclaude agent notify-human` types .md as text/markdown, but a file
// published through another path can arrive as text/plain or octet-stream and
// still be the document the operator wants rendered.
func declaresMarkdown(a *db.HumanMessageAttachment) bool {
	if mediaType, _, err := mime.ParseMediaType(a.ContentType); err == nil {
		if _, ok := markdownHumanAttachmentTypes[mediaType]; ok {
			return true
		}
	}
	_, ok := markdownHumanAttachmentExtensions[strings.ToLower(filepath.Ext(a.Filename))]
	return ok
}

// looksLikeUTF8Text rejects the payloads that would render as mojibake: a NUL
// byte is the classic binary tell, and invalid UTF-8 means the browser cannot
// decode the file as the text the viewer would present. truncated says the
// sample stopped at the buffer rather than at end-of-file, in which case a
// final incomplete rune is the sample's fault, not the file's.
func looksLikeUTF8Text(sample []byte, truncated bool) bool {
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	if truncated {
		// Drop a trailing partial rune (at most 3 bytes) before validating.
		for i := 0; i < utf8.UTFMax-1 && len(sample) > 0; i++ {
			if utf8.Valid(sample) {
				return true
			}
			sample = sample[:len(sample)-1]
		}
	}
	return utf8.Valid(sample)
}

// maxMarkdownHumanAttachmentBytes bounds what the viewer will offer to parse
// and lay out in the operator's browser. A Markdown document that exceeds it is
// still downloadable; it is just not worth freezing the tab over.
const maxMarkdownHumanAttachmentBytes = 1 << 20 // 1 MiB

var markdownHumanAttachmentTypes = map[string]struct{}{
	"text/markdown":   {},
	"text/x-markdown": {},
}

var markdownHumanAttachmentExtensions = map[string]struct{}{
	".md":       {},
	".markdown": {},
	".mdown":    {},
	".mkd":      {},
	".mkdn":     {},
}

// humanMessageAttachmentVideoType is the daemon's verdict on whether the
// dashboard should offer its video player for this file, returned as the
// container's media type ("" means no). Like the image verdict it is decided
// from the bytes, not the agent-supplied Content-Type, which for a .mp4 is
// often application/octet-stream: Go's built-in extension table has no video
// entries, so the sender's type depends on the host's MIME database.
//
// Only the container is checked. Whether the browser has a decoder for the
// codec inside is something only the browser knows, so the player falls back
// to its own "can't play this" state and the download stays either way.
func humanMessageAttachmentVideoType(a *db.HumanMessageAttachment) string {
	if a == nil || !declaresVideo(a) {
		return ""
	}
	return sniffHumanMessageAttachmentHeader(a.StoragePath, "#video", sniffVideoContainer)
}

// sniffHumanMessageAttachmentHeader runs sniff over the first bytes of the
// stored file and caches the verdict under storagePath and kind, so one
// completed sniff serves every later dashboard poll (the image probe's
// caching contract).
func sniffHumanMessageAttachmentHeader(storagePath, kind string, sniff func([]byte) string) string {
	cacheKey := storagePath + "\x00" + kind
	humanMessageAttachmentVideoCache.Lock()
	verdict, ok := humanMessageAttachmentVideoCache.entries[cacheKey]
	humanMessageAttachmentVideoCache.Unlock()
	if ok {
		return verdict
	}
	f, err := os.Open(storagePath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	var header [16]byte
	n, err := io.ReadFull(f, header[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return ""
	}
	verdict = sniff(header[:n])
	humanMessageAttachmentVideoCache.Lock()
	if len(humanMessageAttachmentVideoCache.entries) >= maxHumanMessageAttachmentPreviewCacheEntries {
		for key := range humanMessageAttachmentVideoCache.entries {
			delete(humanMessageAttachmentVideoCache.entries, key)
			break
		}
	}
	humanMessageAttachmentVideoCache.entries[cacheKey] = verdict
	humanMessageAttachmentVideoCache.Unlock()
	return verdict
}

// declaresVideo reports whether the attachment presents itself as a video, by
// media type or by filename extension; either alone is enough, for the reason
// given on humanMessageAttachmentVideoType.
func declaresVideo(a *db.HumanMessageAttachment) bool {
	return declaredMediaKind(a) == "video"
}

// declaresAudio is declaresVideo for audio.
func declaresAudio(a *db.HumanMessageAttachment) bool {
	return declaredMediaKind(a) == "audio"
}

// declaredMediaKind is "video", "audio" or "": a video/ or audio/ media type
// decides first, so an audio/webm file is audio although .webm is a video
// extension, and a video/ogg one video although .ogg is an audio one; any
// other type (often application/octet-stream) leaves it to the extension.
func declaredMediaKind(a *db.HumanMessageAttachment) string {
	if mediaType, _, err := mime.ParseMediaType(a.ContentType); err == nil {
		switch {
		case strings.HasPrefix(mediaType, "video/"):
			return "video"
		case strings.HasPrefix(mediaType, "audio/"):
			return "audio"
		}
	}
	ext := strings.ToLower(filepath.Ext(a.Filename))
	if _, ok := videoHumanAttachmentExtensions[ext]; ok {
		return "video"
	}
	if _, ok := audioHumanAttachmentExtensions[ext]; ok {
		return "audio"
	}
	return ""
}

// humanMessageAttachmentAudioType is humanMessageAttachmentVideoType for the
// dashboard's audio player: the media type of the audio format the file's
// bytes start with, for a file that presents itself as audio ("" means no).
// The allowlist is the formats browsers play natively; anything else stays a
// download. As for video, only the container is checked.
func humanMessageAttachmentAudioType(a *db.HumanMessageAttachment) string {
	if a == nil || !declaresAudio(a) {
		return ""
	}
	return sniffHumanMessageAttachmentHeader(a.StoragePath, "#audio", sniffAudioContainer)
}

// humanMessageAttachmentMediaType is the type a confirmed video or audio file
// is served as, so its player gets a type it knows; "" for anything else.
func humanMessageAttachmentMediaType(a *db.HumanMessageAttachment) string {
	if videoType := humanMessageAttachmentVideoType(a); videoType != "" {
		return videoType
	}
	return humanMessageAttachmentAudioType(a)
}

var audioHumanAttachmentExtensions = map[string]struct{}{
	".aac":  {},
	".flac": {},
	".m4a":  {},
	".mp3":  {},
	".oga":  {},
	".ogg":  {},
	".opus": {},
	".wav":  {},
	".weba": {},
}

// sniffAudioContainer maps a file header to the media type of the audio
// format it starts with, or "" when it is not one browsers play natively.
func sniffAudioContainer(header []byte) string {
	switch {
	case len(header) >= 3 && bytes.Equal(header[:3], []byte("ID3")):
		return "audio/mpeg" // an MP3 opening with its ID3 tag
	case len(header) >= 2 && header[0] == 0xff && header[1]&0xe0 == 0xe0:
		// An MPEG audio frame sync. Layer bits 00 mean ADTS, raw AAC.
		if header[1]&0x06 == 0 {
			return "audio/aac"
		}
		return "audio/mpeg"
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")):
		switch string(header[8:12]) {
		case "avif", "avis", "heic", "heix", "mif1", "msf1":
			return ""
		}
		return "audio/mp4"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("OggS")):
		return "audio/ogg" // Vorbis or Opus
	case len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WAVE")):
		return "audio/wav"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("fLaC")):
		return "audio/flac"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		return "audio/webm"
	}
	return ""
}

var videoHumanAttachmentExtensions = map[string]struct{}{
	".m4v":  {},
	".mov":  {},
	".mp4":  {},
	".ogv":  {},
	".webm": {},
}

// sniffVideoContainer maps a file header to the media type of the HTML5 video
// container it starts with, or "" when it is not one the dashboard offers.
func sniffVideoContainer(header []byte) string {
	switch {
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")):
		// ISO-BMFF. The same box opens AVIF and HEIF stills, which are not
		// videos; QuickTime's own brand gets its own type.
		switch string(header[8:12]) {
		case "avif", "avis", "heic", "heix", "mif1", "msf1":
			return ""
		case "qt  ":
			return "video/quicktime"
		}
		return "video/mp4"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		// EBML: WebM, or Matroska, which Chromium plays through the same path.
		return "video/webm"
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("OggS")):
		return "video/ogg"
	}
	return ""
}

// The video verdict is a media type rather than a bool, so it keeps a cache
// of its own beside the shared boolean preview cache.
var humanMessageAttachmentVideoCache = struct {
	sync.Mutex
	entries map[string]string
}{entries: make(map[string]string)}

// humanMessageAttachmentMarkdownCacheKey shares the preview cache with the
// image probe. The discriminator cannot collide with an image key, whose second
// field is always a parsed media type.
func humanMessageAttachmentMarkdownCacheKey(storagePath string) string {
	return storagePath + "\x00#markdown"
}

const maxHumanMessageAttachmentPreviewCacheEntries = 2048

var humanMessageAttachmentPreviewCache = struct {
	sync.Mutex
	entries map[string]bool
}{entries: make(map[string]bool)}

func humanMessageAttachmentPreviewCacheKey(storagePath, mediaType string) string {
	return storagePath + "\x00" + mediaType
}

func humanImageHeaderMatches(mediaType string, header []byte) bool {
	switch mediaType {
	case "image/avif":
		// AVIF is an ISO-BMFF file. The major brand is normally at bytes 8–12;
		// accepting the compatible brand at the same position covers the common
		// avif/avis variants without treating arbitrary ftyp files as images.
		return len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")) &&
			(bytes.Equal(header[8:12], []byte("avif")) || bytes.Equal(header[8:12], []byte("avis")))
	case "image/gif":
		return len(header) >= 6 && (bytes.Equal(header[:6], []byte("GIF87a")) || bytes.Equal(header[:6], []byte("GIF89a")))
	case "image/jpeg":
		return len(header) >= 3 && header[0] == 0xff && header[1] == 0xd8 && header[2] == 0xff
	case "image/png":
		return len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	case "image/webp":
		return len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP"))
	default:
		return false
	}
}

// The polled snapshot carries every unread notification (they drive the
// attention glyphs and badges) plus the newest few, never the whole history:
// that is paged through /api/mailbox?id=human. The cap only bounds a flood
// of unread rows; messages_unread still counts all of them.
const (
	snapshotRecentHumanMessages = 20
	snapshotMaxHumanMessages    = 500
)

// buildHumanMessagesSnapshot loads the bounded human_messages slice for the
// dashboard snapshot, newest first, plus the unread count that drives the
// Messages tab badge.
func buildHumanMessagesSnapshot() ([]dashboardHumanMessage, int) {
	rows, err := db.ListUnreadAndRecentHumanMessages(snapshotRecentHumanMessages, snapshotMaxHumanMessages)
	if err != nil {
		slog.Warn("dashboard: list human messages failed", "error", err)
		// Empty (not nil) slice so the snapshot serializes [] — the
		// dashboard JS calls .map() on it directly.
		return []dashboardHumanMessage{}, 0
	}
	loaded := len(rows)
	// Decisions still waiting on the operator ride along even once read, so
	// the companion window can keep offering their buttons.
	if undecided, err := db.ListUndecidedHumanMessages(snapshotRecentHumanMessages); err == nil {
		have := make(map[int64]bool, len(rows))
		for _, m := range rows {
			have[m.ID] = true
		}
		for _, m := range undecided {
			if !have[m.ID] {
				rows = append(rows, m)
			}
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].ID > rows[j].ID })
	}
	out, unread := humanMessageViews(rows)
	if loaded == snapshotMaxHumanMessages {
		if _, all, _, err := db.HumanMessageStats(); err == nil {
			unread = all
		}
	}
	return out, unread
}

// humanMessageViews maps human_messages rows to their dashboard shape and
// counts the unread ones among them.
func humanMessageViews(rows []*db.HumanMessage) ([]dashboardHumanMessage, int) {
	// A short-lived Codex sender can notify the human before its conversation
	// index exists. Older send paths therefore snapshotted an empty from_title
	// even though the actor's spawn-time pending_name was already durable in
	// SQLite. Resolve only those blank snapshots by stable agent_id so existing
	// messages heal too; a non-empty historical snapshot remains immutable.
	// Heal pre-stable-id rows too. Replaced conversation generations remain
	// mapped to their actor in SQLite, so this restores rotation-stable
	// attribution without rewriting historical notification rows.
	agentByConv := make(map[string]string)
	for _, m := range rows {
		if m.FromAgent == "" && m.FromConv != "" {
			if _, seen := agentByConv[m.FromConv]; !seen {
				agentByConv[m.FromConv], _ = db.AgentIDForConv(m.FromConv)
			}
		}
	}

	missingTitleAgents := make([]string, 0)
	seenAgents := make(map[string]struct{})
	for _, m := range rows {
		fromAgent := m.FromAgent
		if fromAgent == "" {
			fromAgent = agentByConv[m.FromConv]
		}
		if m.FromTitle == "" && fromAgent != "" {
			if _, seen := seenAgents[fromAgent]; !seen {
				seenAgents[fromAgent] = struct{}{}
				missingTitleAgents = append(missingTitleAgents, fromAgent)
			}
		}
	}
	pendingNames, err := db.PendingNamesByAgent(missingTitleAgents)
	if err != nil {
		slog.Warn("dashboard: resolve human message sender names failed", "error", err)
		pendingNames = map[string]string{}
	}

	var processMessages []int64
	for _, m := range rows {
		if m.ProcessRunID != "" {
			processMessages = append(processMessages, m.ID)
		}
	}
	processCards, err := db.ProcessWaitingCardsForMessages(processMessages)
	if err != nil {
		slog.Warn("dashboard: load process waiting cards failed", "error", err)
		processCards = nil
	}

	actionDirs := map[string]string{}
	out := make([]dashboardHumanMessage, 0, len(rows))
	unread := 0
	for _, m := range rows {
		if !m.IsRead() {
			unread++
		}
		fromTitle := m.FromTitle
		fromAgent := m.FromAgent
		if fromAgent == "" {
			fromAgent = agentByConv[m.FromConv]
		}
		if fromTitle == "" {
			fromTitle = pendingNames[fromAgent]
		}
		view := dashboardHumanMessage{
			ID:         m.ID,
			FromConv:   m.FromConv,
			FromAgent:  fromAgent,
			FromTitle:  fromTitle,
			Group:      m.GroupName,
			Subject:    m.Subject,
			Body:       m.Body,
			CreatedAt:  m.CreatedAt.Format(time.RFC3339),
			Read:       m.IsRead(),
			Decision:   m.Decision,
			ProcessRun: m.ProcessRunID,
		}
		if len(m.Options) > 0 {
			view.Options, view.Recommended = m.Options, m.Recommended
		}
		view.Action = humanActionView(m, actionDirs)
		view.FileLinks = humanFileLinkViews(m)
		if card, ok := processCards[m.ID]; ok {
			view.ProcessCard = &dashboardProcessCard{Outputs: card.Outputs, Passing: card.Passing}
		}
		if !m.DismissedAt.IsZero() {
			view.DismissedAt = m.DismissedAt.Format(time.RFC3339)
			view.DismissedBy, view.DismissReason = m.DismissedBy, m.DismissReason
		}
		if !m.DecidedAt.IsZero() {
			view.DecidedAt = m.DecidedAt.Format(time.RFC3339)
		}
		for _, a := range m.Attachments {
			view.Attachments = append(view.Attachments, dashboardHumanMessageAttachmentView(m.ID, a))
		}
		if len(view.Attachments) > 0 {
			view.Attachment = view.Attachments[0]
		}
		if len(view.Options) > 0 {
			view.OptionAttachments = optionAttachmentIDs(m)
		}
		out = append(out, view)
	}
	return out, unread
}

// handleDashboardHumanMessageAttachment is the cookie-authenticated download
// surface. The browser receives only an attachment URL, never its daemon path.
//
// Routes:
//
//	/api/human-messages/{id}/attachments/{attachmentID}  one specific file
//	/api/human-messages/{id}/attachment                  the first file (legacy)
//	/api/human-messages/{id}/export                      the whole message (human_message_export.go)
//	/api/human-messages/{id}/file-links/{n}              a file its text links (human_file_links.go)
func handleDashboardHumanMessageAttachment(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	// HEAD is served like GET, minus the body: the dashboard's image viewer
	// preflights an attachment before deciding to display it.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET or HEAD only", http.StatusMethodNotAllowed)
		return
	}
	if messageID, ok := parseHumanMessageExportPath(r.URL.Path); ok {
		serveHumanMessageExport(w, r, messageID)
		return
	}
	if messageID, index, ok := parseHumanFileLinkPath(r.URL.Path); ok {
		handleHumanFileLink(w, r, messageID, index)
		return
	}
	messageID, attachmentID, ok := parseHumanMessageAttachmentPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	a, err := resolveHumanMessageAttachment(messageID, attachmentID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if a == nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(a.StoragePath)
	if err != nil {
		writeError(w, http.StatusGone, "missing", "this attachment is no longer available")
		return
	}
	defer func() { _ = f.Close() }()
	serveMessageAttachmentFile(w, r, f, a)
}

// parseHumanMessageAttachmentPath returns the message id and, for the explicit
// per-file route, the attachment id (0 means "the message's first attachment").
func parseHumanMessageAttachmentPath(path string) (messageID, attachmentID int64, ok bool) {
	parts := strings.Split(strings.TrimPrefix(path, "/api/human-messages/"), "/")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, 0, false
	}
	messageID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || messageID <= 0 {
		return 0, 0, false
	}
	switch {
	case len(parts) == 2 && parts[1] == "attachment":
		return messageID, 0, true
	case len(parts) == 3 && parts[1] == "attachments":
		attachmentID, err = strconv.ParseInt(parts[2], 10, 64)
		if err != nil || attachmentID <= 0 {
			return 0, 0, false
		}
		return messageID, attachmentID, true
	}
	return 0, 0, false
}

func resolveHumanMessageAttachment(messageID, attachmentID int64) (*db.HumanMessageAttachment, error) {
	if attachmentID > 0 {
		return db.GetHumanMessageAttachment(messageID, attachmentID)
	}
	attachments, err := db.ListHumanMessageAttachmentsFor(messageID)
	if err != nil || len(attachments) == 0 {
		return nil, err
	}
	return attachments[0], nil
}

// handleDashboardHumanMessagesRead serves POST /api/human-messages/read
// — sets read-state on one message ({"id": N}, optionally
// {"read": false} to mark it unread) or marks every message read
// ({"all": true}). The "read" field defaults to true when omitted, so
// existing {"id": N} callers keep marking read; {"id": N, "read": false}
// is the reader's "mark unread" opt-out. Cookie-authed (dashboard-only).
func handleDashboardHumanMessagesRead(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// The body is a tiny {"id":N} / {"all":true} envelope; cap it well
	// below anything legitimate so a stray huge POST cannot be buffered.
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		ID   int64 `json:"id"`
		All  bool  `json:"all"`
		Read *bool `json:"read"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if body.All {
		// "all" is the "mark all read" control; there's no "mark all
		// unread" affordance, so it ignores the read field.
		n, err := db.MarkAllHumanMessagesRead()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"marked": n})
		return
	}
	if body.ID <= 0 {
		http.Error(w, "id is required (or pass {\"all\":true})", http.StatusBadRequest)
		return
	}
	// read defaults to true when omitted, so {"id": N} keeps marking read;
	// {"id": N, "read": false} marks the message unread.
	read := body.Read == nil || *body.Read
	var err error
	if read {
		_, err = db.MarkHumanMessageRead(body.ID)
	} else {
		_, err = db.MarkHumanMessageUnread(body.ID)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"marked": 1})
}

// handleDashboardHumanMessagesClear serves POST /api/human-messages/clear
// — hard-deletes every message that has been marked read (the manual
// "clear read" control). Unread messages survive. Cookie-authed.
func handleDashboardHumanMessagesClear(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	n, paths, err := db.DeleteReadHumanMessagesWithAttachments()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	removeHumanMessageAttachmentPaths(paths)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
}

// handleDashboardHumanMessagesDelete serves POST /api/human-messages/delete
// — hard-deletes one message ({"id": N}) or several ({"ids": [...]}),
// read or unread. The per-message and multi-select delete controls on
// the tab, distinct from the bulk "clear read" sweep. Cookie-authed
// (dashboard-only).
func handleDashboardHumanMessagesDelete(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// A {"id":N} or {"ids":[...]} envelope — cap the body generously
	// above a "select all then delete" list but well below anything that
	// could blow up memory.
	r.Body = http.MaxBytesReader(w, r.Body, 256*1024)
	var body struct {
		ID  int64   `json:"id"`
		IDs []int64 `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if len(body.IDs) > 0 {
		n, paths, err := db.DeleteHumanMessagesWithAttachments(body.IDs)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		removeHumanMessageAttachmentPaths(paths)
		humanMessagesEnded(body.IDs, "Deleted in Messages", mirrorActorOperator)
		writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
		return
	}
	if body.ID <= 0 {
		http.Error(w, "id or ids is required", http.StatusBadRequest)
		return
	}
	n, paths, err := db.DeleteHumanMessagesWithAttachments([]int64{body.ID})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	removeHumanMessageAttachmentPaths(paths)
	humanMessagesEnded([]int64{body.ID}, "Deleted in Messages", mirrorActorOperator)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
}

// replySubjectFor derives the subject of an operator reply from the
// subject of the notification being answered. A notify-human ping often
// carries no subject, so we fall back to a line that identifies both the
// speaker and the notification being answered; when there is one we prefix
// "Re: " (bounded so a long original can't blow past the inbox subject cap).
func replySubjectFor(orig string, originalMessageID int64) string {
	orig = strings.TrimSpace(orig)
	if orig == "" {
		return fmt.Sprintf("Reply from the human operator to original message #%d", originalMessageID)
	}
	// Bound the echoed subject. Truncate on a RUNE boundary — a byte slice
	// could split a multi-byte character and leave invalid UTF-8 in the
	// subject (the original is capped in bytes, so a long unicode subject
	// can reach here).
	const maxRe = 200
	if r := []rune(orig); len(r) > maxRe {
		orig = string(r[:maxRe]) + "…"
	}
	return "Re: " + orig
}

// handleDashboardHumanMessagesReply serves POST /api/human-messages/reply
// — the operator's answer to a `notify-human` ping, sent back to the
// agent that raised it. Body: {"id": N, "body": "...", "attachment_token":
// "..."} where id is the human_messages row being replied to and the optional
// token names a daemon-staged browser upload batch.
//
// The reply target is resolved AUTHORITATIVELY from the stored row (the
// browser passes only the message id + text), so a reply can only route
// to the notification's real sender. It is delivered as a sender-less
// operator message — the same universal-inbox transport the dashboard's
// self-reincarnate request uses (FromConv ""). The async dispatcher owns
// readiness and retries; the mail UI renders a sender-less row as the
// human/operator, which is exactly what this is.
//
// The operator asked that a reply be BLOCKED when the agent is offline —
// an offline agent has no live session, and answering a question into the
// void reads as delivered when it isn't. So this gates on a live tmux
// session and rejects (409) when the target is offline; the dashboard
// disables Send and shows the same reason, but the gate is enforced here
// too so a stale snapshot (agent went offline between poll and click)
// still can't slip a reply through. Cookie-authed (dashboard-only).
func handleDashboardHumanMessagesReply(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	serveHumanMessagesReply(w, r)
}

// serveHumanMessagesReply is the reply core shared by the local dashboard and
// an unrestricted peer's human-inbox answer route (peer_human_inbox.go).
func serveHumanMessagesReply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// The reply body is capped exactly like a notify-human message — same
	// inbox, same reason to bound it. Cap the wire bytes before decode.
	r.Body = http.MaxBytesReader(w, r.Body, maxNotifyHumanRequestBytes)
	var body humanMessageReply
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	out, fail := replyHumanMessage(r.Context(), body)
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// humanMessageReply is an operator reply to a notify-human message: id is
// the human_messages row, and the optional token names a daemon-staged
// browser upload batch.
type humanMessageReply struct {
	ID              int64  `json:"id"`
	Body            string `json:"body"`
	AttachmentToken string `json:"attachment_token"`
	// Choice answers a decision: the 1-based option the operator
	// picked. Body is then an optional note to go with it.
	Choice int `json:"choice"`
}

// humanReplyFailure is why a reply was refused; write sends it.
type humanReplyFailure struct {
	status    int
	code, msg string
	// queueFull, when set, is the agent's full inbox (writeQueueFull).
	queueFull *db.AgentMessageQueueFullError
	target    string
}

func (f *humanReplyFailure) write(w http.ResponseWriter) {
	if f.queueFull != nil {
		writeQueueFull(w, f.target, f.queueFull)
		return
	}
	writeError(w, f.status, f.code, f.msg)
}

func replyFail(status int, code, msg string) *humanReplyFailure {
	return &humanReplyFailure{status: status, code: code, msg: msg}
}

// replyHumanMessage sends the operator's reply (or decision) to the agent
// that raised a notify-human message, and records it on the board when the
// message is mirrored there (taskboard_mirror.go). The Messages tab, a
// peer's human inbox and the board's Answer all reply through it.
func replyHumanMessage(ctx context.Context, body humanMessageReply) (map[string]any, *humanReplyFailure) {
	body.Body = strings.TrimSpace(body.Body)
	if body.ID <= 0 {
		return nil, replyFail(http.StatusBadRequest, "invalid_arg", "id is required")
	}
	if body.Body == "" && body.AttachmentToken == "" && body.Choice == 0 {
		return nil, replyFail(http.StatusBadRequest, "invalid_arg", "reply body or attachment is required")
	}
	if len(body.Body) > maxNotifyHumanBodyLen {
		return nil, replyFail(http.StatusBadRequest, "invalid_arg",
			fmt.Sprintf("body too long: %d bytes, max %d", len(body.Body), maxNotifyHumanBodyLen))
	}
	orig, err := db.GetHumanMessage(body.ID)
	if err != nil {
		return nil, replyFail(http.StatusInternalServerError, "io", "load message: "+err.Error())
	}
	if orig == nil {
		return nil, replyFail(http.StatusNotFound, "not_found",
			fmt.Sprintf("no human message #%d to reply to", body.ID))
	}
	decision := ""
	if body.Choice != 0 {
		switch {
		case len(orig.Options) == 0:
			return nil, replyFail(http.StatusBadRequest, "invalid_arg", "this notification is not a decision")
		case body.Choice < 1 || body.Choice > len(orig.Options):
			return nil, replyFail(http.StatusBadRequest, "invalid_arg", fmt.Sprintf("choice must be between 1 and %d", len(orig.Options)))
		case orig.Decision != "":
			return nil, replyFail(http.StatusConflict, "decided", "already decided: "+orig.Decision)
		case !orig.DismissedAt.IsZero():
			return nil, replyFail(http.StatusConflict, "dismissed", "this decision was dismissed")
		}
		decision = orig.Options[body.Choice-1]
	}
	// A run concern's card is answered by the daemon, not mailed to a sender.
	if concern, ok, err := db.GetProcessRunConcernForHumanMessage(orig.ID); err != nil {
		return nil, replyFail(http.StatusInternalServerError, "io", "load concern: "+err.Error())
	} else if ok {
		return answerProcessConcernCard(orig, concern, decision, body)
	}
	// So is a proposed run amendment's.
	if amendment, ok, err := db.GetProcessRunAmendmentForHumanMessage(orig.ID); err != nil {
		return nil, replyFail(http.StatusInternalServerError, "io", "load amendment: "+err.Error())
	} else if ok {
		return answerProcessAmendmentCard(orig, amendment, decision, body)
	}
	// So is a card for what a run waits on the operator for.
	if card, ok, err := db.GetProcessWaitingCardForHumanMessage(orig.ID); err != nil {
		return nil, replyFail(http.StatusInternalServerError, "io", "load process card: "+err.Error())
	} else if ok {
		return answerProcessWaitingCard(orig, card, decision, body)
	}
	if orig.ProcessCommandID != "" {
		if body.AttachmentToken != "" {
			return nil, replyFail(http.StatusBadRequest, "invalid_arg", "attachments are not supported for process replies")
		}
		// The replacement-engine seam is deliberately nil-capable even though
		// its temporary no-engine stub below always returns an error.
		if err := resolveProcessHumanMessage(ctx, orig, body.Body); err != nil { //nolint:staticcheck
			return nil, replyFail(http.StatusConflict, "process_resolve", err.Error())
		}
		if _, err := db.MarkHumanMessageRead(body.ID); err != nil {
			slog.Warn("reply: mark process obligation message read failed", "id", body.ID, "error", err)
		}
		return map[string]any{"resolved": true, "run_id": orig.ProcessRunID, "node_id": orig.ProcessNodeID}, nil
	}
	// Resolve who to reply to. Lead with the stable agent_id (rotation-immune
	// across reincarnation), falling back to the raw from_conv for old rows /
	// a sender that never became an actor. ResolveSelector then walks any
	// succession chain forward, so the reply reaches the live generation.
	selector := orig.FromAgent
	if selector == "" {
		selector = orig.FromConv
	}
	if selector == "" {
		return nil, replyFail(http.StatusConflict, "no_sender", "this notification has no sender to reply to")
	}
	res, _, err := agent.ResolveSelector(selector)
	if err != nil || res == nil || res.ConvID == "" {
		return nil, replyFail(http.StatusConflict, "unresolved", "cannot resolve the sending agent — it may have been deleted")
	}
	target := res.ConvID
	// Online gate — the reply is blocked when the target has no live tmux
	// session (see the doc comment). One tmux ls; a map lookup against it. A
	// failed enumeration fails closed (treated as offline) — but log it, so an
	// actual tmux/exec failure is diagnosable rather than masquerading as a
	// plain "agent offline" 409 the operator can't tell apart.
	aliveSessions, err := session.LiveTmuxSessions()
	if err != nil {
		slog.Warn("reply: enumerate live tmux sessions failed; treating target as offline", "error", err)
	}
	// A decision is durable: the pick is queued for an offline agent and
	// delivered when it resumes, so the operator can answer at any time.
	if decision == "" && !isConvOnlineIn(target, aliveSessions) {
		return nil, replyFail(http.StatusConflict, "offline", "the agent is offline — it has no live session to receive a reply")
	}
	attachments, durableDir, err := consumeOperatorAttachmentBatch(body.AttachmentToken)
	if err != nil {
		return nil, replyFail(http.StatusBadRequest, "attachments", err.Error())
	}
	replyBody := body.Body
	if decision != "" {
		replyBody = decisionReplyBody(orig, decision, body.Body)
	}
	if replyBody == "" && len(attachments) == 0 {
		if durableDir != "" {
			_ = os.RemoveAll(durableDir)
		}
		return nil, replyFail(http.StatusBadRequest, "invalid_arg", "reply body or attachment is required")
	}
	// A decision is claimed before its mail is queued: only the first pick
	// counts, so two clicks racing from two views cannot both reach the agent.
	if decision != "" {
		claimed, err := db.DecideHumanMessage(body.ID, decision)
		if err != nil || !claimed {
			if durableDir != "" {
				_ = os.RemoveAll(durableDir)
			}
			if err != nil {
				return nil, replyFail(http.StatusInternalServerError, "io", "record decision: "+err.Error())
			}
			return nil, replyFail(http.StatusConflict, "decided", "this decision has already been answered or dismissed")
		}
	}
	// Deliver as a sender-less operator message on the universal inbox.
	// The async worker owns readiness/hold checks, retries, and consumption.
	id, pending, err := queueRegularAgentMessageWithAttachments(&db.AgentMessage{
		GroupID:          0,
		FromConv:         "",
		ToConv:           target,
		Subject:          replySubjectFor(orig.Subject, orig.ID),
		Body:             replyBody,
		ToRecipients:     []string{target},
		OperatorAuthored: true,
	}, attachments)
	if err != nil {
		if durableDir != "" {
			_ = os.RemoveAll(durableDir)
		}
		if decision != "" {
			if err := db.UndecideHumanMessage(body.ID); err != nil {
				slog.Warn("reply: release decision after failed delivery", "id", body.ID, "error", err)
			}
			// The claim marked it read; orig was loaded before that.
			if !orig.IsRead() {
				if _, err := db.MarkHumanMessageUnread(body.ID); err != nil {
					slog.Warn("reply: restore unread after failed delivery", "id", body.ID, "error", err)
				}
			}
		}
		if full, ok := agentMessageQueueFull(err); ok {
			return nil, &humanReplyFailure{queueFull: full, target: target}
		}
		return nil, replyFail(http.StatusInternalServerError, "io", "queue reply: "+err.Error())
	}
	if body.AttachmentToken != "" {
		_ = removeDaemonStagedAttachmentBatch(
			filepath.Join(spawnAttachmentsBaseDir(), body.AttachmentToken),
		)
	}
	// Replying means the operator has handled this notification — mark the
	// original read (idempotent). Merely opening the reader deliberately does
	// NOT mark read, so for a replied-to notification this is usually the write
	// that clears it. Best-effort: a failure here must not fail the delivered
	// reply.
	if _, err := db.MarkHumanMessageRead(body.ID); err != nil {
		slog.Warn("reply: mark original human message read failed", "id", body.ID, "error", err)
	}
	humanMessageAnswered(orig, body.Choice, body.Body)
	return map[string]any{
		"message_id":  id,
		"conv_id":     target,
		"queued":      true,
		"pending":     pending,
		"attachments": attachments,
	}, nil
}

// decisionReplyBody is the mail an agent gets when the operator answers its
// decision: the pick first, so it reads at a glance, then the question it
// answers and the operator's note.
func decisionReplyBody(orig *db.HumanMessage, decision, note string) string {
	question := orig.Subject
	if question == "" {
		question, _, _ = strings.Cut(orig.Body, "\n")
	}
	if r := []rune(question); len(r) > 200 {
		question = string(r[:200]) + "…"
	}
	out := fmt.Sprintf("Decision: %s\n\n(the operator's answer to your notification #%d: %s)", decision, orig.ID, question)
	if note != "" {
		out += "\n\nNote from the operator: " + note
	}
	return out
}

func resolveProcessHumanMessage(_ context.Context, _ *db.HumanMessage, _ string) error { //nolint:staticcheck // Temporary stub intentionally always errors behind the nil-capable seam.
	// Retain process command metadata for the replacement engine, but never
	// feed a reply into the removed filesystem runtime. Old obligation rows are
	// inert until a new engine explicitly adopts a migration policy.
	return fmt.Errorf("process runtime is temporarily unavailable: no engine is installed")
}

// optionAttachmentIDs turns a decision's option pairs, stored as places among
// its attachments, into the attachments' ids, or nil when no option has a
// picture (or its file is gone).
func optionAttachmentIDs(m *db.HumanMessage) []int64 {
	var out []int64
	for i, at := range m.OptionAttachments {
		if i >= len(m.Options) {
			break
		}
		// By the file's upload place, not its index: a file whose row was
		// dropped leaves its option without a picture and moves no other.
		k := slices.IndexFunc(m.Attachments, func(a *db.HumanMessageAttachment) bool { return a.Seq == at-1 })
		if at < 1 || k < 0 {
			continue
		}
		if out == nil {
			out = make([]int64, len(m.Options))
		}
		out[i] = m.Attachments[k].ID
	}
	return out
}
