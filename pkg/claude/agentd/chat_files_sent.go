package agentd

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// A post with files to another machine (chat_peer_files_taken.go is its side). The files go first,
// and then the post. That takes a while, so it goes on by itself: the request may wait for the end,
// or ask how far it is by the post's key. A second try with the same files sends only what is
// missing there, and one with the same key posts once.

const (
	chatSendingsAtOnce = 16
	chatSendingsOfOne  = 4
	// chatSendingKept is how long the outcome can be asked for.
	chatSendingKept = time.Hour
)

// chatSending is a post that is on its way. chatSendings.Mutex guards what changes.
type chatSending struct {
	by    string
	key   string
	total int64

	sent int64
	done bool
	out  map[string]any
	err  error
	over time.Time
	end  chan struct{} // closed when it is done
}

type chatSendingKey struct{ by, key string }

var chatSendings = struct {
	sync.Mutex
	of map[chatSendingKey]*chatSending
}{of: map[chatSendingKey]*chatSending{}}

// chatFileToSend is a file here that goes to another machine.
type chatFileToSend struct {
	chatFileOffer
	path string
}

// startChatSending notes a post that is to be sent, or finds the one with its key that is under
// way. One that arrived is sent again: the other machine knows the key, and has the files.
func startChatSending(by chatCaller, key string, total int64) (s *chatSending, begun bool, err error) {
	chatSendings.Lock()
	defer chatSendings.Unlock()
	all, own := 0, 0
	for k, one := range chatSendings.of {
		if one.done {
			if time.Since(one.over) > chatSendingKept {
				delete(chatSendings.of, k)
			}
			continue
		}
		if all++; one.by == by.ID {
			own++
		}
	}
	id := chatSendingKey{by.ID, key}
	if one := chatSendings.of[id]; one != nil && !one.done {
		return one, false, nil
	}
	if all >= chatSendingsAtOnce || own >= chatSendingsOfOne {
		return nil, false, &chatRefError{status: http.StatusTooManyRequests, code: "too_many_sending", message: "several posts with files are on their way to other machines already; wait for one to arrive and try again"}
	}
	s = &chatSending{by: by.ID, key: key, total: total, end: make(chan struct{})}
	chatSendings.of[id] = s
	return s, true, nil
}

func (s *chatSending) went(bytes int64) {
	chatSendings.Lock()
	s.sent = bytes
	chatSendings.Unlock()
}

func (s *chatSending) finish(out map[string]any, err error) {
	chatSendings.Lock()
	s.out, s.err, s.done, s.over = out, err, true, time.Now()
	if err == nil {
		s.sent = s.total
	}
	chatSendings.Unlock()
	close(s.end)
}

// handleChatSending says how far a post with files to another machine is, by its key.
func handleChatSending(w http.ResponseWriter, r *http.Request, by chatCaller) {
	key := r.URL.Query().Get("key")
	chatSendings.Lock()
	defer chatSendings.Unlock()
	s := chatSendings.of[chatSendingKey{by.ID, key}]
	if s == nil {
		writeError(w, http.StatusNotFound, "not_found", "no such post is on its way. Send it again with the same key, and it is there once")
		return
	}
	out := map[string]any{"key": key, "state": "sending", "sent_bytes": s.sent, "size_bytes": s.total}
	if s.done && s.err == nil {
		out["state"], out["post"] = "sent", s.out
	} else if s.done {
		out["state"], out["code"], out["error"] = "failed", "io", s.err.Error()
		var ref *chatRefError
		if errors.As(s.err, &ref) {
			out["code"] = ref.code
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// toSend puts the request's files where they stay until they are sent. An upload of the dashboard
// stays where it is, for a second try. done is for when it is over.
func (f *chatPostFiles) toSend(w http.ResponseWriter) (files []chatFileToSend, done func(sent bool), ok bool) {
	if f.token != "" {
		if !validAttachmentToken(f.token) {
			writeError(w, http.StatusBadRequest, "attachments", "invalid attachment token")
			return nil, nil, false
		}
		dir := filepath.Join(spawnAttachmentsBaseDir(), f.token)
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) == 0 || len(entries) > spawnAttachmentMaxFiles {
			writeError(w, http.StatusBadRequest, "attachments", "attachment batch is missing or expired")
			return nil, nil, false
		}
		sortStagedAttachments(dir, entries)
		for _, e := range entries {
			size := fileSize(filepath.Join(dir, e.Name()))
			if size < 0 {
				writeError(w, http.StatusBadRequest, "attachments", "an attachment is not a regular file")
				return nil, nil, false
			}
			files = append(files, chatFileToSend{chatFileOffer{Name: sanitizeAttachmentFilename(e.Name()), Size: size}, filepath.Join(dir, e.Name())})
		}
		return files, func(sent bool) {
			if sent {
				_ = removeDaemonStagedAttachmentBatch(dir)
			}
		}, true
	}
	dir := filepath.Join(chatFilesOnTheWayDir("out"), convops.GenerateUUID())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "io", "create attachment directory: "+err.Error())
		return nil, nil, false
	}
	done = func(bool) { _ = os.RemoveAll(dir) }
	if len(f.payload) > 0 {
		stored, _, err := storeMessageAttachments(filepath.Join(dir, "files"), f.payload)
		if err != nil {
			done(false)
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return nil, nil, false
		}
		for _, a := range stored {
			files = append(files, chatFileToSend{chatFileOffer{Name: a.Filename, Size: a.SizeBytes}, a.StoragePath})
		}
		return files, done, true
	}
	received, err := receiveMultipartNotifyHumanAttachments(f.parts, dir)
	if err != nil {
		done(false)
		writeNotifyHumanAttachmentUploadError(w, err, f.timedOut.Load())
		return nil, nil, false
	}
	used := map[string]bool{}
	for _, a := range received {
		name := uniqueAttachmentName(a.Filename, used)
		used[name] = true
		files = append(files, chatFileToSend{chatFileOffer{Name: name, Size: a.SizeBytes}, a.StoragePath})
	}
	return files, done, true
}

// sendChatFilesThere sends a post with its files to g, and answers when it is there, or at once
// with body.Later.
func sendChatFilesThere(w http.ResponseWriter, r *http.Request, by chatCaller, g chatGroupThere, body chatPostBody, send map[string]any, files *chatPostFiles) {
	key := cmp.Or(body.Key, convops.GenerateUUID())
	send["key"] = key
	local, clear, ok := files.toSend(w)
	if !ok {
		return
	}
	offers, total := []chatFileOffer{}, int64(0)
	for _, f := range local {
		total += f.Size
		one := f.chatFileOffer
		one.SHA256 = "" // not known yet
		offers = append(offers, one)
	}
	if len(offers) > maxNotifyHumanAttachmentsPerMessage || total > chatFileThereMost {
		clear(false)
		writeError(w, http.StatusRequestEntityTooLarge, "file_too_large", "a post on another machine takes at most 20 files, and 256 MiB together")
		return
	}
	s, begun, err := startChatSending(by, key, total)
	if err != nil {
		clear(false)
		writeChatError(w, err)
		return
	}
	if begun {
		goBackground(func() {
			out, err := s.run(context.WithoutCancel(r.Context()), by, g, body, send, local)
			clear(err == nil)
			s.finish(out, err)
		})
	} else {
		clear(false)
	}
	if body.Later {
		writeJSON(w, http.StatusAccepted, map[string]any{"sending": true, "key": key, "size_bytes": total})
		return
	}
	select {
	case <-s.end:
	case <-r.Context().Done():
		return
	}
	if s.err != nil {
		writeChatError(w, s.err)
		return
	}
	writeJSON(w, http.StatusOK, s.out)
}

func (s *chatSending) run(ctx context.Context, by chatCaller, g chatGroupThere, body chatPostBody, send map[string]any, files []chatFileToSend) (map[string]any, error) {
	offers := []chatFileOffer{}
	for i := range files {
		f, err := os.Open(files[i].path)
		if err != nil {
			return nil, errors.New("a file is not here any more; attach it again")
		}
		files[i].SHA256, err = fileHash(f)
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		offers = append(offers, files[i].chatFileOffer)
	}
	send["files"] = offers
	var out map[string]any
	var err error
	// Twice: a file can go there in the meantime.
	for range 2 {
		if err = s.sendFiles(ctx, by, g, send, files); err != nil {
			break
		}
		if out, err = postChatThere(ctx, by, g, body, send); err == nil {
			for _, f := range files {
				f.keep(g.peer.InstanceID)
			}
			return out, nil
		}
		var ref *chatRefError
		if !errors.As(err, &ref) || ref.code != chatFileMissing {
			break
		}
	}
	return nil, err
}

func (s *chatSending) sendFiles(ctx context.Context, by chatCaller, g chatGroupThere, send map[string]any, files []chatFileToSend) error {
	var is struct {
		Have []int64 `json:"have"`
	}
	what := map[string]any{"files": send["files"]}
	for _, name := range []string{"channel", "thread"} {
		if v, ok := send[name]; ok {
			what[name] = v
		}
	}
	err := chatTries(func() error {
		ctx, cancel := context.WithTimeout(ctx, fedPeerViewTimeout)
		defer cancel()
		return g.askNow(ctx, by, http.MethodPost, "files", nil, what, &is)
	})
	if err != nil {
		if older := g.takesNoFiles(ctx, by, what, err); older != nil {
			return older
		}
		return err
	}
	broken := newChatMachineView(g, by).invalid()
	if len(is.Have) != len(files) {
		return broken
	}
	before := int64(0)
	for i, f := range files {
		have := is.Have[i]
		if have < 0 || have > f.Size {
			return broken
		}
		if err := f.send(ctx, by, g, have, func(n int64) { s.went(before + n) }); err != nil {
			return err
		}
		before += f.Size
		s.went(before)
	}
	return nil
}

// takesNoFiles says so of a machine that refused files because its tclaude knows nothing of them:
// the place can be read, and names no limit for files. Otherwise it is nil.
func (g chatGroupThere) takesNoFiles(ctx context.Context, by chatCaller, where map[string]any, refused error) error {
	var ref *chatRefError
	if !errors.As(refused, &ref) || ref.status != http.StatusNotFound && ref.status != http.StatusMethodNotAllowed && ref.status != http.StatusForbidden && ref.code != "peer_failed" {
		return nil
	}
	route, q := "thread", url.Values{"post": {chatWord(where["thread"])}, "limit": {"1"}, "max_chars": {"1"}}
	if name := chatWord(where["channel"]); name != "" {
		route, q = "history", url.Values{"channel": {name}, "limit": {"1"}, "max_chars": {"1"}}
	}
	ctx, cancel := context.WithTimeout(ctx, chatMachineWait)
	defer cancel()
	var page chatPageFromThere
	if g.ask(ctx, by, http.MethodGet, route, q, nil, &page) != nil || page.Files != nil && page.Files.MaxFiles > 0 {
		return nil
	}
	return &chatRefError{status: http.StatusConflict, code: "no_files_there", message: chatMachineRef(g.peer) + " takes no files yet: its tclaude is older. Nothing was sent"}
}

// send sends what is missing there of the file.
func (f chatFileToSend) send(ctx context.Context, by chatCaller, g chatGroupThere, have int64, went func(int64)) error {
	if have == f.Size {
		return nil
	}
	in, err := os.Open(f.path)
	if err != nil {
		return errors.New("a file is not here any more; attach it again")
	}
	defer func() { _ = in.Close() }()
	stuck := 0
	for have < f.Size {
		went(have)
		data := make([]byte, min(chatTakenPiece, f.Size-have))
		if _, err := io.ReadFull(io.NewSectionReader(in, have, f.Size-have), data); err != nil {
			return errors.New("a file changed while it was sent; attach it again")
		}
		q := url.Values{"sha256": {f.SHA256}, "size": {strconv.FormatInt(f.Size, 10)}, "offset": {strconv.FormatInt(have, 10)}}
		var is struct {
			Have int64 `json:"have"`
		}
		err := chatTries(func() error {
			ctx, cancel := context.WithTimeout(ctx, fedPeerViewTimeout)
			defer cancel()
			return g.askNow(ctx, by, http.MethodPost, "files/piece", q, data, &is)
		})
		if err != nil {
			return err
		}
		if is.Have <= have {
			stuck++
		}
		if is.Have < 0 || is.Have > f.Size || stuck > 3 {
			return newChatMachineView(g, by).invalid()
		}
		have = is.Have
	}
	return nil
}

// chatTries does something again when the machine was only busy or away for a moment.
func chatTries(do func() error) error {
	for try := 1; ; try++ {
		err := do()
		var ref *chatRefError
		if err == nil || try == chatPieceTries || !errors.As(err, &ref) || ref.code != "peer_busy" && ref.code != chatPiecesBusy && ref.code != "peer_unreachable" {
			return err
		}
		time.Sleep(chatFetchPause)
	}
}

// keep has the file among those of the machine, so that opening the post fetches nothing. The
// machine is asked all the same whether one may.
func (f chatFileToSend) keep(machine string) {
	path := chatFetchKey{machine, f.SHA256, f.Size}.path()
	if fileSize(path) == f.Size {
		return
	}
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = linkOrCopy(f.path, path)
	}
	if err != nil {
		slog.Warn("chat: a file that was sent to another machine could not be kept", "error", err)
	}
}
