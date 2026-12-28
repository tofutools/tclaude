package agentd

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// How a linked machine comes to the chat: its rules among those of a view, and in whose name its
// requests are.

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

// chatStartRequest is a request of the caller's own.
func chatStartRequest(by chatCaller) *http.Request {
	if from, ok := db.ParseChatElsewhere(by.ID); ok {
		// As servePeerChat has it: the authority holds no gate.
		r, _ := http.NewRequest(http.MethodPost, "http://tclaude/internal/chat", nil)
		return withPeerChatAuthority(r, &peerGrantAuthority{peer: from.Machine, author: peerFollowUpAuthor(nil, from.Machine), principal: by.ID, operator: from.Agent == ""})
	}
	if !by.Operator() {
		return httpRequestAsAgent(by.Conv)
	}
	r, _ := http.NewRequest(http.MethodPost, "http://tclaude/internal/chat", nil)
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, &peer{PID: os.Getpid(), HumanTokenValid: true}))
}

// startsForOperatorElsewhere reports whether the operator of a fully trusted machine starts the
// agent, as the operator here would.
func startsForOperatorElsewhere(r *http.Request) bool {
	node, _ := r.Context().Value(peerNodeKey{}).(peerNode)
	return node.id != "" && node.full && peerGrantFromRequest(r) == nil
}

func addPeerHumanChatRules(rules map[string]peerViewRule) {
	rules["GET /api/human-chat"] = peerViewRule{feature: "human.chat", requires: PermHumanChatRead, group: true, humanChat: true, summary: true, serve: servePeerHumanChat(peerHumanChatList)}
	rules["GET /api/human-chat/thread"] = peerViewRule{feature: "human.chat", requires: PermHumanChatRead, group: true, humanChat: true, serve: servePeerHumanChat(peerHumanChatThread)}
	rules["POST "+core.PeerHumanChatAnswerPath] = peerViewRule{feature: "human.chat.answer", requires: PermHumanChatAnswer, group: true, humanChat: true, write: servePeerHumanChat(peerHumanChatAnswer)}
}

// peerHumanChatHolds reports whether the machine's operator holds the right for the channel.
func peerHumanChatHolds(peer, slug string, c *db.ChatChannel) bool {
	if c.Kind == db.ChatDirect || c.GroupID == 0 {
		return fedPeerHoldsUnscoped(peer, slug)
	}
	return fedPeerAllows(peer, c.GroupID, slug)
}

func servePeerHumanChat(handler func(http.ResponseWriter, *http.Request, *peerView, chatCaller)) func(http.ResponseWriter, *http.Request, *peerView, peerViewRule) {
	return func(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
		peer := v.peer.InstanceID
		if v.agent != nil || !peerHumanChatOpen(peer) || !fedPeerHoldsSomewhere(peer, rule.requires) {
			writeError(w, http.StatusForbidden, "permission", "requires "+rule.requires)
			return
		}
		limit, did := chatPeerReads, "read"
		if r.Method != http.MethodGet {
			limit, did = chatPeerPosts, "tried to answer"
		}
		if !limit.allow(peer) {
			chatPeerLimited(w, "has "+did+" too often in the last minute", time.Minute)
			return
		}
		handler(w, r, v, theOperatorAt(peer, proto.SafeName(peerDisplay(v.peer), false)))
	}
}

// fedPeerHoldsSomewhere reports whether the peer holds the right for the whole node or in a group.
func fedPeerHoldsSomewhere(peer, slug string) bool {
	return fedPeerHoldsUnscoped(peer, slug) || peerOperatorHoldsInSomeGroup(&peerView{peer: &db.FederationPeer{InstanceID: peer}}, slug)
}

// operatorElsewhere is the operator of the linked machine with this instance id.
func operatorElsewhere(machine string) chatCaller {
	return chatseam.Elsewhere(peerPrincipal(nil, machine))
}
