package core

import (
	"fmt"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ThreadFirstPosts is how many of a thread's last answers an agent is told to read
// when it was never in it, besides the first post, which always comes with them.
const ThreadFirstPosts = 10

func ThreadFirstRead(thread string, whole int) string {
	if whole > ThreadFirstPosts+1 {
		return fmt.Sprintf("tclaude agent chat thread %s -n %d", thread, ThreadFirstPosts)
	}
	return "tclaude agent chat thread " + thread
}

// DirectAfterUnread is the notice of a direct message when older ones there were not
// read: without its text, and with how to read them all. ok is false when there are none.
func DirectAfterUnread(m *db.AgentMessage) (text string, ok bool) {
	if m.ToAgent == "" || NoticeGap() == 0 || !ChatEnabled() {
		return "", false
	}
	post, err := db.ChatPostOfMessage(m.ID)
	if err != nil || post == nil {
		return "", false
	}
	root := post.RootID
	unseen, err := db.ChatUnseenIn(m.ToAgent, post.ChannelID, root, post.Seq)
	if err != nil || unseen.Posts == 0 {
		return "", false
	}
	from := ChatAuthorLabel(post)
	if !PasteSafeLine(from) || strings.ContainsAny(from, "];") {
		from = post.Author
	}
	read := fmt.Sprintf("tclaude agent chat history %s --after %d", post.ChannelID, unseen.After)
	if root != "" {
		read = fmt.Sprintf("tclaude agent chat thread %s --after %d", root, unseen.After)
	}
	older := "an older one"
	if unseen.Posts > 1 {
		older = fmt.Sprintf("%d older ones", unseen.Posts)
	}
	return fmt.Sprintf("[system: new agent message #%d from %s for you; you have not read %s here, read them all before you answer: %s]", m.ID, from, older, read), true
}

func ChatAuthorLabel(p *db.ChatPost) string {
	if p.Author == db.ChatOperator {
		if name := db.OperatorName(); name != "" {
			return name + " (the human operator)" + ChatOperatorAt(p)
		}
		return "the human operator" + ChatOperatorAt(p)
	}
	if ChatFromOutside(p) {
		return ChatShownAuthor(p) + agentwire.ChatOutsideMark
	}
	name := agentwire.NoticeSenderName(p.AuthorName)
	if name == "" {
		return p.Author
	}
	return name + " (" + p.Author + ")"
}

// ChatIsOffFor: the message only tells of posts, and the chat was switched off
// since. It waits.
func ChatIsOffFor(m *db.AgentMessage) bool {
	if m.Body != "" {
		return false
	}
	if ChatEnabled() {
		return false
	}
	posts, err := db.ChatWakesOf(m.ID)
	return err == nil && len(posts) > 0
}

func ChatEnabled() bool {
	cfg, _ := config.Load()
	return cfg.ChatEnabled()
}
