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

type inboxStatusChannel struct {
	Channel string `json:"channel"`
	Posts   int    `json:"posts"`
	Read    string `json:"read"`
	// Threads are where they are: first those that concern the agent, the newest first.
	Threads []inboxStatusThread `json:"threads"`
}

type inboxStatusThread struct {
	Thread string `json:"thread"`
	// Title is its name, or else the first line of its first post.
	Title string `json:"title"`
	Posts int    `json:"posts"`
	// Wrote: the agent wrote in it. Task is an open task of the agent that is linked to it.
	Wrote bool   `json:"you_wrote,omitempty"`
	Task  string `json:"your_task,omitempty"`
	Read  string `json:"read"`
}

func inboxStatusThreadOf(t db.ChatFreshThread) inboxStatusThread {
	title, _, _ := strings.Cut(strings.TrimSpace(t.Body), "\n")
	return inboxStatusThread{Thread: t.RootID, Title: cmp.Or(t.Name, strings.TrimSpace(title)), Posts: t.Posts, Wrote: t.Wrote, Task: t.Task,
		Read: "tclaude agent chat thread " + t.RootID + " --unread"}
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
	channels := []inboxStatusChannel{}
	if agentID != "" && chatEnabled() {
		var unread map[string]*db.ChatUnread
		readable, err := chatReadableIDs(agentID)
		if err == nil {
			unread, err = db.ChatUnreadOf(agentID, readable)
		}
		threads := map[string][]inboxStatusThread{}
		if err == nil {
			var fresh []db.ChatFreshThread
			fresh, err = db.ListChatFreshThreads(agentID, readable)
			for _, t := range fresh {
				threads[t.ChannelID] = append(threads[t.ChannelID], inboxStatusThreadOf(t))
			}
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
			channels = append(channels, inboxStatusChannel{Channel: chatAddress(c), Posts: unread[id].Posts,
				Read: fmt.Sprintf("tclaude agent chat history %s --unread", chatShellArg(chatAddress(c))), Threads: threads[id]})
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
