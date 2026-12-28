package chat

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// The files of a post on another machine, asked from here (chat_peer_files.go is its side).
//
// A file is fetched when somebody opens it, once for all who do, and kept for a while. The copy
// never decides who may read: each opening asks the machine, for that post and that reader, and
// only its yes opens the copy. The machine names a hash with it, and by that hash only what came
// from the same machine is found, never another file that is stored here.

const (
	chatFileThereMost = core.MaxNotifyHumanAttachmentBytes
	// chatFilesThereAtOnce is below what the other machine gives at once.
	chatFilesThereAtOnce = 3
	chatFilesThereDays   = 7 * 24 * time.Hour
)

// chatFilesThereMostBytes is how much is kept of all machines.
var chatFilesThereMostBytes int64 = 2 << 30

func chatFilesThereDir() string { return filepath.Join(config.DataDir(), "chat-files-there") }

// askGroups asks the machine for the groups in which a post can be, until one has it.
func (t *chatThere) askGroups(r *http.Request, by chatseam.Caller, ask func(ctx context.Context, g chatGroupThere) error) error {
	if !db.IsChatPostID(t.thing) {
		return t.none()
	}
	groups, err := t.groups(r, by, core.PermChatRead)
	if err != nil {
		return err
	}
	done, err := admitChatMachine(by)
	if err != nil {
		return err
	}
	defer done()
	ctx, cancel := context.WithTimeout(r.Context(), chatMachineWait)
	defer cancel()
	for _, g := range groups {
		if err = ask(ctx, g); err == nil || !chatIsNotFound(err) {
			return err
		}
	}
	return err
}

// askFiles asks for the files of a post, or a piece of one.
func (g chatGroupThere) askFiles(ctx context.Context, by chatseam.Caller, q url.Values, out any) error {
	return g.askNow(ctx, by, http.MethodGet, "files", q, nil, out)
}

// askNow is ask, but never answered from what was read a moment ago: the right is asked for each
// time. A body of bytes is sent as it is.
func (g chatGroupThere) askNow(ctx context.Context, by chatseam.Caller, method, route string, q url.Values, body, out any) error {
	raw, isRaw := body.([]byte)
	if isRaw {
		body = nil
	}
	c, err := g.call(by, method, route, q, body)
	if err != nil {
		return err
	}
	if isRaw {
		c.req.Header.Set("Content-Type", "application/octet-stream")
		c.req.Body = raw
	}
	if c.as != nil {
		ctx = need.Machines.As(ctx, c.as)
	}
	reply, err := askChatMachine(ctx, c.peer, c.req)
	return c.answer(reply, err, out)
}

// chatFilesThere lists the files of a post there.
func chatFilesThere(w http.ResponseWriter, r *http.Request, by chatseam.Caller, there *chatThere) {
	err := there.askGroups(r, by, func(ctx context.Context, g chatGroupThere) error {
		var in struct {
			Files []*core.DashboardHumanMessageAttachment `json:"files"`
			Can   *chatFilesCanJSON                       `json:"can"`
		}
		if err := g.askFiles(ctx, by, url.Values{"post": {there.thing}}, &in); err != nil {
			return err
		}
		v := newChatMachineView(g, by)
		v.files = in.Can
		files := v.filesOf(there.thing, in.Files)
		if files == nil {
			files = []*core.DashboardHumanMessageAttachment{}
		}
		core.WriteJSON(w, http.StatusOK, map[string]any{"files": files, "machine": v.ref, "outside": chatOutsideNote(v.ref)})
		return nil
	})
	if err != nil {
		writeChatError(w, err)
	}
}

// filesOf are a post's files as the machine tells of them. With an address here if they can be
// opened: an older machine only names them.
func (v *chatMachineView) filesOf(post string, in []*core.DashboardHumanMessageAttachment) (out []*core.DashboardHumanMessageAttachment) {
	for _, f := range in {
		if f == nil {
			continue
		}
		one := &core.DashboardHumanMessageAttachment{Filename: core.ChatOutsideLine(f.Filename, 255), ContentType: core.ChatOutsideLine(f.ContentType, 100), SizeBytes: max(0, f.SizeBytes)}
		if f.ID > 0 && v.files != nil && v.files.Open {
			one.ID, one.URL = f.ID, "/v1/chat/posts/"+url.PathEscape(v.at(post))+"/files/"+strconv.FormatInt(f.ID, 10)
			media, _, _ := mime.ParseMediaType(core.PeerAttachmentType(f.ContentType))
			_, picture := core.PreviewableHumanImageTypes[media]
			one.Previewable, one.Markdown = f.Previewable && picture, f.Markdown
			one.Video, one.Audio = f.Video, f.Audio
			if picture && f.Width > 0 && f.Height > 0 && f.Width <= 1<<16 && f.Height <= 1<<16 {
				one.Width, one.Height = f.Width, f.Height
			}
		}
		out = append(out, one)
	}
	return out
}

// chatFileThere serves one file of a post there, as handleChatFile does one here. With ?state it
// says only how much of it is here.
func chatFileThere(w http.ResponseWriter, r *http.Request, by chatseam.Caller, there *chatThere) {
	id, err := strconv.ParseInt(r.PathValue("file"), 10, 64)
	if err != nil || id <= 0 {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a file's id is a number")
		return
	}
	q := func(offset, length int64) url.Values {
		return url.Values{"post": {there.thing}, "file": {strconv.FormatInt(id, 10)}, "offset": {strconv.FormatInt(offset, 10)}, "length": {strconv.FormatInt(length, 10)}}
	}
	var is chatFilePieceJSON
	var group chatGroupThere
	err = there.askGroups(r, by, func(ctx context.Context, g chatGroupThere) error {
		is, group = chatFilePieceJSON{}, g
		return g.askFiles(ctx, by, q(0, 0), &is)
	})
	if err != nil {
		writeChatError(w, err)
		return
	}
	if hash, err := hex.DecodeString(is.SHA256); err != nil || len(hash) != 32 || is.SHA256 != strings.ToLower(is.SHA256) || is.Size < 0 {
		writeChatError(w, newChatMachineView(group, by).invalid())
		return
	}
	if is.Size > chatFileThereMost {
		core.WriteError(w, http.StatusRequestEntityTooLarge, "file_too_large", "the file is larger than the 256 MiB that are fetched from another machine")
		return
	}
	want := chatFetchKey{group.peer.InstanceID, is.SHA256, is.Size}
	if r.URL.Query().Has("state") {
		state, have := want.state()
		core.WriteJSON(w, http.StatusOK, map[string]any{"state": state, "have_bytes": have, "size_bytes": is.Size})
		return
	}

	// It is from outside: nothing in it runs in the dashboard. A browser may keep it, and asks
	// each time whether it may still show it.
	etag := `"` + is.SHA256 + `"`
	h := w.Header()
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", etag)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; frame-ancestors 'none'")
	h.Set("Content-Type", core.PeerAttachmentType(is.ContentType))
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(core.ChatOutsideLine(is.Filename, 255))}))
	if r.Method == http.MethodHead || r.Header.Get("If-None-Match") == etag {
		http.ServeContent(w, r, "", time.Time{}, &chatFetchReader{ctx: r.Context(), key: want})
		return
	}
	piece := func(ctx context.Context, offset, length int64) (out chatFilePieceJSON, err error) {
		return out, group.askFiles(ctx, by, q(offset, length), &out)
	}
	file := &chatFetchReader{ctx: r.Context(), key: want, piece: piece}
	defer file.Close()
	// The first piece before the answer begins, so that a refusal can still be one.
	if err := file.begin(); err != nil {
		for _, name := range []string{"Cache-Control", "ETag", "Content-Type", "Content-Disposition"} {
			h.Del(name)
		}
		writeChatError(w, err)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, file)
}

// chatFetchKey is a file by its content, as one machine named it.
type chatFetchKey struct {
	machine, hash string
	size          int64
}

func (k chatFetchKey) path() string { return filepath.Join(chatFilesThereDir(), k.machine, k.hash) }

// open opens the copy that is here, and notes that it was opened.
func (k chatFetchKey) open() *os.File {
	f, err := os.Open(k.path())
	if err != nil {
		return nil
	}
	if info, err := f.Stat(); err != nil || info.Size() != k.size {
		_ = f.Close()
		return nil
	}
	now := time.Now()
	_ = os.Chtimes(k.path(), now, now)
	return f
}

// state is "here", "fetching" or "" with how much there is.
func (k chatFetchKey) state() (string, int64) {
	if info, err := os.Stat(k.path()); err == nil && info.Size() == k.size {
		return "here", k.size
	}
	chatFetches.Lock()
	defer chatFetches.Unlock()
	if f := chatFetches.of[k]; f != nil {
		return "fetching", f.have
	}
	return "", 0
}

type chatPieceFrom func(ctx context.Context, offset, length int64) (chatFilePieceJSON, error)

// chatFetch gets one file for all who wait for it. It ends when nobody does; what it has stays for
// the next one.
type chatFetch struct {
	key  chatFetchKey
	refs int
	have int64
	err  error
	done bool
	news chan struct{} // closed at each change
}

var chatFetches = struct {
	sync.Mutex
	of    map[chatFetchKey]*chatFetch
	slots map[string]chan struct{}
}{of: map[chatFetchKey]*chatFetch{}, slots: map[string]chan struct{}{}}

// fetch begins to get the file into path, or joins who does. It is nil when the file has come in
// the meantime.
func (k chatFetchKey) fetch(path string, piece chatPieceFrom) (f *chatFetch, mine bool) {
	chatFetches.Lock()
	defer chatFetches.Unlock()
	if f = chatFetches.of[k]; f != nil {
		f.refs++
		return f, false
	}
	if info, err := os.Stat(path); err == nil && info.Size() == k.size {
		return nil, false
	}
	slots := chatFetches.slots[k.machine]
	if slots == nil {
		slots = make(chan struct{}, chatFilesThereAtOnce)
		chatFetches.slots[k.machine] = slots
	}
	f = &chatFetch{key: k, refs: 1, news: make(chan struct{})}
	chatFetches.of[k] = f
	go f.run(path, slots, piece)
	return f, true
}

func (f *chatFetch) leave() {
	chatFetches.Lock()
	f.refs--
	chatFetches.Unlock()
}

// tell says how it goes. It reports whether to go on: not when it is over, or nobody waits.
func (f *chatFetch) tell(have int64, done bool, err error) bool {
	chatFetches.Lock()
	defer chatFetches.Unlock()
	f.have, f.done, f.err = have, done, err
	over := done || err != nil || f.refs <= 0
	if over {
		if f.err == nil && !done {
			f.err = context.Canceled
		}
		delete(chatFetches.of, f.key)
	}
	close(f.news)
	f.news = make(chan struct{})
	return !over
}

// wait returns how much there is, once it is more than at.
func (f *chatFetch) wait(ctx context.Context, at int64) (int64, error) {
	for {
		chatFetches.Lock()
		have, err, news := f.have, f.err, f.news
		chatFetches.Unlock()
		if have > at {
			return have, nil
		}
		if err != nil {
			return 0, err
		}
		select {
		case <-news:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

// chatFetchPause is before a piece is asked for again.
var chatFetchPause = time.Second

func (f *chatFetch) run(path string, slots chan struct{}, piece chatPieceFrom) {
	partial := path + ".partial"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.tell(0, false, err)
		return
	}
	file, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		f.tell(0, false, err)
		return
	}
	defer func() { _ = file.Close() }()
	// What is there from before is checked with the whole.
	have := int64(0)
	if info, err := file.Stat(); err == nil && info.Size() <= f.key.size {
		have = info.Size()
	} else if err := file.Truncate(0); err != nil {
		f.tell(0, false, err)
		return
	}
	length := chatFirstPiece
	for have < f.key.size {
		if !f.tell(have, false, nil) {
			return
		}
		data, err := f.next(slots, piece, have, &length)
		if err == nil {
			_, err = file.WriteAt(data, have)
		}
		if err != nil {
			f.tell(have, false, err)
			return
		}
		have += int64(len(data))
	}
	// The end is told only when the whole is what the machine said.
	if hash, err := fileHash(file); err != nil || hash != f.key.hash {
		_ = os.Remove(partial)
		f.tell(0, false, cmp.Or(err, error(&chatRefError{status: chatMachineFailed, code: "peer_invalid_response", message: "the file came broken; try again"})))
		return
	}
	if err := errors.Join(file.Sync(), os.Rename(partial, path)); err != nil {
		f.tell(0, false, err)
		return
	}
	core.ShareStoredFile(path, f.key.size)
	tidyChatFilesThere()
	f.tell(have, true, nil)
}

// The first piece of a file is small, for a slow line: each has fedPeerViewTimeout. They grow
// while they come fast, and shrink when one doesn't come.
const (
	chatFirstPiece    int64 = 1 << 20
	chatSmallestPiece int64 = 128 << 10
	chatFastPiece           = 3 * time.Second
	chatPieceTries          = 5
)

// next gets one piece of about size, and tries again when the machine was only busy or away for a
// moment, or the line is slow.
func (f *chatFetch) next(slots chan struct{}, piece chatPieceFrom, at int64, size *int64) ([]byte, error) {
	slots <- struct{}{}
	defer func() { <-slots }()
	for try := 1; ; try++ {
		length := min(*size, f.key.size-at)
		ctx, cancel := context.WithTimeout(context.Background(), core.FedPeerViewTimeout)
		began := chatLineNow()
		got, err := piece(ctx, at, length)
		cancel()
		if err == nil && (got.Offset != at || got.Size != f.key.size || int64(len(got.Data)) != length) {
			return nil, &chatRefError{status: chatMachineFailed, code: "peer_invalid_response", message: "the file came broken; try again"}
		}
		if err == nil {
			if chatLineNow().Sub(began) < chatFastPiece {
				*size = min(*size*2, chatFilePiece)
			}
			return got.Data, nil
		}
		var ref *chatRefError
		if !errors.As(err, &ref) || try == chatPieceTries {
			return nil, err
		}
		switch ref.code {
		case "peer_busy", chatPiecesBusy:
		case "peer_unreachable":
			if chatLineNow().Sub(began) < chatFastPiece && try >= 3 {
				return nil, err // it is away, and not slow
			}
			*size = max(*size/4, chatSmallestPiece)
		default:
			return nil, err
		}
		time.Sleep(chatFetchPause)
	}
}

// chatFetchReader reads a file that is here, or as far as it has come. It fetches only when
// something is read.
type chatFetchReader struct {
	ctx   context.Context
	key   chatFetchKey
	piece chatPieceFrom
	pos   int64
	file  *os.File
	fetch *chatFetch
	// mine: fetch asks for the pieces as this reader.
	mine bool
}

// begin has the file open, as far as the reader is, or says why it can't be had.
func (c *chatFetchReader) begin() error {
	if c.file != nil || c.key.size == 0 {
		return nil
	}
	path := c.key.path()
	for {
		if c.file = c.key.open(); c.file != nil {
			return nil
		}
		fetch, mine := c.key.fetch(path, c.piece)
		if fetch == nil {
			if c.file, _ = os.Open(path); c.file != nil {
				return nil
			}
			continue
		}
		if _, err := fetch.wait(c.ctx, c.pos); err != nil {
			fetch.leave()
			if !mine && c.ctx.Err() == nil {
				continue // who began it may not read it any more, or went away
			}
			return err
		}
		file, err := os.Open(path + ".partial")
		if err != nil {
			file, err = os.Open(path)
		}
		if err != nil {
			fetch.leave()
			return err
		}
		c.file, c.fetch, c.mine = file, fetch, mine
		return nil
	}
}

func (c *chatFetchReader) Read(out []byte) (int, error) {
	if c.pos >= c.key.size {
		return 0, io.EOF
	}
	if err := c.begin(); err != nil {
		return 0, err
	}
	have := c.key.size
	if c.fetch != nil {
		var err error
		if have, err = c.fetch.wait(c.ctx, c.pos); err != nil {
			if c.mine || c.ctx.Err() != nil {
				return 0, err
			}
			// Who began it may not read it any more. This one asks for the rest as themselves.
			c.Close()
			c.file, c.fetch = nil, nil
			return c.Read(out)
		}
	}
	n, err := c.file.ReadAt(out[:min(int64(len(out)), have-c.pos)], c.pos)
	c.pos += int64(n)
	if n > 0 {
		err = nil
	}
	return n, err
}

func (c *chatFetchReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += c.pos
	case io.SeekEnd:
		offset += c.key.size
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	c.pos = offset
	return offset, nil
}

func (c *chatFetchReader) Close() {
	if c.fetch != nil {
		c.fetch.leave()
	}
	if c.file != nil {
		_ = c.file.Close()
	}
}

// tidyChatFilesThere removes the copies that nobody opened for a week, those of machines to which
// no link opens channels any more, and the oldest when they are too many.
func tidyChatFilesThere() {
	machines, err := os.ReadDir(chatFilesThereDir())
	if err != nil {
		return
	}
	links, err := db.ListFederationGroupLinks(0)
	if err != nil {
		slog.Warn("chat: the copies of files from other machines could not be looked through", "error", err)
		return
	}
	open := map[string]bool{}
	for _, l := range links {
		if l.Direction == "out" && need.Machines.Carries(&l) {
			open[l.Peer] = true
		}
	}
	type copied struct {
		path string
		at   time.Time
		size int64
	}
	var kept []copied
	total := int64(0)
	for _, m := range machines {
		dir := filepath.Join(chatFilesThereDir(), m.Name())
		if !open[m.Name()] {
			_ = os.RemoveAll(dir)
			continue
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if time.Since(info.ModTime()) > chatFilesThereDays {
				_ = os.Remove(path)
				return nil
			}
			kept, total = append(kept, copied{path, info.ModTime(), info.Size()}), total+info.Size()
			return nil
		})
	}
	slices.SortFunc(kept, func(a, b copied) int { return a.at.Compare(b.at) })
	for _, f := range kept {
		if total <= chatFilesThereMostBytes {
			break
		}
		if strings.HasSuffix(f.path, ".partial") && time.Since(f.at) < time.Hour {
			continue // it may be coming just now
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}
