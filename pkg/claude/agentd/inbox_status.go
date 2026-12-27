package agentd

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// inboxStatusMax bounds what one answer lists.
const inboxStatusMax = 1000

// inboxStatusThreads is how many of a channel's threads an answer has, and inboxStatusTitle how
// long their titles are: an agent that was away for a month has thousands of them.
const (
	inboxStatusThreads = 3
	inboxStatusTitle   = 80
)

type inboxStatusChannel struct {
	Channel string `json:"channel"`
	Posts   int    `json:"posts"`
	Read    string `json:"read"`
	// Threads are the first of those that they are in: those that concern the agent before the
	// others, the newest first. ThreadCount is how many there are, ThreadsWithYou how many of them
	// it wrote in or has a task of.
	Threads        []inboxStatusThread `json:"threads"`
	ThreadCount    int                 `json:"thread_count"`
	ThreadsWithYou int                 `json:"threads_with_you"`
}

type inboxStatusThread struct {
	Thread string `json:"thread"`
	// Title is its name, or else the first line of its first post, cut.
	Title string `json:"title"`
	// Outside: the title is of a post that was written on another machine.
	Outside bool `json:"outside,omitempty"`
	Posts   int  `json:"posts"`
	// Wrote: the agent wrote in it. Task is an open task of the agent that is linked to it.
	Wrote bool   `json:"you_wrote,omitempty"`
	Task  string `json:"your_task,omitempty"`
	Read  string `json:"read"`
}

// inboxStatusThreadOf names the command that reads what is new: a new first post is read with
// its channel.
func inboxStatusThreadOf(t db.ChatFreshThread, readChannel string) inboxStatusThread {
	read := "tclaude agent chat thread " + t.RootID + " --unread"
	if t.FirstNew {
		read = readChannel
	}
	title, _, _ := strings.Cut(strings.TrimSpace(t.Body), "\n")
	_, elsewhere := db.ParseChatElsewhere(t.Author)
	return inboxStatusThread{Thread: t.RootID, Outside: elsewhere && t.Name == "", Title: truncateRunes(cmp.Or(t.Name, strings.TrimSpace(title)), inboxStatusTitle-1), Posts: t.Posts, Wrote: t.Wrote, Task: t.Task, Read: read}
}

// handleInboxStatus answers all that waits for an agent, oldest first, as the summary
// notice does. It marks nothing as read. An agent that asks for itself is told of the
// reactions to its posts, once.
func handleInboxStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	conv, _, ok := requireInboxAccess(w, r)
	if !ok {
		return
	}
	agentID := peerAgentID(conv)
	msgs, err := db.ListUnreadInboxForActor(conv, agentID, inboxStatusMax)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	slices.SortFunc(msgs, func(a, b *db.AgentMessage) int { return cmp.Compare(a.ID, b.ID) })
	items, err := waitingItems(msgs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	lines := []string{}
	listed := map[string]bool{}
	for _, i := range items {
		lines = append(lines, i.line(noticeNow()))
		listed[i.Channel] = true
	}
	// What is new in channels and not meant for the agent. It is told of the rest.
	// Another agent that asks hears only of channels that it can read itself.
	channels := []inboxStatusChannel{}
	if agentID != "" && chatEnabled() {
		var unread map[string]*db.ChatUnread
		readable, err := chatReadableIDs(agentID)
		if err == nil {
			unread, err = db.ChatUnreadOf(agentID, readable)
		}
		threads := map[string][]db.ChatFreshThread{}
		if err == nil {
			var fresh []db.ChatFreshThread
			fresh, err = db.ListChatFreshThreads(agentID, readable, inboxStatusThreads)
			for _, t := range fresh {
				threads[t.ChannelID] = append(threads[t.ChannelID], t)
			}
		}
		var by chatCaller
		if err == nil {
			by, err = chatCallerOf(r)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		for _, id := range slices.Sorted(maps.Keys(unread)) {
			if unread[id].Posts == 0 {
				continue
			}
			c, err := db.GetChatChannel(id)
			if err != nil || (c.Kind == db.ChatDirect && listed[chatAddress(c)]) {
				continue
			}
			if by.ID != agentID {
				reads, err := chatReads(r, by, c)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "io", err.Error())
					return
				}
				if !reads {
					continue
				}
			}
			one := inboxStatusChannel{Channel: chatAddress(c), Posts: unread[id].Posts, Threads: []inboxStatusThread{},
				Read: fmt.Sprintf("tclaude agent chat history %s --unread", chatShellArg(chatAddress(c)))}
			for _, t := range threads[id] {
				one.Threads = append(one.Threads, inboxStatusThreadOf(t, one.Read))
				one.ThreadCount, one.ThreadsWithYou = t.Threads, t.Yours
			}
			channels = append(channels, one)
		}
	}
	out := map[string]any{"waiting": items, "lines": lines, "channels": channels, "more": len(msgs) == inboxStatusMax}
	if caller := confirmedAgentConv(r); caller != "" && sameActor(caller, conv) {
		// Told once, here or with a notice, and only to the agent itself.
		line, told := reactionNews(agentID)
		if line != "" {
			out["reactions"] = line
		}
		told()
		if by, err := chatCallerOf(r); err == nil && by.agent() && chatEnabled() {
			if over := chatOverPRLines(r, by); len(over) > 0 {
				out["prs_over"] = over
			}
		}
		if status := operatorStatus(); status != nil {
			out["operator"] = map[string]any{"name": operatorCalled(), "status": status}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// chatShellArg quotes an address for a command line, when a group's name needs it.
func chatShellArg(s string) string {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(":/-_.", r):
		default:
			return clcommon.ShellQuoteArg(s)
		}
	}
	return s
}
