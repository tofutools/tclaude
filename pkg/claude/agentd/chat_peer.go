package agentd

import (
	"context"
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

// chatPeerReadsPerMinute is what a machine can read, all its agents and its operator together.
const chatPeerReadsPerMinute = 120

// peerChatRoutes are open to a machine's agents as to its operator (agentPeerViewRefusal).
var peerChatRoutes = map[string]func(http.ResponseWriter, *http.Request, chatCaller, *db.AgentGroup){
	"GET /v1/groups/{name}/chat/channels": handlePeerChatChannels,
	"GET /v1/groups/{name}/chat/history":  handlePeerChatHistory,
	"GET /v1/groups/{name}/chat/thread":   handlePeerChatThread,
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
	if r.Method == http.MethodGet && !chatPeerReads.allow(machine) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", fmt.Sprintf(
			"your machine has read the chat here %d times in the last minute, all its agents and its operator together; try again in a minute", chatPeerReadsPerMinute))
		return
	}
	g, err := db.GetAgentGroupByName(r.PathValue("name"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	if g == nil || g.IsArchived() {
		nothing()
		return
	}
	// The authority holds no gate: what asks for a right on the way is refused.
	r = r.WithContext(context.WithValue(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true), peerGrantKey{}, &peerGrantAuthority{
		peer: machine, group: g, author: peerFollowUpAuthor(v, machine), principal: peerPrincipal(v, machine), operator: v.agent == nil}))
	by, err := chatCallerOf(r)
	if err != nil {
		writeChatError(w, err)
		return
	}
	main, err := db.ChatMainChannel(g.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if ok, err := chatReads(r, by, main); err != nil {
		writeChatError(w, err)
		return
	} else if !ok {
		nothing()
		return
	}
	v.groupName = g.Name
	handler(w, r, by, g)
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
	if !chatPeerQuery(w, r, append([]string{"channel"}, chatPeerPageParams...)...) {
		return
	}
	c, err := chatPeerChannel(r, by, g, r.URL.Query().Get("channel"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	chatPageAnswer(w, r, by, c, "", "posts", map[string]any{})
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

// chatPeerLimiter counts what each machine asks for in a minute.
type chatPeerLimiter struct {
	mu    sync.Mutex
	limit int
	at    map[string][]time.Time
}

var chatPeerReads = &chatPeerLimiter{limit: chatPeerReadsPerMinute, at: map[string][]time.Time{}}

func (l *chatPeerLimiter) allow(machine string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return allowPerMinute(l.at, machine, l.limit)
}
