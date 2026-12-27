package agentd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The chat for linked machines: the open channels of a group here, for whom a link from there
// gives them (chatLinkFromMachine). The link is the only way in. No grant opens these routes, and
// unrestricted trust doesn't either, so that they are no part of what a peer view lists as held or
// left out. Everything here is answered by the chat's own code, for a caller who is not of this
// machine; what is not one of these routes stays closed.

// What a machine can do, all its agents and its operator together. Whom its posts wake counts as
// its mail does (fedInboundMailPerMinute).
const (
	chatPeerReadsPerMinute = 120
	// chatPeerPostsPerMinute counts those that are refused too.
	chatPeerPostsPerMinute = 20
	chatPeerPostsPerDay    = 1000
	chatPeerBytesPerDay    = 16 << 20
	// chatPeerPostBodyLimit holds a post of 64 KiB with JSON's escapes.
	chatPeerPostBodyLimit = 400 << 10
	chatPeerReactsPerDay  = 1000
	// A search, or a page with a filter, costs more than a page: so many at once, and so long each.
	chatPeerSearchesAtOnce = 2
)

// chatPeerSearchTime is a variable for the tests.
var chatPeerSearchTime = 2 * time.Second

// peerChatRoutes are open to a machine's agents as to its operator (agentPeerViewRefusal). {name}
// is the group's identity (grp_…), and so is what stands for it among the agent's groups.
var peerChatRoutes = map[string]func(http.ResponseWriter, *http.Request, chatCaller, *db.AgentGroup){
	"GET /v1/groups/{name}/chat/channels": handlePeerChatChannels,
	"GET /v1/groups/{name}/chat/history":  handlePeerChatHistory,
	"GET /v1/groups/{name}/chat/thread":   handlePeerChatThread,
	"GET /v1/groups/{name}/chat/files":    handlePeerChatFiles,
	"GET /v1/groups/{name}/chat/search":   handlePeerChatSearch,
	"POST /v1/groups/{name}/chat/posts":   handlePeerChatPost,

	"POST /v1/groups/{name}/chat/files":       handlePeerChatFileOffer,
	"POST /v1/groups/{name}/chat/files/piece": handlePeerChatFilePiece,
	"POST /v1/groups/{name}/chat/reactions":   handlePeerChatReaction,
	"POST /v1/groups/{name}/chat/threads":     handlePeerChatThreadState,
}

func addPeerChatRules(rules map[string]peerViewRule) {
	for pattern, handler := range peerChatRoutes {
		rule := peerViewRule{feature: "groups.chat", requires: PermChatRead, group: true, byLink: true}
		serve := func(w http.ResponseWriter, r *http.Request, v *peerView, _ peerViewRule) {
			servePeerChat(w, r, v, handler)
		}
		if strings.HasPrefix(pattern, "GET ") {
			rule.serve = serve
		} else {
			rule.write = serve
		}
		rules[pattern] = rule
	}
}

// servePeerChat finds out who asks and for which group. Without a link that opens the group's
// channels nothing is there, whatever the reason.
func servePeerChat(w http.ResponseWriter, r *http.Request, v *peerView, handler func(http.ResponseWriter, *http.Request, chatCaller, *db.AgentGroup)) {
	nothing := func() { writeError(w, http.StatusNotFound, "not_found", "object not found") }
	if !chatMachinesOn() {
		nothing()
		return
	}
	machine := v.peer.InstanceID
	if strings.HasSuffix(r.URL.Path, "/chat/files/piece") {
		if !chatPeerSentPieces.allow(machine) {
			chatPeerLimited(w, fmt.Sprintf("has sent pieces of files here %d times in the last minute", chatPeerSentPiecesPerMinute), time.Minute)
			return
		}
	} else if strings.HasSuffix(r.URL.Path, "/chat/files") {
		if !chatPeerPieces.allow(machine) {
			chatPeerLimited(w, fmt.Sprintf("has asked for files here %d times in the last minute", chatPeerPiecesPerMinute), time.Minute)
			return
		}
	} else if r.Method == http.MethodGet && !chatPeerReads.allow(machine) {
		chatPeerLimited(w, fmt.Sprintf("has read the chat here %d times in the last minute", chatPeerReadsPerMinute), time.Minute)
		return
	} else if r.Method != http.MethodGet && !chatPeerPosts.allow(machine) {
		chatPeerLimited(w, fmt.Sprintf("has tried to post or react here %d times in the last minute", chatPeerPostsPerMinute), time.Minute)
		return
	}
	// The authority holds no gate: what asks for a right on the way is refused.
	a := &peerGrantAuthority{peer: machine, author: peerFollowUpAuthor(v, machine), principal: peerPrincipal(v, machine), operator: v.agent == nil}
	r = withPeerChatAuthority(r, a)
	by, err := chatCallerOf(r)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if v.agent != nil {
		by.Name = v.agent.Name
	}
	g, err := chatGroupForMachine(by, r.PathValue("name"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	if g == nil {
		nothing()
		return
	}
	a.group = g
	v.groupName = g.Name
	handler(w, r, by, g)
}

func withPeerChatAuthority(r *http.Request, a *peerGrantAuthority) *http.Request {
	return r.WithContext(context.WithValue(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true), peerGrantKey{}, a))
}

// chatPeerQuery refuses what a route doesn't know, rather than answer something else than was
// asked for.
func chatPeerQuery(w http.ResponseWriter, r *http.Request, known ...string) bool {
	for name := range r.URL.Query() {
		if !slices.Contains(known, name) {
			writeError(w, http.StatusBadRequest, "invalid_arg", proto.SafeName(name, false)+" does not work in a channel on another machine")
			return false
		}
	}
	return true
}

var chatPeerPageParams = []string{"limit", "max_chars", "before", "after", "changed_after", "since", "until", "around", "notices"}

func handlePeerChatChannels(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
	if !chatPeerQuery(w, r) {
		return
	}
	channels, err := chatGroupChannels(g.ID, false)
	if err == nil {
		channels, err = chatReadable(r, by, channels)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	out := []chatChannelJSON{}
	for _, c := range channels {
		out = append(out, chatChannelView(c, by))
	}
	if err := addChatUnread(by, out); err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

// handlePeerChatHistory serves ?channel=, by its id or its name in the group.
func handlePeerChatHistory(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
	if !chatPeerQuery(w, r, slices.Concat([]string{"channel"}, chatPeerPageParams, chatPeerFilterParams)...) {
		return
	}
	if chatFiltering(r.URL.Query()) {
		done, ok := admitChatPeerSearch(w, by)
		if !ok {
			return
		}
		defer done()
	}
	c, err := chatPeerChannel(r, by, g, r.URL.Query().Get("channel"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	chatPageAnswer(w, r, by, c, "", "posts", map[string]any{"can": []string{chatCanSearch, chatCanReact, chatCanDone}})
}

// chatPeerFilterParams are those of a filter that work over a link. What is new to somebody there
// is not known here.
var chatPeerFilterParams = slices.DeleteFunc(slices.Clone(chatFilterParams), func(name string) bool { return name == "new_after" })

// chatCanSearch is in a page's "can" for a linked machine: the channel can be searched and filtered
// from there. An older tclaude says nothing.
const chatCanSearch = "search"

// chatCanReact says it of reactions, for a thread too.
const chatCanReact = "react"

// chatCanDone says it of marking threads as done, proposing that and confirming it.
const chatCanDone = "done"

// handlePeerChatSearch finds posts in the one channel of ?channel=, by its id or its name in the
// group. Names of agents and channels are not searched.
func handlePeerChatSearch(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
	if !chatPeerQuery(w, r, append([]string{"channel"}, chatPeerSearchParams...)...) {
		return
	}
	q := r.URL.Query()
	c, err := chatPeerChannel(r, by, g, q.Get("channel"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	q.Set("in", c.ID)
	in, err := chatSearchOf(q, true)
	if err != nil {
		writeChatError(w, err)
		return
	}
	done, ok := admitChatPeerSearch(w, by)
	if !ok {
		return
	}
	defer done()
	out := chatSearchJSON{Agents: []chatAgentHitJSON{}, Channels: []chatChannelJSON{}, Direct: []chatChannelJSON{}, Hits: []chatHitJSON{}, Messages: true}
	ctx, cancel := context.WithTimeout(r.Context(), chatSearchTime(by))
	defer cancel()
	if err := chatSearchPosts(ctx, r, by, q, in, &out, func(c *db.ChatChannel) chatChannelJSON { return chatChannelView(c, by) }); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = chatSearchStopped("")
		}
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

var chatPeerSearchParams = []string{"q", "from", "since", "until", "before", "limit"}

// chatSearchTime is how long a search of the caller's may take.
func chatSearchTime(by chatCaller) time.Duration {
	if by.here() {
		return chatSearchTimeout
	}
	return chatPeerSearchTime
}

// chatSearchStopped says that a search was not finished, which is not the same as nothing found.
func chatSearchStopped(more string) error {
	return &chatRefError{status: http.StatusServiceUnavailable, code: "timeout", message: "the search took too long and was stopped; search for more words" + more}
}

var chatPeerSearches = struct {
	sync.Mutex
	open map[string]int
}{open: map[string]int{}}

// admitChatPeerSearch lets a machine search only so often at once.
func admitChatPeerSearch(w http.ResponseWriter, by chatCaller) (done func(), ok bool) {
	from, _ := db.ParseChatElsewhere(by.ID)
	chatPeerSearches.Lock()
	defer chatPeerSearches.Unlock()
	if chatPeerSearches.open[from.Machine] >= chatPeerSearchesAtOnce {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"code": chatMachineLimited, "retry_after_seconds": 1,
			"error": fmt.Sprintf("your machine searches the chat here %d times at this moment, all its agents and its operator together; try again in a moment", chatPeerSearchesAtOnce)})
		return nil, false
	}
	chatPeerSearches.open[from.Machine]++
	return func() {
		chatPeerSearches.Lock()
		defer chatPeerSearches.Unlock()
		if chatPeerSearches.open[from.Machine]--; chatPeerSearches.open[from.Machine] <= 0 {
			delete(chatPeerSearches.open, from.Machine)
		}
	}, true
}

func chatPeerChannel(r *http.Request, by chatCaller, g *db.AgentGroup, ref string) (*db.ChatChannel, error) {
	asked := ref
	if ref != "" && !db.IsChatChannelID(ref) {
		ref = "ch:" + g.Name + "/" + ref
	}
	c, err := resolveChatChannel(r, by, ref, false)
	if err == nil && c.GroupID != g.ID {
		return nil, chatNoChannel(proto.SafeName(asked, false))
	}
	return c, err
}

// handlePeerChatThread serves the thread that ?post= is in.
func handlePeerChatThread(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
	if !chatPeerQuery(w, r, append([]string{"post"}, chatPeerPageParams...)...) {
		return
	}
	id := r.URL.Query().Get("post")
	_, c, err := resolveChatPost(r, by, id)
	if err == nil && c.GroupID != g.ID {
		err = chatNoPost(proto.SafeName(id, false))
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	if !r.URL.Query().Has("post") {
		writeError(w, http.StatusBadRequest, "invalid_arg", "which post?")
		return
	}
	handleChatThread(w, r, by)
}

// handlePeerChatPost adds a post or an answer. It takes what works over a link, and refuses the
// rest of a post's fields.
func handlePeerChatPost(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
	var body struct {
		// Channel is its id or its name in the group. It may be left out with Thread.
		Channel string `json:"channel"`
		Thread  string `json:"thread"`
		Body    string `json:"body"`
		Key     string `json:"key"`
		Ask     string `json:"ask"`
		// Files came before the post (chat_peer_files_taken.go).
		Files []chatFileOffer `json:"files"`
	}
	if !chatPeerQuery(w, r) || !readChatBody(w, r, &body) {
		return
	}
	post := chatPostBody{Thread: body.Thread, Body: body.Body, Key: body.Key, Ask: body.Ask}
	c, ok := chatPeerPostChannel(w, r, by, g, body.Channel, body.Thread)
	if !ok {
		return
	}
	if body.Channel != "" {
		post.Channel = c.ID
	}
	files := &chatPostFiles{sent: body.Files}
	defer files.finish()
	if sent, ok := sendChatPost(w, r, by, post, files); ok {
		writeChatPosted(w, by, sent.channel, sent.post, sent.unresolved, sent.answer(by))
	}
}

// chatPeerPostChannel is the channel that a post is for: by its id or its name in the group, or as
// that of the thread. It has answered when there is none.
func chatPeerPostChannel(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup, channel, thread string) (c *db.ChatChannel, ok bool) {
	var err error
	if thread != "" {
		if _, c, err = resolveChatPost(r, by, thread); err == nil && c.GroupID != g.ID {
			err = chatNoPost(proto.SafeName(thread, false))
		}
	}
	if err == nil && (channel != "" || thread == "") {
		c, err = chatPeerChannel(r, by, g, channel)
	}
	if err != nil {
		writeChatError(w, err)
		return nil, false
	}
	return c, true
}

// handlePeerChatReaction puts somebody's own reaction on a post in the group, or takes it back.
func handlePeerChatReaction(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
	var body struct {
		Post   string `json:"post"`
		Emoji  string `json:"emoji"`
		Remove bool   `json:"remove"`
	}
	if !chatPeerQuery(w, r) || !readChatBody(w, r, &body) {
		return
	}
	if !db.IsChatPostID(body.Post) { // a number would be of a message here
		writeError(w, http.StatusBadRequest, "invalid_arg", "which post?")
		return
	}
	if _, _, ok := chatPeerPost(w, r, by, g, body.Post); !ok {
		return
	}
	setChatReaction(w, r, by, body.Post, body.Emoji, !body.Remove)
}

// chatPeerPost finds a post in the group, or answers that it is not there.
func chatPeerPost(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup, id string) (*db.ChatPost, *db.ChatChannel, bool) {
	p, c, err := resolveChatPost(r, by, id)
	if err == nil && c.GroupID != g.ID {
		err = chatNoPost(proto.SafeName(id, false))
	}
	if err != nil {
		writeChatError(w, err)
	}
	return p, c, err == nil
}

// handlePeerChatThreadState marks a thread done or open, proposes it as done or confirms that, as
// PATCH /v1/chat/threads does here. The rest of that route is for this machine.
func handlePeerChatThreadState(w http.ResponseWriter, r *http.Request, by chatCaller, g *db.AgentGroup) {
	var body chatDoneBody
	if !chatPeerQuery(w, r) || !readChatBody(w, r, &body) {
		return
	}
	if body.Propose == (body.Done != nil) || !body.fits() {
		writeError(w, http.StatusBadRequest, "invalid_arg", "send done, true or false, or propose")
		return
	}
	p, c, ok := chatPeerPost(w, r, by, g, body.Thread)
	if !ok {
		return
	}
	auditChat(r, c)
	if requireChatPost(w, r, by, c) {
		setChatDone(w, r, by, p, c, body)
	}
}

// chatPeerDays counts what each machine does in 24 hours, from the first on. It begins anew with the daemon.
type chatPeerDays struct {
	mu    sync.Mutex
	limit int
	days  map[string]chatPeerDay
}

type chatPeerDay struct {
	since time.Time
	count int
}

var chatPeerReacts = &chatPeerDays{limit: chatPeerReactsPerDay, days: map[string]chatPeerDay{}}

func (l *chatPeerDays) allow(by chatCaller) bool {
	from, _ := db.ParseChatElsewhere(by.ID)
	l.mu.Lock()
	defer l.mu.Unlock()
	day, now := l.days[from.Machine], perMinuteNow()
	if now.Sub(day.since) >= 24*time.Hour {
		day = chatPeerDay{since: now}
	}
	if day.count >= l.limit {
		return false
	}
	day.count++
	l.days[from.Machine] = day
	return true
}

// chatPeerMayStore is asked right before a post is stored: whether the link is still there, and
// whether the machine has room for it and for whom it wakes.
func chatPeerMayStore(w http.ResponseWriter, r *http.Request, by chatCaller, c *db.ChatChannel, wakes, size int) bool {
	if !requireChatPost(w, r, by, c) {
		return false
	}
	from, _ := db.ParseChatElsewhere(by.ID)
	posts, bytes, err := db.ChatPostedFrom(from.Machine, time.Now().Add(-24*time.Hour))
	if err != nil {
		writeChatError(w, err)
		return false
	}
	if posts >= chatPeerPostsPerDay {
		chatPeerLimited(w, fmt.Sprintf("has posted here %d times in the last 24 hours", posts), time.Hour)
		return false
	}
	if bytes+int64(size) > chatPeerBytesPerDay {
		chatPeerLimited(w, fmt.Sprintf("has posted %d MiB of text here in the last 24 hours, and more is not taken", chatPeerBytesPerDay>>20), time.Hour)
		return false
	}
	return chatPeerMayWake(w, from.Machine, wakes)
}

// chatPeerMayWake holds what a post from another machine wakes to the limits of mail from there.
func chatPeerMayWake(w http.ResponseWriter, machine string, wakes int) bool {
	if wakes > fedInboundMailPerMinute {
		writeError(w, http.StatusConflict, "too_many_wakes", fmt.Sprintf("a post from another machine reaches %d agents at most, and this one would reach more; nothing is stored, name fewer", fedInboundMailPerMinute))
		return false
	}
	if rt := currentFederation(); wakes > 0 && rt != nil && !rt.allowInboundN(machine, wakes) {
		chatPeerLimited(w, fmt.Sprintf("has sent agents here %d messages in the last minute, or would with this post", fedInboundMailPerMinute), time.Minute)
		return false
	}
	return true
}

const chatMachineLimited = "machine_limited"

// chatPeerLimited refuses what is over a limit, which is the machine's: who is refused may have
// done nothing.
func chatPeerLimited(w http.ResponseWriter, what string, wait time.Duration) {
	writeJSON(w, http.StatusTooManyRequests, map[string]any{"code": chatMachineLimited, "retry_after_seconds": int(wait / time.Second),
		"error": "your machine " + what + ", all its agents and its operator together; nothing is stored, try again in " + map[bool]string{true: "a minute", false: "an hour"}[wait <= time.Minute]})
}

// peerChatPostPath reports whether path is a route that can post: also what becomes of a thread comes
// with words.
func peerChatPostPath(path string) bool {
	group, ok := strings.CutPrefix(path, "/v1/groups/")
	if ok {
		posts, isPosts := strings.CutSuffix(group, "/chat/posts")
		threads, isThreads := strings.CutSuffix(group, "/chat/threads")
		group, ok = posts, isPosts || isThreads
		if isThreads {
			group = threads
		}
	}
	return ok && group != "" && !strings.Contains(group, "/")
}

// peerChatPiecePath reports whether path is the route that takes a piece of a file.
func peerChatPiecePath(path string) bool {
	group, ok := strings.CutPrefix(path, "/v1/groups/")
	if ok {
		group, ok = strings.CutSuffix(group, "/chat/files/piece")
	}
	return ok && group != "" && !strings.Contains(group, "/")
}

// chatPeerLimiter counts what each machine asks for in a minute.
type chatPeerLimiter struct {
	mu    sync.Mutex
	limit int
	at    map[string][]time.Time
}

var (
	chatPeerReads = &chatPeerLimiter{limit: chatPeerReadsPerMinute, at: map[string][]time.Time{}}
	chatPeerPosts = &chatPeerLimiter{limit: chatPeerPostsPerMinute, at: map[string][]time.Time{}}
)

func (l *chatPeerLimiter) allow(machine string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return allowPerMinute(l.at, machine, l.limit)
}
