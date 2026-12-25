package agentd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Files on a post (docs/chat.md). They are taken, limited, stored and cleaned
// up as those of ordinary messages are (agent_message_attachment_cleanup.go);
// whoever can read the post can read them.

// chatSentFiles are the files in a request to post.
type chatSentFiles struct {
	// Attachments are the files themselves, as `agent message --attach` sends
	// them.
	Attachments []proto.AttachmentPayload `json:"attachments"`
	// AttachmentToken names what the dashboard has uploaded.
	AttachmentToken string `json:"attachment_token"`
}

// check refuses files that cannot be sent. sent tells them from others for a
// retry. An upload is not told apart: a retry may have uploaded again.
func (f *chatSentFiles) check(by chatCaller) (sent string, err error) {
	refuse := func(reason string) (string, error) {
		return "", &chatRefError{status: http.StatusBadRequest, code: "attachments", message: reason}
	}
	switch {
	case f.AttachmentToken != "" && !by.operator():
		return refuse("only the dashboard sends an attachment_token")
	case f.AttachmentToken != "" && len(f.Attachments) > 0:
		return refuse("send attachments or an attachment_token, not both")
	case f.AttachmentToken != "":
		return "upload", nil
	case len(f.Attachments) == 0:
		return "", nil
	}
	if err := validateFedAttachments(f.Attachments); err != nil {
		return refuse(err.Error())
	}
	sum := sha256.New()
	for _, a := range f.Attachments {
		_, _ = fmt.Fprintf(sum, "%q %d ", a.Name, len(a.Data))
		_, _ = sum.Write(a.Data)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// store copies the files into a new folder of the store.
func (f *chatSentFiles) store() (files []db.ChatFile, dir string, err error) {
	var stored []db.AgentMessageAttachment
	switch {
	case f.AttachmentToken != "":
		stored, dir, err = consumeOperatorAttachmentBatch(f.AttachmentToken)
	case len(f.Attachments) > 0:
		stored, dir, err = storeMessageAttachments(filepath.Join(operatorMessageAttachmentsBase, convops.GenerateUUID()), f.Attachments)
	}
	for _, a := range stored {
		files = append(files, db.ChatFile{Filename: a.Filename, ContentType: a.ContentType, SizeBytes: a.SizeBytes, StoragePath: a.StoragePath})
	}
	return files, dir, err
}

// settle removes what is not needed any more: the upload once it is on a post,
// or the stored copies when there is no new post.
func (f *chatSentFiles) settle(dir string, created bool) {
	if dir == "" {
		return
	}
	if !created {
		_ = os.RemoveAll(dir)
	} else if f.AttachmentToken != "" {
		_ = removeDaemonStagedAttachmentBatch(filepath.Join(spawnAttachmentsBaseDir(), f.AttachmentToken))
	}
}

// removeChatFiles removes a deleted post's files. What fails here goes with the
// next cleanup.
func removeChatFiles(files []db.ChatFile) {
	for _, f := range files {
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
