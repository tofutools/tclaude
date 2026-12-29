package chat

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/convops"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// A new thread from posts of another one (db/chat_copies.go). It takes the right to read there and
// the right to post in the channel of the new one, and no other.

type chatCopyBody struct {
	// Posts are the originals, all of one thread; with AllAfter also what follows the first of them.
	Posts    []string `json:"posts"`
	AllAfter bool     `json:"all_after"`
	// Channel is where the new thread goes, "" for the same channel.
	Channel string `json:"channel"`
	Name    string `json:"name"`
	// Body are the caller's own words, an answer below the copies.
	Body string `json:"body"`
	Key  string `json:"key"`
	// FromPrivate: an agent says that it means to copy out of a private channel or a direct message.
	FromPrivate bool `json:"from_private"`
}

// chatCopiedJSON is on a post that is a copy.
type chatCopiedJSON struct {
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	WrittenAt  string `json:"written_at"`
	// By is what whoever made the copy is called; the post's own author_name says both.
	By string `json:"by,omitempty"`
	// Copy is the same for all that were copied at once. The post is number N Of them.
	Copy int64 `json:"copy"`
	N    int   `json:"n"`
	Of   int   `json:"of"`
	// Post is the original and Gone says that it is deleted, for whoever can read its channel.
	Post string `json:"post,omitempty"`
	Gone bool   `json:"gone,omitempty"`
}

// chatContinuedJSON is on a post that a new thread started with.
type chatContinuedJSON struct {
	Thread  string `json:"thread"`
	Name    string `json:"name,omitempty"`
	Channel string `json:"channel_id"`
	Address string `json:"address"`
	Posts   int    `json:"posts"`
}

// request is what a retry with the same key has to repeat.
func (b chatCopyBody) request() string {
	b.Key, b.Channel, b.FromPrivate = "", "", false
	raw, _ := json.Marshal(b)
	return string(raw)
}

func chatCopyRefused(status int, code, message string) error {
	return &chatRefError{status: status, code: code, message: message}
}

// chatPostsToCopy finds the originals, in the order of their thread.
func chatPostsToCopy(r *http.Request, by chatseam.Caller, body chatCopyBody) (posts []*db.ChatPost, from *db.ChatChannel, err error) {
	tooMany := chatCopyRefused(http.StatusBadRequest, "too_many", fmt.Sprintf("at most %d posts can be copied at once", db.ChatCopiesMax))
	if len(body.Posts) > db.ChatCopiesMax {
		return nil, nil, tooMany
	}
	first, from, err := resolveChatPost(r, by, body.Posts[0])
	if err != nil {
		return nil, nil, err
	}
	posts = []*db.ChatPost{first}
	if len(body.Posts) > 1 {
		others, err := db.FindChatPosts(body.Posts[1:])
		if err != nil {
			return nil, nil, err
		}
		for _, id := range body.Posts[1:] {
			at := slices.IndexFunc(others, func(p *db.ChatPost) bool { return p.ID == id })
			if at < 0 || others[at].ChannelID != first.ChannelID || others[at].Thread() != first.Thread() {
				return nil, nil, chatCopyRefused(http.StatusBadRequest, "invalid_arg", "the post "+id+" is not in the thread of "+first.ID)
			}
			posts = append(posts, others[at])
		}
	}
	slices.SortFunc(posts, func(a, b *db.ChatPost) int { return cmp.Compare(a.Seq, b.Seq) })
	if body.AllAfter {
		after, err := db.ChatPostsAfter(first.Thread(), posts[0].Seq, db.ChatCopiesMax)
		if err != nil {
			return nil, nil, err
		}
		posts = append(posts[:1], after...)
	}
	posts = slices.CompactFunc(posts, func(a, b *db.ChatPost) bool { return a.ID == b.ID })
	if len(posts) > db.ChatCopiesMax {
		return nil, nil, tooMany
	}
	for _, p := range posts {
		if !p.DeletedAt.IsZero() || p.Source != "" && p.Source != db.ChatSourceCopy {
			return nil, nil, chatCopyRefused(http.StatusBadRequest, "invalid_arg", p.ID+" cannot be copied: it is deleted, or an automatic notice")
		}
	}
	return posts, from, nil
}

// storeCopies puts the posts' files into a new folder of the store, as other names of the same
// bytes where that works. It returns them by post, and the names of those whose bytes are gone.
func (f *chatPostFiles) storeCopies(w http.ResponseWriter, by chatseam.Caller, posts []*db.ChatPost) (out map[string][]db.ChatFile, gone []string, ok bool) {
	files, err := db.ChatFilesOf(posts)
	if err != nil {
		writeChatError(w, err)
		return nil, nil, false
	}
	if len(files) == 0 {
		return nil, nil, true
	}
	refuse := func(err error) (map[string][]db.ChatFile, []string, bool) {
		core.WriteError(w, http.StatusInternalServerError, "io", "copy the files: "+err.Error())
		return nil, nil, false
	}
	f.dir = filepath.Join(core.OperatorMessageAttachmentsBase, convops.GenerateUUID())
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return refuse(err)
	}
	out, total := map[string][]db.ChatFile{}, int64(0)
	for _, p := range posts {
		for _, file := range files[p.ID] {
			if total += file.SizeBytes; total > core.MaxNotifyHumanAttachmentBytes {
				core.WriteError(w, http.StatusRequestEntityTooLarge, "attachments",
					fmt.Sprintf("the files of these posts are more than %d MB, the most that can be copied at once", core.MaxNotifyHumanAttachmentBytes>>20))
				return nil, nil, false
			}
			to := filepath.Join(f.dir, fmt.Sprintf("%d-%s", len(f.stored)+1, filepath.Base(file.StoragePath)))
			err := errors.New("removed")
			if file.StoragePath != "" {
				err = copyStoredFile(file.StoragePath, to)
			}
			if file.StoragePath == "" || errors.Is(err, os.ErrNotExist) {
				gone = append(gone, file.Filename)
				continue
			} else if err != nil {
				return refuse(err)
			}
			file.StoragePath = to
			f.stored, out[p.ID] = append(f.stored, file), append(out[p.ID], file)
		}
	}
	_ = core.SyncDirectory(f.dir)
	return out, gone, f.countStored(w, by)
}

// copyStoredFile gives the stored file from another name, or copies it where a file system has no
// second names. Each name goes with its own post.
func copyStoredFile(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New(filepath.Base(from) + " is not a regular file")
	}
	if os.Link(from, to) == nil {
		// It is on no post yet, and the cleanup spares only what is new.
		now := time.Now()
		return os.Chtimes(to, now, now)
	}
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
	return errors.Join(err, out.Close())
}

// chatCopiedAuthors are the authors of the originals who are told of the copying, once each: those
// of this machine who can read the new thread.
func chatCopiedAuthors(by chatseam.Caller, c *db.ChatChannel, posts []*db.ChatPost) (who []chatParticipant, wakes []db.ChatWake, err error) {
	seen := map[string]bool{by.ID: true, db.ChatImportedOperator: true}
	for _, p := range posts {
		id := p.Origin().Author
		if _, elsewhere := db.ParseChatElsewhere(id); elsewhere || seen[id] {
			continue
		}
		seen[id] = true
		if id == db.ChatOperator {
			who = append(who, chatParticipant{ID: id, Name: core.OperatorCalled()})
			continue
		}
		conv, err := db.CurrentConvForAgent(id)
		if err != nil {
			return nil, nil, err
		}
		if conv != "" && chatCanRead(id, c) {
			who = append(who, chatParticipant{ID: id, Name: core.ChatParticipantName(id)})
			wakes = append(wakes, db.ChatWake{AgentID: id, Conv: conv, Why: db.ChatWakeCopied})
		}
	}
	return who, wakes, nil
}

// handleChatCopy makes a new thread that starts with copies of posts.
func handleChatCopy(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body chatCopyBody
	if !readChatBody(w, r, &body) {
		return
	}
	if len(body.Posts) == 0 {
		writeChatError(w, chatCopyRefused(http.StatusBadRequest, "invalid_arg", "which posts? Give their ids (po_…)"))
		return
	}
	notDirect := chatCopyRefused(http.StatusBadRequest, "invalid_arg", "a new thread goes into a channel, not into a direct message: name one (ch:…)")
	_, c, err := resolveChatPost(r, by, body.Posts[0])
	if err == nil && strings.HasPrefix(body.Channel, "dm:") {
		err = notDirect
	} else if err == nil && body.Channel != "" {
		c, err = resolveChatChannel(r, by, body.Channel, false)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	// A retry gets the thread from before, whatever became of the originals.
	if made, err := db.ChatCopiesByKey(c.ID, by.ID, body.Key, body.request()); err != nil {
		writeChatError(w, err)
		return
	} else if made != nil {
		auditChat(r, c)
		writeChatPosted(w, by, c, made, nil, map[string]any{"created": false})
		return
	}
	posts, from, err := chatPostsToCopy(r, by, body)
	switch {
	case err != nil:
	case c.Kind == db.ChatDirect:
		err = notDirect
	case c.ReadOnly():
		err = db.ErrChatReadOnly
	case by.Agent() && !body.FromPrivate && c.ID != from.ID && (from.Private || from.Kind == db.ChatDirect):
		err = chatCopyRefused(http.StatusConflict, "from_private", "these posts are from "+chatAddress(from)+", which not everybody in "+chatAddress(c)+
			" can read. If they may see them, say so with --from-private")
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	need.Audit.Detail(r, fmt.Sprintf("copied %d posts of %s", len(posts), chatAddress(from)))
	if !requireChatPost(w, r, by, c) {
		return
	}
	in := db.NewChatCopies{Posts: posts, Name: body.Name, Request: body.request(), First: db.NewChatPost{ChannelID: c.ID, Author: by.ID, AuthorName: chatWriterName(by), Key: body.Key}}
	var told []chatParticipant
	if told, in.First.Wakes, err = chatCopiedAuthors(by, c, posts); err != nil {
		writeChatError(w, err)
		return
	}
	in.First.Mentions, in.First.Names = chatNamesOf(told)
	var unresolved []string
	if strings.TrimSpace(body.Body) != "" {
		in.Words = &db.NewChatPost{Body: body.Body}
		if unresolved, err = chatCopyWords(r, by, c, body.Body, in.Words); err != nil {
			writeChatError(w, err)
			return
		}
		// Whoever is told of the copies gets these words with them, in one notice.
		if waking, _ := agentwire.ChatWaking(body.Body); waking != "" {
			in.First.Wakes = nil // these words say whom it wakes
		}
		for _, wake := range in.First.Wakes {
			if !slices.ContainsFunc(in.Words.Wakes, func(w db.ChatWake) bool { return w.AgentID == wake.AgentID }) {
				in.Words.Wakes = append(in.Words.Wakes, wake)
			}
		}
	}
	// The files come before the store's transaction, so that nobody waits for them.
	files := &chatPostFiles{}
	defer files.finish()
	var gone []string
	var ok bool
	if in.Files, gone, ok = files.storeCopies(w, by, posts); !ok {
		return
	}
	first, words, created, err := db.CopyChatPosts(in)
	files.kept = err == nil && created
	if err != nil {
		writeChatError(w, err)
		return
	}
	out := map[string]any{"created": created, "copied": len(posts)}
	if len(gone) > 0 {
		out["files_gone"] = gone
	}
	if created {
		wakes := in.First.Wakes
		if words != nil {
			for _, wake := range in.Words.Wakes {
				if !slices.ContainsFunc(wakes, func(w db.ChatWake) bool { return w.AgentID == wake.AgentID }) {
					wakes = append(wakes, wake)
				}
			}
			if len(in.Words.Notices) > 0 {
				need.Machines.Kick()
			}
		}
		for _, wake := range wakes {
			need.Mail.Deliver(wake.Conv)
		}
		out["wakes"] = chatWakeViews(wakes, first)
		if by.Operator() {
			if _, err := db.SetChatOperatorIn(c.ID, by.ID, true); err != nil {
				writeChatError(w, err)
				return
			}
		}
		chatPushes.add(first)
		if words != nil {
			chatPushes.add(words)
		}
	}
	writeChatPosted(w, by, c, first, unresolved, out)
}

// chatCopyWords fills in whom the caller's own words name and reach, as in any answer.
func chatCopyWords(r *http.Request, by chatseam.Caller, c *db.ChatChannel, text string, into *db.NewChatPost) (unresolved []string, err error) {
	names, err := chatMentions(r, by, text, true, c, "", nil)
	if err != nil {
		return nil, err
	}
	into.Mentions, into.Names = chatNamesOf(names.named)
	if into.Links, err = chatLinksIn(r, by, text, c, nil); err != nil {
		return nil, err
	}
	waking, _ := agentwire.ChatWaking(text)
	if err := checkChatWaking(waking, c, names.named, len(names.unresolved) > 0, ""); err != nil {
		return nil, err
	}
	if into.Wakes, err = chatWakes(by, c, "", names.named, "", waking); err != nil {
		return nil, err
	}
	into.Notices, err = chatNoticesFor(by, c, "", names.named, "", "", waking)
	return names.unresolved, err
}

// chatWriterName is what the author of a post is called now.
func chatWriterName(by chatseam.Caller) string {
	switch {
	case by.Agent():
		return core.ChatAgentName(by.Conv)
	case !by.Here():
		return by.Name
	case by.At != "":
		return core.ChatOperatorFrom + by.At
	}
	return db.ChatOperator
}

// chatCopyViews fills in what the posts are copies of, and which threads went on from them. It
// asks the store a fixed number of times, however many posts there are.
func chatCopyViews(by chatseam.Caller, posts []*db.ChatPost) (copied map[string]*chatCopiedJSON, continued map[string][]chatContinuedJSON, err error) {
	if !by.Here() {
		return nil, nil, nil
	}
	reads, channels := chatReader(by), map[string]*db.ChatChannel{}
	readable := func(id string) (*db.ChatChannel, error) {
		c, asked := channels[id]
		if asked {
			return c, nil
		}
		c, err := db.GetChatChannel(id)
		if errors.Is(err, db.ErrChatChannelNotFound) {
			c, err = nil, nil
		}
		if err == nil && c != nil {
			var can bool
			if can, err = reads(c); !can {
				c = nil
			}
		}
		channels[id] = c
		return c, err
	}
	var sources []string
	for _, p := range posts {
		if p.Copied != nil {
			sources = append(sources, p.Copied.Post)
		}
	}
	there := map[string]bool{}
	if len(sources) > 0 {
		found, err := db.FindChatPosts(sources)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range found {
			there[p.ID] = p.DeletedAt.IsZero()
		}
	}
	copied, continued = map[string]*chatCopiedJSON{}, map[string][]chatContinuedJSON{}
	for _, p := range posts {
		from := p.Copied
		if from == nil {
			continue
		}
		origin := p.Origin()
		view := &chatCopiedJSON{Author: origin.Author, AuthorName: core.ChatShownAuthor(origin), WrittenAt: core.Rfc3339(origin.CreatedAt), By: core.ChatShownAuthor(core.ChatMadeBy(p)),
			Copy: from.Copy, N: from.Ordinal, Of: from.Of}
		if c, err := readable(from.Channel); err != nil {
			return nil, nil, err
		} else if c != nil && there[from.Post] {
			view.Post = from.Post
		} else if c != nil && from.Post != "" {
			view.Gone = true
		}
		copied[p.ID] = view
	}
	threads, err := db.ChatContinuedIn(posts)
	if err != nil {
		return nil, nil, err
	}
	for id, list := range threads {
		for _, t := range list {
			c, err := readable(t.Channel)
			if err != nil {
				return nil, nil, err
			}
			if c != nil {
				continued[id] = append(continued[id], chatContinuedJSON{Thread: t.Thread, Name: t.Name, Channel: c.ID, Address: chatAddress(c), Posts: t.Posts})
			}
		}
	}
	return copied, continued, nil
}

// chatCopyText is a copy's text with whose words it has in front, for whoever reads the text alone.
func chatCopyText(p *db.ChatPost) string {
	if !p.DeletedAt.IsZero() {
		return p.Body
	}
	if p.Copied == nil {
		if plain := chatPlainStart(p.Body); chatBeginsAsCopy(plain) {
			return "> " + plain // no other text begins like a copy
		}
		return p.Body
	}
	return chatCopyHead(p) + "\n" + p.Body
}

const chatCopyMark = "[copied:"

// chatPlainStart is the text as a reader sees it begin: without what does not show.
func chatPlainStart(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text))
}

// chatQuotedPiece begins with "> ", right before what shows first.
func chatQuotedPiece(piece []db.ChatPiece) (out []db.ChatPiece) {
	for _, one := range piece {
		if len(out) == 0 {
			one.Text = strings.TrimLeftFunc(one.Text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
			if one.Text == "" {
				continue
			}
			one.Text = "> " + one.Text
		}
		out = append(out, one)
	}
	return out
}

func chatBeginsAsCopy(plain string) bool {
	return len(plain) >= len(chatCopyMark) && strings.EqualFold(plain[:len(chatCopyMark)], chatCopyMark)
}

func chatCopyHead(p *db.ChatPost) string {
	origin := p.Origin()
	return fmt.Sprintf("%s %s, %s UTC]", chatCopyMark, cmp.Or(core.ChatShownAuthor(origin), origin.Author), origin.CreatedAt.UTC().Format("2006-01-02 15:04"))
}

// chatCopyPiece is a stretch of the post's text for a reader who gets no Copied with it.
func chatCopyPiece(by chatseam.Caller, p *db.ChatPost, piece []db.ChatPiece) []db.ChatPiece {
	if !by.Agent() {
		piece = chatUncoveredPiece(p.Body, piece)
	}
	if by.Here() {
		return piece
	}
	if p.Copied == nil {
		var all strings.Builder
		for _, one := range piece {
			all.WriteString(one.Text)
		}
		if chatBeginsAsCopy(chatPlainStart(all.String())) {
			return chatQuotedPiece(piece)
		}
		return piece
	}
	return append([]db.ChatPiece{{Text: chatCopyHead(p) + " "}}, piece...)
}

// chatUncoveredPiece is the piece of the text without what the text covers. What was found in
// there is only said to be in a spoiler.
func chatUncoveredPiece(body string, piece []db.ChatPiece) []db.ChatPiece {
	covered := agentwire.ChatSpoilers(body)
	if len(covered) == 0 || len(piece) == 0 {
		return piece
	}
	// The dots at its ends are not the text's.
	piece = slices.Clone(piece)
	first, last := &piece[0], &piece[len(piece)-1]
	before, after := strings.HasPrefix(first.Text, "…"), strings.HasSuffix(last.Text, "…")
	first.Text = strings.TrimPrefix(first.Text, "…")
	last.Text = strings.TrimSuffix(last.Text, "…")
	var all strings.Builder
	for _, one := range piece {
		all.WriteString(one.Text)
	}
	at := strings.Index(body, all.String())
	if at < 0 {
		return []db.ChatPiece{{Text: agentwire.ChatSpoilerWord}}
	}
	var out []db.ChatPiece
	said := -1 // the last one that is named in out
	for _, one := range piece {
		from, to := at, at+len(one.Text)
		at = to
		for i, s := range covered {
			if s.To <= from || s.From >= to {
				continue
			}
			if s.From > from {
				out = append(out, db.ChatPiece{Text: one.Text[:s.From-from], Match: one.Match})
				one.Text, from = one.Text[s.From-from:], s.From
			}
			if said != i {
				out, said = append(out, db.ChatPiece{Text: s.Shown(), Match: one.Match}), i
			} else if one.Match {
				out[len(out)-1].Match = true
			}
			cut := min(s.To, to) - from
			one.Text, from = one.Text[cut:], from+cut
		}
		if one.Text != "" {
			out = append(out, one)
		}
	}
	if before && len(out) > 0 {
		out[0].Text = "…" + out[0].Text
	}
	if after && len(out) > 0 {
		out[len(out)-1].Text += "…"
	}
	return out
}
