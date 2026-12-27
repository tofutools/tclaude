package agentd

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The store of files on messages, posts and notifications: one copy of the same bytes, what
// counts for the limits, and what the operator sees and removes (docs/agents-and-groups.md).
// Whatever puts a file into the store ends with shareStoredFile.

// Smaller files are not worth a look at others.
const shareStoredFileFrom = 64 << 10

// shareStoredFile puts a stored file with the same bytes in the place of the new one at path,
// as another name of it: each goes when its message does. It reports whether it did.
func shareStoredFile(path string, size int64) bool {
	if size < shareStoredFileFrom {
		return false
	}
	stored, err := db.MessageFilesOfSize(size)
	if err != nil {
		return false
	}
	looked := map[fileOnDisk]bool{}
	for _, other := range stored {
		on, ok := onDiskAs(other)
		if !ok || looked[on] {
			continue // another name of one that was looked at
		}
		looked[on] = true
		if same, err := sameBytes(path, other); err != nil || !same {
			continue
		}
		link := path + ".same"
		if os.Link(other, link) != nil {
			return false // this file system may have none, and others of the same bytes are no better
		}
		// It is on no message yet, and the cleanup spares only what is new.
		now := time.Now()
		if os.Chtimes(link, now, now) == nil && os.Rename(link, path) == nil {
			return true
		}
		_ = os.Remove(link)
	}
	return false
}

// fileOnDisk is the file behind a name: equal for two names of one file.
type fileOnDisk struct{ dev, ino uint64 }

func onDiskAs(path string) (fileOnDisk, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return fileOnDisk{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileOnDisk{}, false
	}
	return fileOnDisk{uint64(st.Dev), uint64(st.Ino)}, true //nolint:unconvert // Dev is an int32 on macOS
}

// otherNames is how many more messages, posts and notifications have the stored file at path.
func otherNames(path string) int {
	info, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return max(0, int(st.Nlink)-1)
}

// storedRoom is the room that stored files take: of all, and of those of one sender.
type storedRoom struct{ all, mine int64 }

// roomOf counts each file on disk once however many names it has, and once for the sender. add
// are new files of that sender, whose room is returned apart, as what they add.
func roomOf(stored []db.SentFile, add []string) (used, more storedRoom) {
	all, mine := map[fileOnDisk]bool{}, map[fileOnDisk]bool{}
	for _, f := range stored {
		on, ok := onDiskAs(f.Path)
		if !ok {
			continue // it takes no room
		}
		if !all[on] {
			all[on] = true
			used.all += f.Size
		}
		if f.Mine && !mine[on] {
			mine[on] = true
			used.mine += f.Size
		}
	}
	for _, path := range add {
		on, ok := onDiskAs(path)
		info, err := os.Lstat(path)
		if !ok || err != nil {
			continue
		}
		if !all[on] {
			all[on] = true
			more.all += info.Size()
		}
		if !mine[on] {
			mine[on] = true
			more.mine += info.Size()
		}
	}
	return used, more
}

// announcedAbout is how far what a request announces can be from the size of its file.
const announcedAbout = chatBodyMaxBytes + 64<<10

// checkStoredFiles refuses new files of the sender whose files are Mine, past the limits. What is
// announced may be a file that is there already and takes no room, in all or also of theirs: that
// shows when it has come.
func checkStoredFiles(sent []db.SentFile, paths []string, announced int64, files int) error {
	used, more := roomOf(sent, paths)
	mine, toMine, toAll := int64(0), announced, announced
	for _, f := range sent {
		off := f.Size - announced
		again := f.Size >= shareStoredFileFrom && off <= announcedAbout && -off <= announcedAbout
		if again {
			toAll = 0
		}
		if f.Mine {
			mine++
			if again {
				toMine = 0
			}
		}
	}
	return humanMessageAttachmentLimits.check(
		attachmentLimits{
			attachmentBytesPerAgent: used.mine, attachmentBytesTotal: used.all,
			attachmentFilesPerAgent: mine, attachmentFilesTotal: int64(len(sent)),
		},
		attachmentLimits{
			attachmentBytesPerAgent: more.mine + toMine, attachmentBytesTotal: more.all + toAll,
			attachmentFilesPerAgent: int64(files), attachmentFilesTotal: int64(files),
		})
}

func sameBytes(a, b string) (bool, error) {
	x, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer func() { _ = x.Close() }()
	y, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer func() { _ = y.Close() }()
	p, q := make([]byte, 128<<10), make([]byte, 128<<10)
	for {
		n, errX := io.ReadFull(x, p)
		m, errY := io.ReadFull(y, q)
		if !bytes.Equal(p[:n], q[:m]) {
			return false, nil
		}
		if errX != nil || errY != nil {
			end := func(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }
			return end(errX) && end(errY), nil
		}
	}
}

// forMessage gives one message its own names of the stored files, in a new folder. The caller
// removes that when there is no message.
func (f *chatPostFiles) forMessage() (out []db.AgentMessageAttachment, dir string, err error) {
	dir = filepath.Join(operatorMessageAttachmentsBase, convops.GenerateUUID())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	for _, s := range f.stored {
		path := filepath.Join(dir, filepath.Base(s.StoragePath))
		if err = os.Link(s.StoragePath, path); err != nil {
			err = copyStoredFile(s.StoragePath, path)
		}
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, "", err
		}
		out = append(out, db.AgentMessageAttachment{Filename: s.Filename, ContentType: s.ContentType, SizeBytes: s.SizeBytes, StoragePath: path})
	}
	return out, dir, nil
}

// copyStoredFile is for a file system that has no second names.
func copyStoredFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

type messageFileJSON struct {
	// ID names it for removing: its place in the store.
	ID        string `json:"id"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	Agent     string `json:"agent,omitempty"`
	AgentName string `json:"agent_name"`
	MessageID int64  `json:"message_id,omitempty"`
	Post      string `json:"post,omitempty"`
	SentAt    string `json:"sent_at"`
	// Alike is on how many more messages, posts and notifications the same stored file is.
	Alike int `json:"alike,omitempty"`
}

// handleMessageFiles lists the stored files for the operator, the largest first, or removes one.
func handleMessageFiles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodDelete:
	default:
		writeError(w, http.StatusMethodNotAllowed, "method", "GET or DELETE only")
		return
	}
	if !requireHuman(w, r, "see and remove the stored files of messages") {
		return
	}
	files, err := db.ListMessageFiles()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	id := func(f db.MessageFile) string {
		rel, err := filepath.Rel(operatorMessageAttachmentsBase, f.Path)
		if err != nil || !filepath.IsLocal(rel) {
			return ""
		}
		return filepath.ToSlash(rel)
	}
	if r.Method == http.MethodDelete {
		want := r.URL.Query().Get("file")
		for _, f := range files {
			if want == "" || id(f) != want {
				continue
			}
			setAuditDetail(r, f.Name+" of "+f.Agent)
			shared := otherNames(f.Path) > 0
			// The file first: what fails can be tried again.
			err := os.Remove(f.Path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			if err == nil {
				err = db.ForgetMessageFile(f.Path)
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, "io", err.Error())
				return
			}
			_ = os.Remove(filepath.Dir(f.Path)) // only when empty
			writeJSON(w, http.StatusOK, map[string]any{"removed": want, "name": f.Name, "size_bytes": f.Size, "shared": shared})
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "no such stored file; `tclaude agent files ls` shows them")
		return
	}
	sent, err := db.MessageFilesOfAgents("")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	used, _ := roomOf(sent, nil)
	out, agents := []messageFileJSON{}, map[string]string{}
	for _, f := range files {
		name, known := agents[f.Agent]
		if !known {
			if name = "another machine"; f.Agent != "" {
				name = chatParticipantName(f.Agent)
			}
			agents[f.Agent] = name
		}
		out = append(out, messageFileJSON{ID: id(f), Name: f.Name, SizeBytes: f.Size, Agent: f.Agent, AgentName: strings.TrimSpace(name),
			MessageID: f.MessageID, Post: f.PostID, SentAt: rfc3339(f.SentAt), Alike: otherNames(f.Path)})
	}
	limits := humanMessageAttachmentLimits
	writeJSON(w, http.StatusOK, map[string]any{"files": out, "agents_bytes": used.all, "agents_files": len(sent),
		"max_bytes": limits[attachmentBytesTotal], "max_files": limits[attachmentFilesTotal],
		"max_bytes_per_agent": limits[attachmentBytesPerAgent], "max_files_per_agent": limits[attachmentFilesPerAgent]})
}
