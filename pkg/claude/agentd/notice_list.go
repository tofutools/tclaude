package agentd

import (
	"fmt"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// What waits for an agent, oldest first: the list of a summary notice, and of
// `tclaude agent inbox status`.

const (
	noticeListMax    = 10
	noticeSubjectMax = 60
)

// waitingItem is a message, or the posts of one thread or direct message.
type waitingItem struct {
	// Kind is "message", "thread" or "direct".
	Kind     string    `json:"kind"`
	Messages []int64   `json:"messages"`
	At       time.Time `json:"at"`
	Newest   time.Time `json:"newest"`
	From     string    `json:"from"`
	FromID   string    `json:"from_id,omitempty"`
	Outside  bool      `json:"outside,omitempty"`
	Operator bool      `json:"operator"`
	Group    string    `json:"group,omitempty"`
	Subject  string    `json:"subject,omitempty"`
	Channel  string    `json:"channel,omitempty"`
	Thread   string    `json:"thread,omitempty"`
	Posts    int       `json:"posts,omitempty"`
	Authors  int       `json:"authors,omitempty"`
	// Whole is ChatUnseen.Whole of the thread.
	Whole    int  `json:"whole,omitempty"`
	AsksYou  bool `json:"asks_you"`
	NamesYou bool `json:"names_you"`
	// Confirm: a thread is proposed as done, and the agent is to confirm it.
	Confirm    bool   `json:"confirm,omitempty"`
	Read       string `json:"read"`
	fromNotice string
	// there: the thread is on another machine, and Posts counts the messages alone.
	there bool
}

// waitingItems makes the list of messages, which are oldest first.
func waitingItems(msgs []*db.AgentMessage) ([]*waitingItem, error) {
	groups := map[int64]string{}
	if all, err := db.ListAgentGroups(); err == nil {
		for _, g := range all {
			groups[g.ID] = g.Name
		}
	}
	out, byPlace := []*waitingItem{}, map[string]*waitingItem{}
	for _, m := range msgs {
		if core.ChatIsOffFor(m) {
			continue
		}
		item, place, err := waitingItemOf(m, groups)
		if err != nil {
			return nil, err
		}
		first := byPlace[place]
		if place == "" || first == nil {
			out = append(out, item)
			byPlace[place] = item
			continue
		}
		first.Messages = append(first.Messages, m.ID)
		if item.there {
			first.Posts++
		}
		first.Newest, first.From, first.FromID, first.fromNotice, first.Outside = item.Newest, item.From, item.FromID, item.fromNotice, item.Outside
		first.Operator = first.Operator || item.Operator
		first.AsksYou, first.NamesYou = first.AsksYou || item.AsksYou, first.NamesYou || item.NamesYou
		first.Confirm = first.Confirm || item.Confirm
	}
	return out, nil
}

// waitingItemOf returns the message's item, and for posts the place that they share.
func waitingItemOf(m *db.AgentMessage, groups map[int64]string) (*waitingItem, string, error) {
	item := &waitingItem{Kind: "message", Messages: []int64{m.ID}, At: m.CreatedAt, Newest: m.CreatedAt, Group: groups[m.GroupID],
		Read: fmt.Sprintf("tclaude agent inbox read %d", m.ID)}
	if n := theChat.Notices.OfThere(m); n != nil {
		item.Kind, item.Channel, item.Thread, item.From, item.fromNotice = "thread", n.Address(), n.ThreadThere(), n.AuthorName(), n.AuthorName()
		item.Outside, item.there, item.Posts = true, true, 1
		open := n.Row().Why == db.ChatWakeAsked && !n.Row().Settled && !n.Ended()
		item.AsksYou, item.Confirm, item.NamesYou, item.Read = open && !n.Row().Confirm, open && n.Row().Confirm, n.Row().Why == db.ChatWakeNamed, "tclaude agent chat thread "+n.ThreadThere()
		return item, n.Row().Peer + " " + n.Row().Thread, nil
	}
	var post *db.ChatPost
	closed := false
	if m.Body == "" {
		wake, err := theChat.Notices.Of(m)
		if err != nil {
			return nil, "", err
		}
		if wake != nil {
			post, closed = wake.Posts()[len(wake.Posts())-1].Post, wake.Closed()
			for _, p := range wake.Posts() {
				item.NamesYou = item.NamesYou || p.Why == db.ChatWakeNamed
			}
			item.AsksYou, item.Confirm = wake.Why() == db.ChatWakeAsked, wake.Why() == db.ChatWakeProposed
		}
	} else if chatEnabled() {
		var err error
		if post, err = db.ChatPostOfMessage(m.ID); err != nil {
			return nil, "", err
		}
		if post != nil {
			to, err := db.ChatPostConfirmer(post)
			if err != nil {
				return nil, "", err
			}
			item.Confirm = to == m.ToAgent && to != ""
		}
	}
	if post == nil || closed || m.ToAgent == "" {
		item.sender(m)
		item.Subject = m.Subject
		if strings.TrimSpace(item.Subject) == "" {
			item.Subject = m.Body
		}
		return item, "", nil
	}
	c, err := db.GetChatChannel(post.ChannelID)
	if err != nil {
		return nil, "", err
	}
	item.Group, item.Channel = c.GroupName, theChat.Reads.Address(c)
	item.FromID, item.From, item.fromNotice = post.Author, post.AuthorName, core.ChatAuthorLabel(post)
	if core.ChatFromOutside(post) {
		item.From, item.Outside = core.ChatShownAuthor(post), true
		item.fromNotice = item.From
	}
	item.Operator = post.Author == db.ChatOperator
	root := post.Thread()
	if c.Kind == db.ChatDirect && post.RootID == "" {
		root = ""
	}
	seen, err := db.ChatUnseenIn(m.ToAgent, c.ID, root, 0)
	if err != nil {
		return nil, "", err
	}
	item.Posts, item.Authors = seen.Posts, seen.Authors
	if root == "" {
		item.Kind, item.Group = "direct", ""
		item.Read = fmt.Sprintf("tclaude agent chat history %s --after %d", c.ID, seen.After)
	} else {
		item.Kind, item.Thread = "thread", root
		item.Read = fmt.Sprintf("tclaude agent chat thread %s --after %d", root, seen.After)
		if item.Whole = seen.Whole; item.Whole > 0 {
			item.Read = core.ThreadFirstRead(root, item.Whole)
		}
	}
	return item, c.ID + " " + root, nil
}

func (i *waitingItem) sender(m *db.AgentMessage) {
	switch remote, _ := remoteSenderLabel(m.ID); {
	case db.IsOperatorAgentMessage(m.ID):
		i.From, i.fromNotice, i.Operator = "the operator", "the operator", noticeFromOperator(m)
	case remote != "":
		i.From, i.fromNotice = remote, remote
	case m.FromConv == "" && m.FromAgent == "":
		i.From, i.fromNotice = "tclaude", "tclaude"
	default:
		i.FromID, i.From = m.FromAgent, agentwire.SenderTitle(m.FromConv)
		i.fromNotice = agentwire.MessageSenderLabel(m.FromConv, m.FromAgent)
	}
}

func noticeTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

func (i *waitingItem) line(now time.Time) string {
	// The id is kept whole behind a name that is cut.
	name, id, hasID := strings.Cut(i.fromNotice, " (")
	if i.Outside {
		// All of it is the name: one may have a bracket in it.
		name, hasID = i.fromNotice, false
	}
	name = core.NoticeName(name, core.NoticeNameMax)
	if i.Outside {
		name += agentwire.ChatOutsideMark
	}
	from := name
	if hasID {
		from += " (" + core.NoticeField(id, 40)
	}
	at := noticeTime(i.At, now)
	if i.Kind == "message" {
		if i.Group != "" && !i.Operator {
			from += " in " + core.NoticeField(i.Group, core.NoticeNameMax)
		}
		return fmt.Sprintf("#%d  %s  %s: \"%s\"  → %s", i.Messages[0], at, from, core.NoticeField(i.Subject, noticeSubjectMax), i.Read)
	}
	news := fmt.Sprintf("%d new since %s", i.Posts, at)
	if i.Kind == "direct" {
		return fmt.Sprintf("direct with %s  %s  → %s", from, news, i.Read)
	}
	why := "a thread you are in"
	if i.AsksYou {
		why = "asks you"
	} else if i.Confirm {
		why = "you confirm that it is done"
	} else if i.NamesYou {
		why = "names you"
	}
	switch {
	case i.Authors == 2:
		from = name + " and 1 other"
	case i.Authors > 2:
		from = fmt.Sprintf("%s and %d others", name, i.Authors-1)
	}
	if i.Whole > 0 {
		news += fmt.Sprintf(" in %d posts that you have not been in", i.Whole)
	}
	return fmt.Sprintf("%s %s  %s  %s, from %s  → %s", core.NoticeField(i.Channel, 2*core.NoticeNameMax), i.Thread, why, news, from, i.Read)
}

// summaryNotice tells of several at once, in one text without theirs. intro comes
// before the count; older is how many others the agent was told of and did not read.
func summaryNotice(intro string, items []*waitingItem, older int, now time.Time) string {
	n := 0
	for _, i := range items {
		n += len(i.Messages)
	}
	var b strings.Builder
	oldest, newest := messageRange(items)
	fmt.Fprintf(&b, "[system: %s%d messages wait for you (#%d to #%d), oldest first", intro, n, oldest, newest)
	if older > 0 {
		fmt.Fprintf(&b, ", and %d older unread", older)
	}
	b.WriteString("; read them in the order you choose. All: tclaude agent inbox status]")
	shown := items[:min(len(items), noticeListMax)]
	for _, i := range shown {
		b.WriteString("\n  " + i.line(now))
	}
	if rest := items[len(shown):]; len(rest) > 0 {
		operator, asks, newest := 0, 0, rest[0].Newest
		for _, i := range rest {
			if i.Operator {
				operator++
			} else if i.AsksYou {
				asks++
			}
			if i.Newest.After(newest) {
				newest = i.Newest
			}
		}
		fmt.Fprintf(&b, "\n  … and %d more", len(rest))
		if operator > 0 {
			fmt.Fprintf(&b, ", %d of them from the operator", operator)
		}
		if asks > 0 {
			fmt.Fprintf(&b, ", %d of them asking you", asks)
		}
		b.WriteString(", the newest " + noticeTime(newest, now))
	}
	return b.String()
}

// messageRange gives the lowest and the highest number. The hook that marks a notice
// as taken finds it by the highest.
func messageRange(items []*waitingItem) (oldest, newest int64) {
	for _, i := range items {
		for _, m := range i.Messages {
			if oldest == 0 || m < oldest {
				oldest = m
			}
			newest = max(newest, m)
		}
	}
	return oldest, newest
}

// olderUnread counts what the agent was told of before and has not read.
func olderUnread(convID string) int {
	msgs, err := db.ListUnreadInboxForActor(convID, peerAgentID(convID), inboxStatusMax)
	if err != nil {
		return 0
	}
	n := 0
	for _, m := range msgs {
		if !m.DeliveredAt.IsZero() && !core.ChatIsOffFor(m) {
			n++
		}
	}
	return n
}
