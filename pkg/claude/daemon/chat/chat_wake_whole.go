package chat

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// What an agent gets of the chat that perhaps or surely cannot run tclaude, and so cannot
// read there: the posts whole, and before them what it has not seen of the thread.

const (
	// wholePostMaxChars leaves room for the line at the top.
	wholePostMaxChars = core.WholeMailMaxChars - 1024
	// wholeThreadPosts is how many answers of a thread are looked at, at most.
	wholeThreadPosts = 200
)

// unixLines ends each line as a terminal can take it, and as an indent can follow it.
func unixLines(text string) string {
	return strings.NewReplacer("\r\n", "\n", "\u2028", "\n", "\u2029", "\n").Replace(text)
}

func (m *chatWakeMessage) runsTclaude() harness.Runs {
	conv, err := db.CurrentConvForAgent(m.agent)
	if err != nil || conv == "" {
		return harness.RunsYes
	}
	return need.Mail.RunsTclaude(conv)
}

// chatPastesWhole says whether what a post says can be given to such an agent.
func chatPastesWhole(text string) bool {
	return core.PasteSafe(text) && utf8.RuneCountInString(text) <= wholePostMaxChars
}

// chatWhole is what such an agent gets of the posts and of the thread before them.
type chatWhole struct {
	body, earlier string
	// before is how many posts are in earlier.
	before int
	// shown are the posts whose text it gets.
	shown []string
	// failed: what came before could not be read. left: some of the posts are not in it.
	failed, left bool
}

// wholeNudge is nudge for such an agent.
func (m *chatWakeMessage) wholeNudge(messageID int64, head string, runs harness.Runs) (text string, whole bool) {
	w, err := m.whole()
	seen := m.Seen()
	switch {
	case err != nil || w.failed || w.left || w.body == "":
		seen = 0
	case seen == 0 && w.earlier != "" && !m.direct:
		seen = m.posts[len(m.posts)-1].Post.Seq
	}
	switch {
	case runs == harness.RunsNot:
		head += "; you cannot answer in the chat, so answer here: whoever wrote it looks in your terminal"
	case m.silent:
		head += chatCannotAnswerThere
	case m.why == db.ChatWakeProposed:
		head += "; confirm " + core.ChatConfirmWith(m.thread)
	default:
		head += chatAnswerWith(messageID, seen)
	}
	if err != nil || w.body == "" {
		slog.Warn("chat: a post cannot be pasted whole, and whom it wakes perhaps cannot read the chat", "msg_id", messageID, "agent", m.agent, "error", err)
		return fmt.Sprintf("%s] The post cannot be shown here. Read with: tclaude agent inbox read %d", head, messageID), false
	}
	// Said in the brackets, which no post can write in: else one could begin with what looks
	// like the posts of others.
	if w.failed {
		return head + "; there are earlier posts in the thread, which could not be read] " + w.body, true
	}
	if w.earlier == "" {
		return head + "] " + w.body, true
	}
	return fmt.Sprintf("%s; earlier posts of the thread come first, %d of them] %s\n\nThe new post:\n\n%s", head, w.before, w.earlier, w.body), true
}

func (m *chatWakeMessage) whole() (w chatWhole, err error) {
	if m.closed {
		w.body, err = m.text()
		return w, err
	}
	var all []*db.ChatPost
	for _, p := range m.posts {
		all = append(all, p.Post)
	}
	texts, err := chatPostTexts(m.agent, all)
	if err != nil {
		return w, err
	}
	// The newest first, if they do not all fit.
	room, left := wholePostMaxChars, 0
	var bodies []string
	for i := len(all) - 1; i >= 0; i-- {
		text := strings.TrimSpace(unixLines(texts[i]))
		size := utf8.RuneCountInString(text) + 2
		if !core.PasteSafe(text) || size-2 > room {
			left++
			continue
		}
		room -= size
		bodies, w.shown = append(bodies, text), append(w.shown, all[i].ID)
	}
	if len(bodies) == 0 {
		return w, nil
	}
	slices.Reverse(bodies)
	w.body = strings.Join(bodies, "\n\n")
	if left > 0 {
		w.left = true
		w.body += fmt.Sprintf("\n\n(Of these posts %d could not be shown here.)", left)
	}
	if err := m.addEarlier(&w, room); err != nil {
		slog.Warn("chat: the unseen posts of a thread could not be read", "thread", m.thread, "error", err)
		w.failed = true
	}
	return w, nil
}

// addEarlier adds what the agent has not seen of the thread before the last of the posts, as
// much as fits: in a thread that it was never in the first post, and then the newest.
func (m *chatWakeMessage) addEarlier(w *chatWhole, room int) error {
	last := m.posts[len(m.posts)-1].Post
	if last.RootID == "" {
		return nil
	}
	unseen, err := db.ChatUnseenIn(m.agent, last.ChannelID, m.thread, last.Seq)
	if err != nil || unseen.Posts == 0 && unseen.Whole == 0 {
		return err
	}
	page := db.ChatPostPage{Before: last.Seq, Limit: wholeThreadPosts}
	if unseen.Whole == 0 {
		page.After = unseen.After
	}
	posts, err := db.ListChatReplies(m.thread, page)
	if err != nil {
		return err
	}
	total, err := db.CountChatReplies(m.thread, m.agent, page.After, last.Seq)
	if err != nil {
		return err
	}
	root, err := db.GetChatPost(m.thread)
	if err != nil {
		return err
	}
	if root.Seq > page.After && root.DeletedAt.IsZero() && root.Author != m.agent {
		posts = append([]*db.ChatPost{root}, posts...)
		total++
	}
	for _, p := range m.posts {
		if p.Post.Seq > page.After && p.Post.Seq < last.Seq && p.Post.DeletedAt.IsZero() {
			total--
		}
	}
	posts = slices.DeleteFunc(posts, func(p *db.ChatPost) bool {
		return !p.DeletedAt.IsZero() || p.Author == m.agent || slices.ContainsFunc(m.posts, func(w db.ChatWokenBy) bool { return w.Post.ID == p.ID })
	})
	if total <= 0 || len(posts) == 0 {
		return nil
	}
	texts, err := chatPostTexts(m.agent, posts)
	if err != nil {
		return err
	}
	shown := map[int]string{}
	add := func(i int) bool {
		// Indented, so that no text can pass for another author's post.
		text := chatPasteAuthor(posts[i]) + ":\n  " + strings.ReplaceAll(unixLines(texts[i]), "\n", "\n  ")
		if !core.PasteSafe(text) {
			return true
		}
		if size := utf8.RuneCountInString(text) + 2; size <= room {
			shown[i], room = text, room-size
			return true
		}
		return false
	}
	room -= 200 // for the lines around them
	first := 0
	if posts[0].ID == root.ID {
		add(0)
		first = 1
	}
	for i := len(posts) - 1; i >= first && add(i); i-- {
	}
	out := []string{"Before it in this thread:"}
	if left := total - len(shown); left > 0 {
		w.left = true
		out[0] = fmt.Sprintf("Before it in this thread (%d left out):", left)
	}
	for i, p := range posts {
		if text, ok := shown[i]; ok {
			out, w.shown = append(out, text), append(w.shown, p.ID)
		}
	}
	w.earlier, w.before = strings.Join(out, "\n\n"), len(shown)
	return nil
}

// chatToldWhole: the agent was given the thread up to the message's last post, so that the
// next one does not bring it all again, nor another message what was shown with this one.
func chatToldWhole(msg *db.AgentMessage) {
	if msg.Body != "" {
		return
	}
	m, err := chatWakeOf(msg)
	if err != nil || m == nil || m.closed || m.runsTclaude() == harness.RunsYes {
		return
	}
	w, err := m.whole()
	if err == nil && len(w.shown) > 0 {
		err = db.SeenChatPosts(m.agent, w.shown)
	}
	if err == nil && !w.failed {
		last := m.posts[len(m.posts)-1].Post
		err = db.SetChatRead(m.agent, db.ChatReading{ChannelID: last.ChannelID, Thread: m.thread, Seq: last.Seq})
	}
	if err != nil {
		slog.Warn("chat: what an agent was given could not be marked", "thread", m.thread, "agent", m.agent, "error", err)
	}
}
