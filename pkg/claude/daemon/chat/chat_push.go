package chat

import (
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/notify"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// A post that is meant for the operator goes to their devices (push.go): a direct
// message, one that names or asks them, or an answer in their own thread. It waits a moment first: a
// page that shows it marks it read meanwhile, and what is read is not pushed.

// chatPushDelay is longer than an open page takes to show a post and say so, also
// when it has no live connection and asks every two seconds.
const chatPushDelay = 5 * time.Second

type chatPush struct {
	post string
	// there is a notice of a post on another machine, instead of post.
	there *db.ChatNoticeThere
	due   time.Time
}

// chatPushQueue holds the posts that wait. It is not stored: what a restart
// loses still has its mark in the chat.
type chatPushQueue struct {
	mu    sync.Mutex
	posts []chatPush
}

var chatPushes chatPushQueue

// add takes every new post; whom it is meant for is looked at when it is due.
func (q *chatPushQueue) add(p *db.ChatPost) {
	if p.Author != db.ChatOperator {
		q.wait(chatPush{post: p.ID})
	}
}

// addThere takes a notice for the operator about a post on another machine.
func (q *chatPushQueue) addThere(n db.ChatNoticeThere) { q.wait(chatPush{there: &n}) }

func (q *chatPushQueue) wait(p chatPush) {
	if cfg, err := config.Load(); err != nil || !cfg.Notifications.PushWanted(config.PushChatPosts) {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	p.due = core.PushClock().Add(chatPushDelay)
	q.posts = append(q.posts, p)
}

// take returns the posts that are due, oldest first.
func (q *chatPushQueue) take(now time.Time) []chatPush {
	q.mu.Lock()
	defer q.mu.Unlock()
	var due, rest []chatPush
	for _, p := range q.posts {
		if p.due.After(now) {
			rest = append(rest, p)
		} else {
			due = append(due, p)
		}
	}
	q.posts = rest
	return due
}

// release queues a push for every due post that the operator has not seen.
func (q *chatPushQueue) release(now time.Time) {
	var there []db.ChatNoticeThere
	for _, p := range q.take(now) {
		came := p.due.Add(-chatPushDelay)
		if p.there != nil {
			if !chatCameMutedThere(*p.there, came) {
				there = append(there, *p.there)
			}
		} else if err := pushChatPost(p.post, came); err != nil {
			slog.Warn("push: a post of the chat", "post", p.post, "err", err)
		}
	}
	if len(there) > 0 {
		// Not here: no push waits for another machine.
		core.GoBackground(func() { pushChatNoticesThere(there) })
	}
}

func pushChatPost(id string, came time.Time) error {
	if cfg, err := config.Load(); err != nil || !cfg.ChatEnabled() {
		return err
	}
	p, err := db.GetChatPost(id)
	if err != nil {
		return err
	}
	if wants, err := db.ChatPostWaitsUnseen(db.ChatOperator, p); err != nil || !wants {
		return err
	}
	if muted, err := db.ChatPostMuted(p, came); err != nil || muted {
		return err
	}
	conv, err := db.CurrentConvForAgent(p.Author)
	if err != nil {
		return err
	}
	if !notify.AllowedForConv(conv) {
		return nil // the operator muted the agent, or its group
	}
	c, err := db.GetChatChannel(p.ChannelID)
	if err != nil {
		return err
	}
	who := strings.TrimSpace(core.ChatShownAuthor(core.ChatMadeBy(p)))
	if who == "" {
		who = core.ChatParticipantName(p.Author)
	}
	if _, elsewhere := db.ParseChatElsewhere(p.Author); !elsewhere && strings.HasPrefix(p.Author, "agt_") {
		if conv == "" { // deleted since
			who = ""
		}
		who = notify.Sender{Conv: conv, Title: who}.PushName()
	}
	what, place, link := " named you", "# "+c.Name, "/chat/"+c.ID
	confirms, err := db.ChatPostConfirmer(p)
	if err != nil {
		return err
	}
	proposes := confirms == db.ChatOperator
	switch {
	case p.Source == db.ChatSourceStart:
		// The entry is tclaude's, and begins with the agent's name.
		who, _, _ = strings.Cut(p.Body, chatStartFailedWords)
		what = chatStartFailedWords
	case p.Copied != nil:
		what = " copied a post of yours into a new thread"
	case p.Asks == db.ChatOperator:
		what = " asks you"
	case c.Kind == db.ChatDirect:
		what = " wrote to you"
	case proposes:
		what = " thinks a thread is done"
	case p.RootID != "":
		mentions, err := db.ChatMentionsOf([]*db.ChatPost{p})
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(mentions[p.ID], func(m db.ChatMention) bool {
			return m.Participant == db.ChatOperator || m.Participant == db.ChatEveryone
		}) {
			what = " answered in your thread"
		}
	}
	switch c.Kind {
	case db.ChatDirect:
		place = "direct message"
	case db.ChatMain:
		place = "# " + c.GroupName
	}
	// A question opens where it is answered, an answer where it was given.
	if p.Asks == db.ChatOperator || p.RootID != "" {
		link += "/" + p.Thread()
	}
	notify.SendChatPost(c.ID, who+what, place, link)
	return nil
}
