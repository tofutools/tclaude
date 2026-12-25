package agentd

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Files on a post (docs/chat.md). They are taken and limited as notify-human's
// files are, or from the dashboard as those of its messages. They are stored and
// cleaned up with the files of ordinary messages
// (agent_message_attachment_cleanup.go). Whoever can read the post can read them.

// chatFilesMaxBytes bounds a post with its files: as many as notify-human
// takes, and the post itself.
const chatFilesMaxBytes = maxNotifyHumanAttachmentBytes + chatBodyMaxBytes

// chatPostFiles are the files of a request to post.
type chatPostFiles struct {
	// parts are files that come with the request, behind the post itself.
	parts *multipart.Reader
	body  io.ReadCloser
	// stop ends the time limit on reading body.
	stop     func()
	timedOut *atomic.Bool
	// payload are the files of a reply that was sent as a message.
	payload []proto.AttachmentPayload
	// token names an upload of the dashboard.
	token string

	dir    string
	stored []db.ChatFile
	// kept: they are on a post now.
	kept bool
	// locked: chatFilesMu is held.
	locked bool
}

// chatFilesMu is held from the last check of the limits until the files count.
var chatFilesMu sync.Mutex

// readChatPost reads a request to post: JSON, or for one with files multipart,
// with the JSON as its first part.
func readChatPost(w http.ResponseWriter, r *http.Request, into any) (*chatPostFiles, bool) {
	files := &chatPostFiles{}
	if !isMultipart(r) {
		return files, readChatBody(w, r, into)
	}
	files.body = http.MaxBytesReader(w, r.Body, chatFilesMaxBytes)
	r.Body = files.body
	files.stop, files.timedOut = limitUploadTime(w, files.body)
	parts, err := r.MultipartReader()
	if err == nil {
		files.parts = parts
		var first *multipart.Part
		if first, err = parts.NextPart(); err == nil && first.FormName() == "post" {
			if !decodeChatBody(w, io.LimitReader(first, chatBodyMaxBytes), into) {
				files.finish()
				return files, false
			}
			return files, true
		}
	}
	files.finish()
	if files.timedOut.Load() {
		writeNotifyHumanAttachmentUploadError(w, err, true)
		return files, false
	}
	writeError(w, http.StatusBadRequest, "invalid_arg", "the first part of a post with files is the post, as JSON")
	return files, false
}

func (f *chatPostFiles) any() bool { return f.parts != nil || f.token != "" || len(f.payload) > 0 }

func (f *chatPostFiles) check(w http.ResponseWriter, by chatCaller) bool {
	refuse := ""
	switch {
	case f.token != "" && !by.operator():
		refuse = "only the dashboard sends an attachment_token"
	case f.token != "" && f.parts != nil:
		refuse = "send files or an attachment_token, not both"
	}
	if refuse != "" {
		writeError(w, http.StatusBadRequest, "attachments", refuse)
	}
	return refuse == ""
}

// store puts the files into a new folder of the store, or answers with a
// refusal.
func (f *chatPostFiles) store(w http.ResponseWriter, by chatCaller) bool {
	if f.token != "" {
		stored, dir, err := consumeOperatorAttachmentBatch(f.token)
		if err != nil {
			writeError(w, http.StatusBadRequest, "attachments", err.Error())
			return false
		}
		f.dir = dir
		for _, a := range stored {
			f.stored = append(f.stored, db.ChatFile{Filename: a.Filename, ContentType: a.ContentType, SizeBytes: a.SizeBytes, StoragePath: a.StoragePath})
		}
		return true
	}
	if len(f.payload) > 0 {
		size := int64(0)
		for _, a := range f.payload {
			size += int64(len(a.Data))
		}
		chatFilesMu.Lock()
		f.locked = true
		if err := checkChatFileQuota(by, size, len(f.payload)); err != nil {
			writeHumanMessageAttachmentQuotaError(w, err)
			return false
		}
		stored, dir, err := storeMessageAttachments(filepath.Join(operatorMessageAttachmentsBase, convops.GenerateUUID()), f.payload)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return false
		}
		f.dir = dir
		for _, a := range stored {
			f.stored = append(f.stored, db.ChatFile{Filename: a.Filename, ContentType: a.ContentType, SizeBytes: a.SizeBytes, StoragePath: a.StoragePath})
		}
		return true
	}
	if f.parts == nil {
		return true
	}
	// Room for one more, before anything is written.
	if err := checkChatFileQuota(by, 0, 1); err != nil {
		writeHumanMessageAttachmentQuotaError(w, err)
		return false
	}
	f.dir = filepath.Join(operatorMessageAttachmentsBase, convops.GenerateUUID())
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "io", "create attachment directory: "+err.Error())
		return false
	}
	received, err := receiveMultipartNotifyHumanAttachments(f.parts, f.dir)
	if err != nil {
		writeNotifyHumanAttachmentUploadError(w, err, f.timedOut.Load())
		return false
	}
	_ = syncDirectory(f.dir)
	size, used := int64(0), map[string]bool{}
	for _, a := range received {
		size += a.SizeBytes
		name := uniqueAttachmentName(a.Filename, used)
		used[name] = true
		f.stored = append(f.stored, db.ChatFile{Filename: name, ContentType: a.ContentType, SizeBytes: a.SizeBytes, StoragePath: a.StoragePath})
	}
	chatFilesMu.Lock()
	f.locked = true
	if err := checkChatFileQuota(by, size, len(received)); err != nil {
		writeHumanMessageAttachmentQuotaError(w, err)
		return false
	}
	return true
}

// checkChatFileQuota refuses files that would take the agents' files in the chat
// past the limits. They are the limits of notify-human's files, counted apart,
// so that neither fills up the other. The operator's own files do not count.
func checkChatFileQuota(by chatCaller, size int64, files int) error {
	if by.operator() {
		return nil
	}
	used, err := db.ChatFileUsage(by.ID)
	if err != nil {
		return fmt.Errorf("check attachment quota: %w", err)
	}
	return humanMessageAttachmentLimits.check(
		attachmentLimits{
			attachmentBytesPerAgent: used.AuthorBytes, attachmentBytesTotal: used.Bytes,
			attachmentFilesPerAgent: used.AuthorFiles, attachmentFilesTotal: used.Files,
		},
		attachmentLimits{
			attachmentBytesPerAgent: size, attachmentBytesTotal: size,
			attachmentFilesPerAgent: int64(files), attachmentFilesTotal: int64(files),
		})
}

// finish removes what is not needed any more: the upload once it is on a post,
// or the stored files when there is no new post.
func (f *chatPostFiles) finish() {
	if f.locked {
		f.locked = false
		chatFilesMu.Unlock()
	}
	if !f.kept && f.dir != "" {
		_ = os.RemoveAll(f.dir)
	} else if f.kept && f.token != "" {
		_ = removeDaemonStagedAttachmentBatch(filepath.Join(spawnAttachmentsBaseDir(), f.token))
	}
	if f.body != nil {
		// A sender that is still sending reads the answer only then.
		_, _ = io.Copy(io.Discard, f.body)
		f.stop()
	}
}

// removeChatFiles removes a deleted post's files. What fails here goes with the
// next cleanup.
func removeChatFiles(files []db.ChatFile) {
	for _, f := range files {
		// A message in a mailbox can have the same file.
		if used, err := db.IsMessageFile(f.StoragePath); used || err != nil {
			continue
		}
		if os.Remove(f.StoragePath) == nil {
			_ = os.Remove(filepath.Dir(f.StoragePath)) // only when empty
		}
	}
}

// chatFileAsAttachment is the file in the shape that the previews and the
// download of an attachment take.
func chatFileAsAttachment(f db.ChatFile) *db.HumanMessageAttachment {
	return &db.HumanMessageAttachment{ID: f.ID, Filename: f.Filename, ContentType: f.ContentType, SizeBytes: f.SizeBytes, StoragePath: f.StoragePath}
}

func chatFileViews(files []db.ChatFile) []*dashboardHumanMessageAttachment {
	var out []*dashboardHumanMessageAttachment
	for _, f := range files {
		view := dashboardHumanMessageAttachmentView(0, chatFileAsAttachment(f))
		view.URL = fmt.Sprintf("/v1/chat/posts/%s/files/%d", f.PostID, f.ID)
		out = append(out, view)
	}
	return out
}

// handleChatFiles lists a post's files.
func handleChatFiles(w http.ResponseWriter, r *http.Request, by chatCaller) {
	p, _, err := resolveChatPost(r, by, r.PathValue("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	files, err := db.ChatFilesOf([]*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	views := chatFileViews(files[p.ID])
	if views == nil {
		views = []*dashboardHumanMessageAttachment{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": views})
}

// handleChatFile serves one file of a post.
func handleChatFile(w http.ResponseWriter, r *http.Request, by chatCaller) {
	p, _, err := resolveChatPost(r, by, r.PathValue("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("file"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a file's id is a number")
		return
	}
	file, err := db.GetChatFile(p.ID, id)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if file == nil {
		if !p.DeletedAt.IsZero() {
			writeError(w, http.StatusGone, "attachment", "the post is deleted, and its files with it")
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "no such file on this post")
		return
	}
	f, err := os.Open(file.StoragePath)
	if err != nil {
		writeError(w, http.StatusGone, "attachment", "this file is no longer available")
		return
	}
	defer func() { _ = f.Close() }()
	serveMessageAttachmentFile(w, r, f, chatFileAsAttachment(*file))
}
