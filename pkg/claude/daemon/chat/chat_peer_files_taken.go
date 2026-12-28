package chat

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Files that a linked machine sends for a post here (chat_files_sent.go is its side). It first
// says what it has, by size and hash, and hears how much of each is here already. Then come the
// pieces, and last the post, which names the files again.
//
// "Here already" speaks only of what that machine itself sent. Of an equal file from anybody else
// it learns nothing: it sends its own, which is then stored once with the other.

const (
	chatPeerTakenPerDay = 1 << 30
	// chatPeerSentPiecesPerMinute is more than a fast line does.
	chatPeerSentPiecesPerMinute = 3000
	// chatPeerKeptBytes is how much of a machine's files is kept on posts here.
	chatPeerKeptBytes = 512 << 20
	// chatFileMissing is the code when a post names a file that did not come, or went meanwhile.
	chatFileMissing = "file_missing"
	// chatStagedMost is how many files of a machine wait for their post.
	chatStagedMost = 500
	chatEmptyHash  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

var chatPeerSentPieces = &chatPeerLimiter{limit: chatPeerSentPiecesPerMinute, at: map[string][]time.Time{}}

// chatFileOffer is a file that a machine sends, or has sent, for a post.
type chatFileOffer struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func (o chatFileOffer) valid() bool {
	hash, err := hex.DecodeString(o.SHA256)
	return err == nil && len(hash) == 32 && o.SHA256 == strings.ToLower(o.SHA256) && o.Size >= 0 && o.Size <= chatFileThereMost &&
		(o.Size == 0) == (o.SHA256 == chatEmptyHash)
}

// staged is where a valid offer's file waits for its post.
func (o chatFileOffer) staged(machine string) string {
	// Neither has any, being a hash and an id that were checked. This is for CodeQL to see.
	if strings.Contains(o.SHA256, "..") || strings.Contains(machine, "..") {
		return ""
	}
	return filepath.Join(core.ChatFilesOnTheWayDir("in"), machine, o.SHA256+"-"+strconv.FormatInt(o.Size, 10))
}

func fileSize(path string) int64 {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		return info.Size()
	}
	return -1
}

// here is how much of the file the machine has sent, staged or on a post that is still there. One
// from a post is staged again.
func (o chatFileOffer) here(machine string) (int64, error) {
	path := o.staged(machine)
	if fileSize(path) == o.Size {
		now := time.Now()
		return o.Size, os.Chtimes(path, now, now)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return 0, err
	}
	if o.Size == 0 {
		return 0, os.WriteFile(path, nil, 0o600)
	}
	sent, err := db.ChatFilesFromMachine(machine)
	if err != nil {
		return 0, err
	}
	for _, s := range sent {
		if s.Size != o.Size || fileSize(s.Path) != o.Size {
			continue
		}
		f, err := os.Open(s.Path)
		if err != nil {
			continue
		}
		hash, err := storedFileHash(f, s.Path)
		_ = f.Close()
		if err == nil && hash == o.SHA256 && linkOrCopy(s.Path, path) == nil {
			return o.Size, nil
		}
	}
	return max(0, fileSize(path+".partial")), nil
}

// linkOrCopy gives a file another name, or copies it where that can't be. The name is as new as
// now, for the cleanups.
func linkOrCopy(from, to string) error {
	if os.Link(from, to) == nil {
		now := time.Now()
		return os.Chtimes(to, now, now)
	}
	return core.CopyOperatorAttachment(from, to)
}

// chatOffersFit refuses files that are none, or too many or too large for a post.
func chatOffersFit(files []chatFileOffer) error {
	if len(files) > core.MaxNotifyHumanAttachmentsPerMessage {
		return fmt.Errorf("a post takes at most %d files", core.MaxNotifyHumanAttachmentsPerMessage)
	}
	all := int64(0)
	for _, f := range files {
		if !f.valid() || strings.TrimSpace(f.Name) == "" {
			return errors.New("a file has a name, a size of 256 MiB at most and a SHA-256")
		}
		all += f.Size
	}
	if all > chatFileThereMost {
		return errors.New("a post's files are at most 256 MiB together")
	}
	return nil
}

// handlePeerChatFileOffer answers what is here already of files for a post, and whether the rest
// may come: by the right to post there and the limits.
func handlePeerChatFileOffer(w http.ResponseWriter, r *http.Request, by chatseam.Caller, g *db.AgentGroup) {
	var body struct {
		Channel string          `json:"channel"`
		Thread  string          `json:"thread"`
		Files   []chatFileOffer `json:"files"`
	}
	if !chatPeerQuery(w, r) || !readChatBody(w, r, &body) {
		return
	}
	c, ok := chatPeerPostChannel(w, r, by, g, body.Channel, body.Thread)
	if !ok || !requireChatPost(w, r, by, c) {
		return
	}
	if err := chatOffersFit(body.Files); err != nil || len(body.Files) == 0 {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", cmp.Or(err, errors.New("which files?")).Error())
		return
	}
	if c.ReadOnly() {
		core.WriteError(w, http.StatusConflict, "read_only", "nobody can post in this channel any more")
		return
	}
	from, _ := db.ParseChatElsewhere(by.ID)
	have, missing := []int64{}, int64(0)
	core.ChatStagedMu.Lock()
	defer core.ChatStagedMu.Unlock()
	if staged, _ := os.ReadDir(filepath.Join(core.ChatFilesOnTheWayDir("in"), from.Machine)); len(staged)+len(body.Files) > chatStagedMost {
		chatPeerLimited(w, fmt.Sprintf("has %d files here that wait for their post", len(staged)), time.Hour)
		return
	}
	for _, f := range body.Files {
		n, err := f.here(from.Machine)
		if err != nil {
			slog.Error("chat: a file from another machine can't be taken", "error", err)
			core.WriteError(w, http.StatusInternalServerError, "io", "the files can't be stored")
			return
		}
		have, missing = append(have, n), missing+f.Size-n
	}
	if missing > 0 {
		if err := checkChatFilesFrom(from.Machine, nil, missing); err != nil {
			writeChatError(w, err)
			return
		}
		if !chatTakenFiles.room(from.Machine, missing) {
			chatPeerLimited(w, chatTakenFiles.enough, time.Hour)
			return
		}
	}
	for _, f := range body.Files {
		// What a piece may be added to.
		if path := f.staged(from.Machine); fileSize(path) != f.Size && fileSize(path+".partial") < 0 {
			if err := os.WriteFile(path+".partial", nil, 0o600); err != nil {
				core.WriteError(w, http.StatusInternalServerError, "io", "the files can't be stored")
				return
			}
		}
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"have": have})
}

// checkChatFilesFrom refuses what would take a machine's files on posts here past what is kept.
func checkChatFilesFrom(machine string, paths []string, announced int64) error {
	sent, err := db.ChatFilesFromMachine(machine)
	if err != nil {
		return err
	}
	used, more := need.Files.Mine(sent, paths)
	if used+more+announced <= chatPeerKeptMost {
		return nil
	}
	return &chatRefError{status: http.StatusTooManyRequests, code: chatMachineLimited, message: fmt.Sprintf(
		"your machine has %s of files on posts here, all its agents and its operator together, of at most %s; delete posts with files that nobody needs", core.FormatAttachmentBytes(used), core.FormatAttachmentBytes(chatPeerKeptMost))}
}

// chatPeerKeptMost is chatPeerKeptBytes but in tests.
var chatPeerKeptMost int64 = chatPeerKeptBytes

// handlePeerChatFilePiece adds a piece to an offered file. One that is not the next one changes
// nothing; the answer says how much is here.
func handlePeerChatFilePiece(w http.ResponseWriter, r *http.Request, by chatseam.Caller, _ *db.AgentGroup) {
	if !chatPeerQuery(w, r, "sha256", "size", "offset") {
		return
	}
	q := r.URL.Query()
	size, err1 := strconv.ParseInt(q.Get("size"), 10, 64)
	offset, err2 := strconv.ParseInt(q.Get("offset"), 10, 64)
	file := chatFileOffer{SHA256: q.Get("sha256"), Size: size}
	if errors.Join(err1, err2) != nil || !file.valid() {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "sha256, size and offset are of an offered file")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, core.ChatTakenPiece))
	if err != nil || len(data) == 0 {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a piece has 512 KiB at most")
		return
	}
	from, _ := db.ParseChatElsewhere(by.ID)
	path := file.staged(from.Machine)
	core.ChatStagedMu.Lock()
	defer core.ChatStagedMu.Unlock()
	have := fileSize(path + ".partial")
	if fileSize(path) == size {
		have = size
	}
	if have < 0 {
		core.WriteError(w, http.StatusConflict, chatFileMissing, "this file is not awaited here, or not any more")
		return
	}
	if have != offset || offset == size {
		core.WriteJSON(w, http.StatusOK, map[string]any{"have": have})
		return
	}
	if offset+int64(len(data)) > size {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "that is more than the file has")
		return
	}
	done, refused := chatTakenFiles.take(from.Machine, int64(len(data)))
	if refused != "" {
		chatPeerLimited(w, refused, time.Hour)
		return
	}
	defer done()
	fail := func(err error) {
		slog.Error("chat: a piece of a file from another machine can't be stored", "error", err)
		core.WriteError(w, http.StatusInternalServerError, "io", "the piece can't be stored")
	}
	f, err := os.OpenFile(path+".partial", os.O_RDWR, 0o600)
	if err != nil {
		fail(err)
		return
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteAt(data, offset); err != nil {
		_ = f.Truncate(offset)
		fail(err)
		return
	}
	if have += int64(len(data)); have == size {
		if hash, err := fileHash(f); err != nil || hash != file.SHA256 {
			_ = os.Remove(path + ".partial")
			core.WriteError(w, http.StatusConflict, chatFileMissing, "the file came broken")
			return
		}
		if err := errors.Join(f.Sync(), os.Rename(path+".partial", path)); err != nil {
			fail(err)
			return
		}
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"have": have})
}

// storeSent gives a machine's staged files to its post.
func (f *chatPostFiles) storeSent(w http.ResponseWriter, by chatseam.Caller) bool {
	from, ok := db.ParseChatElsewhere(by.ID)
	if err := chatOffersFit(f.sent); err != nil || !ok {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", cmp.Or(err, errors.New("only another machine sends files so")).Error())
		return false
	}
	f.dir = filepath.Join(core.OperatorMessageAttachmentsBase, convops.GenerateUUID())
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", "create attachment directory: "+err.Error())
		return false
	}
	core.ChatFilesMu.Lock()
	f.locked = true
	used, paths := map[string]bool{}, []string{}
	for i, o := range f.sent {
		staged := o.staged(from.Machine)
		if fileSize(staged) != o.Size {
			core.WriteError(w, http.StatusConflict, chatFileMissing, "a file of the post is not here, or not any more")
			return false
		}
		name := core.UniqueAttachmentName(core.SanitizeExportFilename(o.Name), used)
		used[name] = true
		path := filepath.Join(f.dir, "file-"+strconv.Itoa(i+1))
		if err := linkOrCopy(staged, path); err != nil {
			slog.Error("chat: a file from another machine can't be stored", "error", err)
			core.WriteError(w, http.StatusInternalServerError, "io", "the files can't be stored")
			return false
		}
		core.ShareStoredFile(path, o.Size)
		paths = append(paths, path)
		f.stored = append(f.stored, db.ChatFile{Filename: name, SizeBytes: o.Size, StoragePath: path,
			ContentType: cmp.Or(mime.TypeByExtension(filepath.Ext(name)), "application/octet-stream")})
		f.used = append(f.used, staged)
	}
	if err := checkChatFilesFrom(from.Machine, paths, 0); err != nil {
		writeChatError(w, err)
		return false
	}
	return true
}
