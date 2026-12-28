package chat

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Files on a post (docs/chat-reference.md). They are taken and limited as notify-human's
// files are, or from the dashboard as those of its messages. They are stored and
// cleaned up with the files of ordinary messages
// (agent_message_attachment_cleanup.go). Whoever can read the post can read them.

// chatFilesMaxBytes bounds a post with its files: as many as notify-human
// takes, and the post itself.
const chatFilesMaxBytes = core.MaxNotifyHumanAttachmentBytes + core.ChatBodyMaxBytes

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
	// copies are the recipients beyond the first. Each has a name of its own for the files, which
	// counts; the bytes are there once.
	copies int
	// announced is about how much the request says that it brings, at least.
	announced int64
	// token names an upload of the dashboard.
	token string
	// staged are files of such uploads, each with its path (daemonStaged). They stay there.
	staged []string
	// sent are files of another machine's post, which came before it.
	sent []chatFileOffer
	// used are the staged ones of these.
	used []string

	dir    string
	stored []db.ChatFile
	// kept: they are on a post now.
	kept bool
	// locked: chatFilesMu is held.
	locked bool
}

// readChatPost reads a request to post: JSON, or for one with files multipart,
// with the JSON as its first part.
func readChatPost(w http.ResponseWriter, r *http.Request, into any) (*chatPostFiles, bool) {
	if !core.IsMultipart(r) {
		return &chatPostFiles{}, readChatBody(w, r, into)
	}
	return readWithFiles(w, r, "post", func(first io.Reader) bool { return decodeChatBody(w, first, into) })
}

// readWithFiles reads the first part of a request with files, of that name. The files are read
// by store.
func readWithFiles(w http.ResponseWriter, r *http.Request, name string, decode func(first io.Reader) bool) (*chatPostFiles, bool) {
	files := &chatPostFiles{announced: max(0, r.ContentLength-core.ChatBodyMaxBytes-(64<<10))}
	files.body = http.MaxBytesReader(w, r.Body, chatFilesMaxBytes)
	r.Body = files.body
	files.stop, files.timedOut = core.LimitUploadTime(w, files.body)
	parts, err := r.MultipartReader()
	if err == nil {
		files.parts = parts
		var first *multipart.Part
		if first, err = parts.NextPart(); err == nil && first.FormName() == name {
			if !decode(io.LimitReader(first, core.ChatBodyMaxBytes)) {
				files.finish()
				return files, false
			}
			return files, true
		}
	}
	files.finish()
	if files.timedOut.Load() {
		core.WriteNotifyHumanAttachmentUploadError(w, err, true)
		return files, false
	}
	core.WriteError(w, http.StatusBadRequest, "invalid_arg", "the first part of a request with files is the "+name+", as JSON")
	return files, false
}

func (f *chatPostFiles) any() bool {
	return f.parts != nil || f.token != "" || len(f.payload) > 0 || len(f.staged) > 0 || len(f.sent) > 0
}

func (f *chatPostFiles) check(w http.ResponseWriter, by chatseam.Caller) bool {
	refuse := ""
	switch {
	case f.token != "" && !by.Operator():
		refuse = "only the dashboard sends an attachment_token"
	case f.token != "" && f.parts != nil:
		refuse = "send files or an attachment_token, not both"
	}
	if refuse != "" {
		core.WriteError(w, http.StatusBadRequest, "attachments", refuse)
	}
	return refuse == ""
}

// store puts the files into a new folder of the store, or answers with a
// refusal.
func (f *chatPostFiles) store(w http.ResponseWriter, by chatseam.Caller) bool {
	if len(f.payload) > 0 && f.parts != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send files as attachments or behind the message, not both")
		return false
	}
	if f.token != "" {
		stored, dir, err := need.Files.Consume(f.token)
		if err != nil {
			core.WriteError(w, http.StatusBadRequest, "attachments", err.Error())
			return false
		}
		f.dir = dir
		for _, a := range stored {
			f.stored = append(f.stored, db.ChatFile{Filename: a.Filename, ContentType: a.ContentType, SizeBytes: a.SizeBytes, StoragePath: a.StoragePath})
		}
		return true
	}
	if len(f.sent) > 0 {
		return f.storeSent(w, by)
	}
	if len(f.staged) > 0 {
		if err := f.storeStaged(); err != nil {
			core.WriteError(w, http.StatusBadRequest, "attachments", err.Error())
			return false
		}
		return true
	}
	if len(f.payload) > 0 {
		stored, dir, err := need.Files.StoreInline(filepath.Join(core.OperatorMessageAttachmentsBase, convops.GenerateUUID()), f.payload)
		if err != nil {
			core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
			return false
		}
		f.dir = dir
		for _, a := range stored {
			f.stored = append(f.stored, db.ChatFile{Filename: a.Filename, ContentType: a.ContentType, SizeBytes: a.SizeBytes, StoragePath: a.StoragePath})
		}
		return f.countStored(w, by)
	}
	if f.parts == nil {
		return true
	}
	// Room for what is announced, before anything is written.
	if err := checkMessageFileQuota(by, nil, f.announced, 1); err != nil {
		core.WriteHumanMessageAttachmentQuotaError(w, err)
		return false
	}
	f.dir = filepath.Join(core.OperatorMessageAttachmentsBase, convops.GenerateUUID())
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", "create attachment directory: "+err.Error())
		return false
	}
	received, err := need.Files.Receive(f.parts, f.dir)
	if err != nil {
		core.WriteNotifyHumanAttachmentUploadError(w, err, f.timedOut.Load())
		return false
	}
	_ = core.SyncDirectory(f.dir)
	used := map[string]bool{}
	for _, a := range received {
		name := core.UniqueAttachmentName(a.Filename, used)
		used[name] = true
		f.stored = append(f.stored, db.ChatFile{Filename: name, ContentType: a.ContentType, SizeBytes: a.SizeBytes, StoragePath: a.StoragePath})
	}
	return f.countStored(w, by)
}

// countStored checks the limits with the files that are stored now, for every recipient, and
// holds them until the files are sent (chatFilesMu).
func (f *chatPostFiles) countStored(w http.ResponseWriter, by chatseam.Caller) bool {
	core.ChatFilesMu.Lock()
	f.locked = true
	var paths []string
	for _, s := range f.stored {
		paths = append(paths, s.StoragePath)
	}
	if err := checkMessageFileQuota(by, paths, 0, len(paths)*(1+f.copies)); err != nil {
		core.WriteHumanMessageAttachmentQuotaError(w, err)
		return false
	}
	return true
}

// daemonStaged reports whether all the paths are files that the dashboard uploaded. The daemon
// reads no others: whoever starts an agent can name any path.
func daemonStaged(paths []string) bool {
	for _, path := range paths {
		if _, issued := need.Files.Staged(path); !issued {
			return false
		}
	}
	return len(paths) > 0
}

// storeStaged copies staged into a new folder of the store.
func (f *chatPostFiles) storeStaged() error {
	base, err := filepath.EvalSymlinks(core.SpawnAttachmentsBaseDir())
	if err != nil {
		return fmt.Errorf("resolve the folder of uploads: %w", err)
	}
	f.dir = filepath.Join(core.OperatorMessageAttachmentsBase, convops.GenerateUUID())
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return fmt.Errorf("create attachment directory: %w", err)
	}
	total, used := int64(0), map[string]bool{}
	for _, path := range f.staged {
		name := core.UniqueAttachmentName(core.SanitizeAttachmentFilename(filepath.Base(path)), used)
		used[name] = true
		file := db.ChatFile{Filename: name, StoragePath: filepath.Join(f.dir, name),
			ContentType: cmp.Or(mime.TypeByExtension(filepath.Ext(name)), "application/octet-stream")}
		if file.SizeBytes, err = copyStagedFile(base, path, file.StoragePath); err != nil {
			return fmt.Errorf("attachment %q: %w", name, err)
		}
		if total += file.SizeBytes; total > core.SpawnAttachmentMaxTotalBytes {
			return errors.New("the attachments are larger than the limit")
		}
		core.ShareStoredFile(file.StoragePath, file.SizeBytes)
		f.stored = append(f.stored, file)
	}
	return nil
}

func copyStagedFile(base, path, to string) (int64, error) {
	in, err := need.Files.OpenStaged(base, path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	size, err := io.Copy(out, io.LimitReader(in, core.SpawnAttachmentMaxFileBytes+1))
	if err = errors.Join(err, out.Close()); err == nil && size > core.SpawnAttachmentMaxFileBytes {
		err = errors.New("larger than the limit")
	}
	return size, err
}

// checkMessageFileQuota refuses files that would take the agents' files in messages and in the
// chat past the limits: the new ones at paths, or announced bytes that are not there yet. Bytes
// count once however often a file was sent, files with each message. They are the limits of
// notify-human's files, counted apart, so that neither fills up the other. The operator's own
// files do not count. What is there already stays, also when it is more than the limit.
func checkMessageFileQuota(by chatseam.Caller, paths []string, announced int64, files int) error {
	if by.Operator() {
		return nil
	}
	sent, err := db.MessageFilesOfAgents(by.ID)
	if err != nil {
		return fmt.Errorf("check attachment quota: %w", err)
	}
	err = need.Files.CheckRoom(sent, paths, announced, files)
	var quota *core.AttachmentQuotaError
	if errors.As(err, &quota) {
		return &core.AttachmentQuotaError{Msg: quota.Msg + " These are the files in messages and in the chat; the operator sees whose they are with `tclaude agent files ls`, and removes one with `tclaude agent files rm`."}
	}
	return err
}

// finish removes what is not needed any more: the upload once it is on a post,
// or the stored files when there is no new post.
func (f *chatPostFiles) finish() {
	if f.locked {
		f.locked = false
		core.ChatFilesMu.Unlock()
	}
	if !f.kept && f.dir != "" {
		_ = os.RemoveAll(f.dir)
	} else if f.kept && f.token != "" {
		_ = need.Files.RemoveStaged(filepath.Join(core.SpawnAttachmentsBaseDir(), f.token))
	}
	if f.kept {
		for _, path := range f.used {
			_ = os.Remove(path)
		}
	}
	if f.body != nil {
		// A sender that is still sending reads the answer only then.
		_, _ = io.Copy(io.Discard, f.body)
		f.stop()
	}
}

// chatFileAsAttachment is the file in the shape that the previews and the
// download of an attachment take.
func chatFileAsAttachment(f db.ChatFile) *db.HumanMessageAttachment {
	return &db.HumanMessageAttachment{ID: f.ID, Filename: f.Filename, ContentType: f.ContentType, SizeBytes: f.SizeBytes, StoragePath: f.StoragePath}
}

func chatFileViews(files []db.ChatFile) []*core.DashboardHumanMessageAttachment {
	var out []*core.DashboardHumanMessageAttachment
	for _, f := range files {
		view := need.Files.View(0, chatFileAsAttachment(f))
		view.URL = fmt.Sprintf("/v1/chat/posts/%s/files/%d", f.PostID, f.ID)
		if view.Previewable {
			size := storedPictureSize(f.StoragePath)
			view.Width, view.Height = size.X, size.Y
		}
		out = append(out, view)
	}
	return out
}

// handleChatFiles lists a post's files.
func handleChatFiles(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if there, err := chatIsThere(by, r.PathValue("post")); err != nil {
		writeChatError(w, err)
		return
	} else if there != nil {
		chatFilesThere(w, r, by, there)
		return
	}
	p, _, err := resolveChatPost(r, by, r.PathValue("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	handleFilesOf(w, p, map[string]any{})
}

func handleFilesOf(w http.ResponseWriter, p *db.ChatPost, out map[string]any) {
	files, err := db.ChatFilesOf([]*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	views := chatFileViews(files[p.ID])
	if views == nil {
		views = []*core.DashboardHumanMessageAttachment{}
	}
	out["files"] = views
	core.WriteJSON(w, http.StatusOK, out)
}

// handleChatFile serves one file of a post.
func handleChatFile(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if there, err := chatIsThere(by, r.PathValue("post")); err != nil {
		writeChatError(w, err)
		return
	} else if there != nil {
		chatFileThere(w, r, by, there)
		return
	}
	p, _, err := resolveChatPost(r, by, r.PathValue("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("file"), 10, 64)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a file's id is a number")
		return
	}
	f, file := openChatFile(w, p, id)
	if f == nil {
		return
	}
	defer func() { _ = f.Close() }()
	core.ServeMessageAttachmentFile(w, r, f, chatFileAsAttachment(*file))
}
