package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The files of a post for a linked machine (chat_files_there.go is its side). It gets them a piece
// at a time, and each piece asks for the right to read the post anew: a link that goes ends it.

const (
	// chatFilePiece is the most that one answer carries, as peerAttachmentChunk.
	chatFilePiece = core.PeerAttachmentChunk
	// chatPeerPiecesPerMinute counts apart from what is read of the posts.
	chatPeerPiecesPerMinute = 600
	chatPeerPiecesAtOnce    = 4
	chatPeerGivenPerDay     = 4 << 30
	// chatFileGone is the code when a file was there and is not any more.
	chatFileGone = "file_gone"
	// chatPiecesBusy is the code while the machine is getting enough pieces already.
	chatPiecesBusy = "pieces_busy"
)

var chatPeerPieces = &chatPeerLimiter{limit: chatPeerPiecesPerMinute, at: map[string][]time.Time{}}

// chatFilePieceJSON is a part of a file. Without a length it says only what the file is.
type chatFilePieceJSON struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256,omitempty"`
	Offset      int64  `json:"offset"`
	Data        []byte `json:"data,omitempty"`
}

// chatFilesCanJSON is what a page of a channel here tells a machine that it can do with files.
type chatFilesCanJSON struct {
	Open bool `json:"open"`
	// The most that a post takes, zero when it takes none: the largest file, all together, and how
	// many.
	MaxBytes    int64 `json:"max_bytes,omitempty"`
	MaxAllBytes int64 `json:"max_all_bytes,omitempty"`
	MaxFiles    int64 `json:"max_files,omitempty"`
}

var chatFilesCan = chatFilesCanJSON{Open: true, MaxBytes: chatFileThereMost, MaxAllBytes: chatFileThereMost, MaxFiles: core.MaxNotifyHumanAttachmentsPerMessage}

// handlePeerChatFiles lists the files of ?post=, or serves a piece of its ?file=.
func handlePeerChatFiles(w http.ResponseWriter, r *http.Request, by chatseam.Caller, g *db.AgentGroup) {
	if !chatPeerQuery(w, r, "post", "file", "offset", "length") {
		return
	}
	q := r.URL.Query()
	p, c, err := resolveChatPost(r, by, q.Get("post"))
	if err == nil && c.GroupID != g.ID {
		err = chatNoPost(proto.SafeName(q.Get("post"), false))
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	if !q.Has("file") {
		handleFilesOf(w, p, map[string]any{"can": chatFilesCan})
		return
	}
	id, err1 := strconv.ParseInt(q.Get("file"), 10, 64)
	offset, err2 := strconv.ParseInt(q.Get("offset"), 10, 64)
	length, err3 := strconv.ParseInt(q.Get("length"), 10, 64)
	if err := errors.Join(err1, err2, err3); err != nil || offset < 0 || length < 0 {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "file, offset and length are numbers")
		return
	}
	f, file := openChatFile(w, p, id)
	if f == nil {
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", "the file can't be read")
		return
	}
	a := chatFileAsAttachment(*file)
	out := chatFilePieceJSON{Filename: a.Filename, ContentType: a.ContentType, Size: info.Size(), Offset: offset}
	if media := core.HumanMessageAttachmentMediaType(a); media != "" {
		out.ContentType = media
	}
	if length == 0 {
		if out.SHA256, err = storedFileHash(f, file.StoragePath); err != nil {
			core.WriteError(w, http.StatusInternalServerError, "io", "the file can't be read")
			return
		}
		core.WriteJSON(w, http.StatusOK, out)
		return
	}
	length = min(length, chatFilePiece, out.Size-offset)
	if length <= 0 {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "the file ends before that")
		return
	}
	from, _ := db.ParseChatElsewhere(by.ID)
	done, refused := chatGivenFiles.take(from.Machine, length)
	switch refused {
	case "":
	case chatGivenFiles.enough:
		chatPeerLimited(w, refused, time.Hour)
		return
	default:
		core.WriteError(w, http.StatusConflict, chatPiecesBusy, "your machine "+refused+"; try again in a moment")
		return
	}
	// Until the answer is on its way, which is after this returns.
	context.AfterFunc(r.Context(), done)
	if out.Data, err = io.ReadAll(io.NewSectionReader(f, offset, length)); err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", "the file can't be read")
		return
	}
	core.WriteJSON(w, http.StatusOK, out)
}

// openChatFile opens a post's file, or has answered why not.
func openChatFile(w http.ResponseWriter, p *db.ChatPost, id int64) (*os.File, *db.ChatFile) {
	file, err := db.GetChatFile(p.ID, id)
	if err != nil {
		writeChatError(w, err)
		return nil, nil
	}
	if file == nil {
		if !p.DeletedAt.IsZero() {
			core.WriteError(w, http.StatusGone, chatFileGone, "the post is deleted, and its files with it")
		} else {
			core.WriteError(w, http.StatusNotFound, "not_found", "no such file on this post")
		}
		return nil, nil
	}
	f, err := os.Open(file.StoragePath)
	if err != nil {
		core.WriteError(w, http.StatusGone, chatFileGone, "this file is no longer available")
		return nil, nil
	}
	return f, file
}

// chatGivenFiles counts what each machine gets of the files here: at once, and in a day. It is
// kept in memory.
var chatGivenFiles = &chatGiven{perDay: chatPeerGivenPerDay, atOnce: chatPeerPiecesAtOnce, busy: map[string]int{}, hours: map[string][]chatGivenHour{},
	enough: fmt.Sprintf("has got %d GiB of files from here in the last 24 hours", chatPeerGivenPerDay>>30)}

// chatTakenFiles counts what each machine sends here. Its pieces are added one at a time.
var chatTakenFiles = &chatGiven{perDay: chatPeerTakenPerDay, atOnce: chatPeerPiecesAtOnce, busy: map[string]int{}, hours: map[string][]chatGivenHour{},
	enough: fmt.Sprintf("has sent %d GiB of files here in the last 24 hours, or would with these", chatPeerTakenPerDay>>30)}

type chatGivenHour struct {
	at    time.Time
	bytes int64
}

type chatGiven struct {
	mu     sync.Mutex
	perDay int64
	atOnce int
	enough string
	busy   map[string]int
	hours  map[string][]chatGivenHour
	// freed, in a test, hears of each piece that has gone out.
	freed func()
}

const chatGivenAtOnce = "is getting enough pieces of files at once already"

// take counts one piece, or says why the machine gets it not now.
func (g *chatGiven) take(machine string, bytes int64) (done func(), refused string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busy[machine] >= g.atOnce {
		return nil, chatGivenAtOnce
	}
	now := time.Now()
	if g.dayLocked(machine)+bytes > g.perDay {
		return nil, g.enough
	}
	kept := g.hours[machine]
	if n := len(kept); n > 0 && now.Sub(kept[n-1].at) < time.Hour {
		kept[n-1].bytes += bytes
	} else {
		g.hours[machine] = append(kept, chatGivenHour{now, bytes})
	}
	g.busy[machine]++
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.busy[machine]--; g.busy[machine] <= 0 {
			delete(g.busy, machine)
		}
		if g.freed != nil {
			g.freed()
		}
	}, ""
}

// dayLocked is how much it was in the last 24 hours.
func (g *chatGiven) dayLocked(machine string) (sum int64) {
	kept := g.hours[machine][:0]
	for _, h := range g.hours[machine] {
		if time.Since(h.at) < 24*time.Hour {
			kept = append(kept, h)
			sum += h.bytes
		}
	}
	g.hours[machine] = kept
	return sum
}

// room reports whether so much more is within the day's limit.
func (g *chatGiven) room(machine string, bytes int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dayLocked(machine)+bytes <= g.perDay
}

// What was found out once of a stored file, which never changes: by its path.
var storedFileFacts = struct {
	sync.Mutex
	hashes map[string]string
	sizes  map[string]image.Point
}{hashes: map[string]string{}, sizes: map[string]image.Point{}}

const storedFileFactsMost = 4096

func storedFileHash(f *os.File, path string) (string, error) {
	storedFileFacts.Lock()
	hash := storedFileFacts.hashes[path]
	storedFileFacts.Unlock()
	if hash != "" {
		return hash, nil
	}
	hash, err := fileHash(f)
	if err != nil {
		return "", err
	}
	storedFileFacts.Lock()
	defer storedFileFacts.Unlock()
	if len(storedFileFacts.hashes) >= storedFileFactsMost {
		clear(storedFileFacts.hashes)
	}
	storedFileFacts.hashes[path] = hash
	return hash, nil
}

// fileHash reads the file from its start.
func fileHash(f *os.File) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// storedPictureSize is the width and height of a stored picture, so that a page can keep its place
// before it is loaded. It is zero for what can't be read as one.
func storedPictureSize(path string) image.Point {
	storedFileFacts.Lock()
	size, known := storedFileFacts.sizes[path]
	storedFileFacts.Unlock()
	if known {
		return size
	}
	f, err := os.Open(path)
	if err != nil {
		return image.Point{}
	}
	defer func() { _ = f.Close() }()
	if c, _, err := image.DecodeConfig(io.LimitReader(f, 1<<20)); err == nil {
		size = image.Pt(c.Width, c.Height)
	}
	storedFileFacts.Lock()
	defer storedFileFacts.Unlock()
	if len(storedFileFacts.sizes) >= storedFileFactsMost {
		clear(storedFileFacts.sizes)
	}
	storedFileFacts.sizes[path] = size
	return size
}
