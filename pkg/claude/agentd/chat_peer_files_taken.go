package agentd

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
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Files that a linked machine sends for a post here (chat_files_sent.go is its side). It first
// says what it has, by size and hash, and hears how much of each is here already. Then come the
// pieces, and last the post, which names the files again.
//
// "Here already" speaks only of what that machine itself sent. Of an equal file from anybody else
// it learns nothing: it sends its own, which is then stored once with the other.

const (
	// chatTakenPiece is what one request may carry, as an upload between machines.
	chatTakenPiece      = peerUploadChunk
	chatPeerTakenPerDay = 1 << 30
	// chatPeerSentPiecesPerMinute is more than a fast line does.
	chatPeerSentPiecesPerMinute = 3000
	// chatPeerKeptBytes is how much of a machine's files is kept on posts here.
	chatPeerKeptBytes = 512 << 20
	chatStagedFor     = time.Hour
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

// chatFilesOnTheWayDir has what is being sent: from machines in "in", to them in "out".
func chatFilesOnTheWayDir(way string) string {
	return filepath.Join(config.DataDir(), "chat-files-on-the-way", way)
}

// staged is where a valid offer's file waits for its post.
func (o chatFileOffer) staged(machine string) string {
	// Neither has any, being a hash and an id that were checked. This is for CodeQL to see.
	if strings.Contains(o.SHA256, "..") || strings.Contains(machine, "..") {
		return ""
	}
	return filepath.Join(chatFilesOnTheWayDir("in"), machine, o.SHA256+"-"+strconv.FormatInt(o.Size, 10))
}

// chatStagedMu is held while a piece is added.
var chatStagedMu sync.Mutex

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
	return copyOperatorAttachment(from, to)
}

// chatOffersFit refuses files that are none, or too many or too large for a post.
func chatOffersFit(files []chatFileOffer) error {
	if len(files) > maxNotifyHumanAttachmentsPerMessage {
		return fmt.Errorf("a post takes at most %d files", maxNotifyHumanAttachmentsPerMessage)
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
func handlePeerChatFileOffer(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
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
		writeError(w, http.StatusBadRequest, "invalid_arg", cmp.Or(err, errors.New("which files?")).Error())
		return
	}
	if c.ReadOnly() {
		writeError(w, http.StatusConflict, "read_only", "nobody can post in this channel any more")
		return
	}
	from, _ := db.ParseChatElsewhere(by.ID)
	have, missing := []int64{}, int64(0)
	chatStagedMu.Lock()
	defer chatStagedMu.Unlock()
	if staged, _ := os.ReadDir(filepath.Join(chatFilesOnTheWayDir("in"), from.Machine)); len(staged)+len(body.Files) > chatStagedMost {
		chatPeerLimited(w, fmt.Sprintf("has %d files here that wait for their post", len(staged)), time.Hour)
		return
	}
	for _, f := range body.Files {
		n, err := f.here(from.Machine)
		if err != nil {
			slog.Error("chat: a file from another machine can't be taken", "error", err)
			writeError(w, http.StatusInternalServerError, "io", "the files can't be stored")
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
				writeError(w, http.StatusInternalServerError, "io", "the files can't be stored")
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"have": have})
}

// checkChatFilesFrom refuses what would take a machine's files on posts here past what is kept.
func checkChatFilesFrom(machine string, paths []string, announced int64) error {
	sent, err := db.ChatFilesFromMachine(machine)
	if err != nil {
		return err
	}
	used, more := roomOf(sent, paths)
	if used.mine+more.mine+announced <= chatPeerKeptMost {
		return nil
	}
	return &chatRefError{status: http.StatusTooManyRequests, code: chatMachineLimited, message: fmt.Sprintf(
		"your machine has %s of files on posts here, all its agents and its operator together, of at most %s; delete posts with files that nobody needs", formatAttachmentBytes(used.mine), formatAttachmentBytes(chatPeerKeptMost))}
}

// chatPeerKeptMost is chatPeerKeptBytes but in tests.
var chatPeerKeptMost int64 = chatPeerKeptBytes

// handlePeerChatFilePiece adds a piece to an offered file. One that is not the next one changes
// nothing; the answer says how much is here.
func handlePeerChatFilePiece(w http.ResponseWriter, r *http.Request, by chatCaller, _ *db.AgentGroup) {
	if !chatPeerQuery(w, r, "sha256", "size", "offset") {
		return
	}
	q := r.URL.Query()
	size, err1 := strconv.ParseInt(q.Get("size"), 10, 64)
	offset, err2 := strconv.ParseInt(q.Get("offset"), 10, 64)
	file := chatFileOffer{SHA256: q.Get("sha256"), Size: size}
	if errors.Join(err1, err2) != nil || !file.valid() {
		writeError(w, http.StatusBadRequest, "invalid_arg", "sha256, size and offset are of an offered file")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, chatTakenPiece))
	if err != nil || len(data) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a piece has 512 KiB at most")
		return
	}
	from, _ := db.ParseChatElsewhere(by.ID)
	path := file.staged(from.Machine)
	chatStagedMu.Lock()
	defer chatStagedMu.Unlock()
	have := fileSize(path + ".partial")
	if fileSize(path) == size {
		have = size
	}
	if have < 0 {
		writeError(w, http.StatusConflict, chatFileMissing, "this file is not awaited here, or not any more")
		return
	}
	if have != offset || offset == size {
		writeJSON(w, http.StatusOK, map[string]any{"have": have})
		return
	}
	if offset+int64(len(data)) > size {
		writeError(w, http.StatusBadRequest, "invalid_arg", "that is more than the file has")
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
		writeError(w, http.StatusInternalServerError, "io", "the piece can't be stored")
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
			writeError(w, http.StatusConflict, chatFileMissing, "the file came broken")
			return
		}
		if err := errors.Join(f.Sync(), os.Rename(path+".partial", path)); err != nil {
			fail(err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"have": have})
}

// storeSent gives a machine's staged files to its post.
func (f *chatPostFiles) storeSent(w http.ResponseWriter, by chatCaller) bool {
	from, ok := db.ParseChatElsewhere(by.ID)
	if err := chatOffersFit(f.sent); err != nil || !ok {
		writeError(w, http.StatusBadRequest, "invalid_arg", cmp.Or(err, errors.New("only another machine sends files so")).Error())
		return false
	}
	f.dir = filepath.Join(operatorMessageAttachmentsBase, convops.GenerateUUID())
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "io", "create attachment directory: "+err.Error())
		return false
	}
	chatFilesMu.Lock()
	f.locked = true
	used, paths := map[string]bool{}, []string{}
	for i, o := range f.sent {
		staged := o.staged(from.Machine)
		if fileSize(staged) != o.Size {
			writeError(w, http.StatusConflict, chatFileMissing, "a file of the post is not here, or not any more")
			return false
		}
		name := uniqueAttachmentName(sanitizeExportFilename(o.Name), used)
		used[name] = true
		path := filepath.Join(f.dir, "file-"+strconv.Itoa(i+1))
		if err := linkOrCopy(staged, path); err != nil {
			slog.Error("chat: a file from another machine can't be stored", "error", err)
			writeError(w, http.StatusInternalServerError, "io", "the files can't be stored")
			return false
		}
		shareStoredFile(path, o.Size)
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

// tidyChatFilesOnTheWay removes what was sent for posts that did not come.
func tidyChatFilesOnTheWay() {
	for way, after := range map[string]time.Duration{"in": chatStagedFor, "out": 24 * time.Hour} {
		folders, _ := filepath.Glob(filepath.Join(chatFilesOnTheWayDir(way), "*"))
		for _, folder := range folders {
			files, _ := filepath.Glob(filepath.Join(folder, "*"))
			for _, file := range files {
				if info, err := os.Lstat(file); err == nil && time.Since(info.ModTime()) > after {
					_ = os.Remove(file)
				}
			}
			if way == "in" {
				chatStagedMu.Lock()
			}
			if info, err := os.Lstat(folder); err == nil && time.Since(info.ModTime()) > after {
				_ = os.Remove(folder) // only when empty
			}
			if way == "in" {
				chatStagedMu.Unlock()
			}
		}
	}
}
