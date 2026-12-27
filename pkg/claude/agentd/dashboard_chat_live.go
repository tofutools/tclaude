package agentd

import (
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// The Chat tab's live updates: a socket per open tab that says which channels
// have a new version, so that the tab reads them right away. It never carries
// a post, a name or an address. A tab without a socket compares the versions
// in the channel list instead.

const chatLiveMaxSubscribers = 256

// chatLiveChanges is one message: the changed channels' versions by id, and
// the channels that are gone. With nothing in it a read mark changed.
type chatLiveChanges struct {
	Type     string           `json:"type"` // "changed"
	Channels map[string]int64 `json:"channels,omitempty"`
	Gone     []string         `json:"gone,omitempty"`
	// Tasks are the board tasks that changed, whatever the board: posts name them. AllTasks
	// is in the first message: any task can have changed before the socket opened.
	Tasks    []string `json:"tasks,omitempty"`
	AllTasks bool     `json:"all_tasks,omitempty"`
}

// chatLiveDiff says what changed between two readings of the versions.
func chatLiveDiff(before, now map[string]int64) (out chatLiveChanges, changed bool) {
	out = chatLiveChanges{Type: "changed", Channels: map[string]int64{}}
	for id, version := range now {
		if old, known := before[id]; !known || old != version {
			out.Channels[id] = version
		}
	}
	for id := range before {
		if _, still := now[id]; !still {
			out.Gone = append(out.Gone, id)
		}
	}
	return out, len(out.Channels)+len(out.Gone) > 0
}

// chatLiveHub wakes the open sockets. A socket that is still busy gets one
// wake for everything that happened meanwhile.
type chatLiveHub struct {
	sync.Mutex
	subs map[chan struct{}]struct{}
}

var chatLive = &chatLiveHub{subs: map[chan struct{}]struct{}{}}

func init() { db.OnChatChange(chatLive.publish) }

func (h *chatLiveHub) subscribe() (wake chan struct{}, ok bool) {
	h.Lock()
	defer h.Unlock()
	if len(h.subs) >= chatLiveMaxSubscribers {
		return nil, false
	}
	wake = make(chan struct{}, 1)
	h.subs[wake] = struct{}{}
	return wake, true
}

func (h *chatLiveHub) unsubscribe(wake chan struct{}) {
	h.Lock()
	defer h.Unlock()
	delete(h.subs, wake)
}

func (h *chatLiveHub) publish() {
	h.Lock()
	defer h.Unlock()
	for wake := range h.subs {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// GET /api/chat/live. The first message has every channel, so that whatever
// happened before the socket opened is seen too. While there is no channel at
// all, nothing is sent.
func handleDashboardChatLive(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	chatRoute(serveChatLive)(w, asDashboardHumanPeer(r))
}

// serveChatLive takes no agents (only the dashboard opens it), so that it lasts at most as long as
// the login.
func serveChatLive(w http.ResponseWriter, r *http.Request, _ chatCaller) {
	wake, ok := chatLive.subscribe()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "busy", "too many live chat connections")
		return
	}
	defer chatLive.unsubscribe(wake)
	ws, err := upgradeTerminalWebSocket(w, r)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	ws.SetReadLimit(512)
	gone := liveSocketGone(ws)
	ping := time.NewTicker(drawingBoardLivePingEvery)
	defer ping.Stop()

	readMarks := func() int64 { return db.ChatReadChanges() + db.OperatorNoticeChanges() }
	sent, marks := map[string]int64{}, readMarks()
	first := true
	_, taskEvent, err := db.GroupTaskChangesSince(-1)
	if err != nil {
		return
	}
	// send reports whether the socket is still of use. When the versions
	// cannot be read, the next wake or ping compares again.
	send := func() bool {
		if cfg, _ := config.Load(); !cfg.ChatEnabled() {
			return false
		}
		if login, remote := r.Context().Value(remoteAuthedCtxKey{}).(remoteAuthSession); remote && !login.ExpiresAt.IsZero() && !time.Now().Before(login.ExpiresAt) {
			return false // it has to log in anew
		}
		// Before the versions: what comes between is found the next time.
		marksNow := readMarks()
		now, err := db.ChatVersions()
		if err != nil {
			return true
		}
		changes, changed := chatLiveDiff(sent, now)
		tasks, last, err := db.GroupTaskChangesSince(taskEvent)
		if err != nil {
			return true
		}
		if !changed && marks == marksNow && len(tasks) == 0 {
			return true
		}
		changes.Tasks, changes.AllTasks = tasks, first
		_ = ws.SetWriteDeadline(time.Now().Add(drawingBoardLiveWriteWait))
		if err := ws.WriteJSON(changes); err != nil {
			return false
		}
		sent, marks, taskEvent, first = now, marksNow, last, false
		return true
	}
	for ok := send(); ok; {
		select {
		case <-gone:
			return
		case <-wake:
			ok = send()
		case <-ping.C:
			// Not every change wakes the sockets (OnChatChange).
			ok = send() && ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(drawingBoardLiveWriteWait)) == nil
		}
	}
}

// dashboardChat is the snapshot's part of the chat, absent while it is off.
type dashboardChat struct {
	// Waiting is how many open threads wait for the operator.
	Waiting int `json:"waiting"`
	// Confirm is how many threads the operator is to confirm as done.
	Confirm int `json:"confirm"`
	// ClickOpensThread is chat.click_opens_thread, with every snapshot so that a change
	// needs no reload.
	ClickOpensThread bool `json:"click_opens_thread,omitempty"`
	// ClickOpensTask is chat.click_opens_task, in the same way.
	ClickOpensTask bool `json:"click_opens_task,omitempty"`
	// FoldLong is chat.fold_long, in the same way.
	FoldLong bool `json:"fold_long,omitempty"`
	// FormatOnPhone is chat.format_on_phone, in the same way.
	FormatOnPhone bool `json:"format_on_phone,omitempty"`
	// UndoSeconds is chat.undo_seconds, in the same way.
	UndoSeconds int `json:"undo_seconds"`
	// DirectShown is chat.direct_shown, in the same way.
	DirectShown int `json:"direct_shown"`
	// Smileys is chat.smileys, in the same way.
	Smileys bool `json:"smileys"`
	// OperatorName is what the operator calls themselves, absent while they have not said:
	// an agent whose name begins with it is written by its id.
	OperatorName string `json:"operator_name,omitempty"`
	// Unread, Groups and Agents are what is new for the operator (chat_marks.go).
	chatNewsJSON
}

func collectChatSnapshot(cfg *config.Config) *dashboardChat {
	if !cfg.ChatEnabled() {
		return nil
	}
	// A count that cannot be read shows no badge.
	waiting, err := db.CountChatWaiting(db.ChatOperator)
	if err != nil {
		slog.Debug("snapshot: counting the chat threads that wait for the operator failed", "error", err)
	}
	confirm, err := db.CountChatProposals(db.ChatOperator)
	if err != nil {
		slog.Debug("snapshot: counting the chat threads that the operator is to confirm failed", "error", err)
	}
	news := chatNews.read(waiting + confirm)
	news.addThere()
	return &dashboardChat{Waiting: waiting, Confirm: confirm, ClickOpensThread: cfg.ChatClickOpensThread(), ClickOpensTask: cfg.ChatClickOpensTask(), FoldLong: cfg.ChatFoldLong(), FormatOnPhone: cfg.ChatFormatOnPhone(), UndoSeconds: cfg.ChatUndoSeconds(), DirectShown: cfg.ChatDirectShown(), Smileys: cfg.ChatSmileys(), OperatorName: db.OperatorName(), chatNewsJSON: news}
}
