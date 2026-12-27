package agentd

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The brief of a spawn request as a thread in the chat of the machine that gets it (spawn_chat.go
// writes it), in the name of whoever asked. Both machines look at the right to post: the asker's
// says in which groups they have it by a link, and the other one asks its own half of the link, when
// the agent is started. Without the right the worker starts all the same and gets the brief itself.

// chatStartAsked is the stored request that an agent is started for.
type chatStartAsked struct {
	request int64
	by      chatCaller
	// text is the brief, "" once it stands in the thread.
	text string
	// profile is the one that was asked for: what is chosen here is not told.
	profile string
	// groups are those in which the asker's machine lets them post, nil when they are its operator
	// in a view of this machine.
	groups []string
	// earlier is the thread of a launch that failed, which has the brief.
	earlier *proto.SpawnChatResult
}

type chatStartAskedKey struct{}

// fedSpawnChatAsked is the thread that a request asks for, and the place as a spawn has it, nil for none.
func fedSpawnChatAsked(req *db.FederationSpawnRequest) (*chatStartAsked, *agent.SpawnRequest) {
	if req.Chat == nil {
		return nil, nil
	}
	by := operatorElsewhere(req.FromInstance)
	if req.FromAgent != "" {
		by = chatCaller{kind: chatAgentElsewhere, ID: db.ChatElsewhere{Machine: req.FromInstance, Agent: req.FromAgent}.String(), Name: req.FromName}
	}
	asked := &chatStartAsked{request: req.ID, by: by, text: strings.TrimSpace(req.Brief), profile: req.Profile, groups: req.Chat.Groups}
	place := &agent.SpawnRequest{ChatChannel: req.Chat.Channel, ChatThread: req.Chat.Thread}
	if req.ChatResult != nil && req.ChatResult.Thread != "" {
		asked.earlier = req.ChatResult
		asked.text, place.ChatChannel, place.ChatThread = "", "", req.ChatResult.Thread
	}
	return asked, place
}

// keepAsked keeps what became of the thread for the answer to the request.
func (s *chatStart) keepAsked() {
	if s.asked == nil {
		return
	}
	result := proto.SpawnChatResult{Thread: s.result.Thread, Channel: s.result.Channel, Reason: s.result.Reason}
	if earlier := s.asked.earlier; earlier != nil && result.Thread == "" {
		// The brief stands there still, though this agent is not in it.
		result.Thread, result.Channel = earlier.Thread, earlier.Channel
	}
	if err := db.SetFederationSpawnChatResult(s.asked.request, result); err != nil {
		slog.Warn("federation: the thread of a spawn request could not be kept", "request", s.asked.request, "error", err)
	}
}

// fedSpawnChatPlaceIn takes the place of a request that came, or says that it is none.
func fedSpawnChatPlaceIn(in *proto.SpawnChatPlace) (*proto.SpawnChatPlace, error) {
	if in == nil {
		return nil, nil
	}
	if in.Channel != "" && in.Thread != "" || len(in.Channel) > 300 || proto.StripControls(in.Channel) != in.Channel ||
		in.Channel == db.ChatStartNone || in.Thread != "" && !db.IsChatPostID(in.Thread) || len(in.Groups) > 100 {
		return nil, errors.New("bad place in the chat")
	}
	for _, g := range in.Groups {
		if g == "" || len(g) > 100 {
			return nil, errors.New("bad place in the chat")
		}
	}
	return in, nil
}

// fedSpawnChatJSON is for whoever decides on a request: where its brief is going to stand, or why
// it will not. After the launch it is what became of it.
type fedSpawnChatJSON struct {
	Channel string `json:"channel,omitempty"`
	Thread  string `json:"thread,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// By is whose name it is under.
	By string `json:"by"`
}

func fedSpawnChatView(req *db.FederationSpawnRequest) *fedSpawnChatJSON {
	asked, place := fedSpawnChatAsked(req)
	if asked == nil {
		return nil
	}
	from, _ := db.ParseChatElsewhere(asked.by.ID)
	by := agent.ElsewhereName(from, asked.by.Name)
	without := func(why string) *fedSpawnChatJSON { return &fedSpawnChatJSON{Reason: why, By: by} }
	if req.Status != db.FedSpawnPending && req.Status != db.FedSpawnQueued && req.Status != "" {
		if done := req.ChatResult; done != nil {
			return &fedSpawnChatJSON{Channel: done.Channel, Thread: done.Thread, Reason: done.Reason, By: by}
		}
		return nil
	}
	if !chatEnabled() {
		return without(chatIsOff)
	}
	if !chatMachinesOn() {
		return without("the chat is not used across machines here")
	}
	g, err := db.GetAgentGroupByID(req.GroupID)
	if err == nil && g != nil {
		r := chatStartRequest(asked.by)
		var at chatStartPlace
		if at, err = chatStartPlaceOf(r, asked.by, g, place); err == nil {
			var may bool
			if may, err = chatStartMayThere(r, asked.by, at, asked); err == nil && may {
				return &fedSpawnChatJSON{Channel: chatAddress(at.Channel), Thread: at.Thread, By: by}
			}
		}
	}
	return without("the requester cannot post in the place that was chosen, or that the group has for tasks")
}

// fedSpawnChatSays is fedSpawnChatView in words, "" for no thread that was asked for.
func fedSpawnChatSays(req *db.FederationSpawnRequest) string {
	v := fedSpawnChatView(req)
	switch {
	case v == nil:
		return ""
	case v.Channel == "":
		return "The worker gets the brief directly, without a chat thread: " + v.Reason + "."
	case v.Thread != "":
		return "The brief goes into the chat thread " + v.Thread + " in " + v.Channel + ", under the name of " + v.By + ". Everybody in that channel can read it."
	}
	return "The brief starts a chat thread in " + v.Channel + ", under the name of " + v.By + ". Everybody in that channel can read it."
}

// --- the asker's side ---

// fedSpawnChatSent says to the asker whether a thread was asked for.
type fedSpawnChatSent struct {
	Asked  bool   `json:"asked"`
	Reason string `json:"reason,omitempty"`
}

// spawnChatPlaceThere is the place in the peer's chat for the brief of a request from here. Where
// there can be no thread it is nil, and the answer has the reason. Only a place that cannot be on
// that machine is an error.
func spawnChatPlaceThere(r *http.Request, conv string, peer *db.FederationPeer, req fedSpawnSendReq) (*proto.SpawnChatPlace, *fedSpawnChatSent, error) {
	channel, thread := strings.TrimSpace(req.ChatChannel), strings.TrimSpace(req.ChatThread)
	if channel != "" && thread != "" {
		return nil, nil, newFedErr(http.StatusBadRequest, "invalid_arg", "chat_channel or chat_thread, not both: a thread is in its channel")
	}
	if channel == db.ChatStartNone {
		return nil, nil, nil
	}
	place := &proto.SpawnChatPlace{}
	var err error
	if place.Channel, err = chatPlaceOnPeer(peer, channel); err != nil {
		return nil, nil, err
	}
	if place.Thread, err = chatPlaceOnPeer(peer, thread); err != nil {
		return nil, nil, err
	}
	if place.Thread != "" && !db.IsChatPostID(place.Thread) {
		return nil, nil, newFedErr(http.StatusBadRequest, "invalid_arg", "%s is no thread; use the id of one there, as po_…", proto.SafeName(thread, false))
	}
	if _, err := fedSpawnChatPlaceIn(place); err != nil {
		return nil, nil, newFedErr(http.StatusBadRequest, "invalid_arg", "%s", err.Error())
	}
	direct := func(why string) (*proto.SpawnChatPlace, *fedSpawnChatSent, error) {
		return nil, &fedSpawnChatSent{Reason: why}, nil
	}
	if !chatEnabled() || !chatMachinesOn() {
		if channel == "" && thread == "" {
			return nil, nil, nil
		}
		return direct("the chat is not used across machines here")
	}
	if requestFromPeerNode(r) || peerGrantFromRequest(r) != nil {
		// Trust lets another machine ask through this one, but not post in its operator's name.
		return direct("whoever asks from another machine cannot post in the name of this one")
	}
	cat, _, err := fedCatalogFor(peer.InstanceID)
	if err != nil {
		return nil, nil, err
	}
	ref := chatMachineRef(peer)
	if cat == nil || !cat.SpawnThreads {
		return direct(ref + " takes no threads with a request: its tclaude is too old, or its chat is not used across machines")
	}
	by := theOperator()
	if conv != "" {
		if by, err = agentHereByConv(conv); err != nil {
			return nil, nil, err
		}
	}
	groups, err := chatGroupsThere(r, by, PermChatPost, peer)
	if err != nil {
		return nil, nil, err
	}
	for _, g := range groups {
		place.Groups = append(place.Groups, g.id)
	}
	if len(place.Groups) == 0 {
		return direct("no link lets you post in a channel on " + ref)
	}
	return place, &fedSpawnChatSent{Asked: true}, nil
}

// chatPlaceOnPeer takes "@machine" off a channel or a thread, which has to be that peer.
func chatPlaceOnPeer(peer *db.FederationPeer, ref string) (string, error) {
	if !strings.Contains(ref, "@") {
		return ref, nil
	}
	group, thing, machine, ok := splitChatThere(ref)
	if ok {
		is, err := resolveFederationPeerOpt(machine, false)
		ok = err == nil && is.InstanceID == peer.InstanceID
	}
	if !ok {
		return "", newFedErr(http.StatusBadRequest, "invalid_arg", "%s is not on %s, where the worker is to start; a channel there is plans or ch:group/plans@%s", proto.StripControls(ref), peerDisplay(peer), chatMachineRef(peer))
	}
	if group != "" {
		return "ch:" + group + "/" + thing, nil
	}
	return thing, nil
}

// spawnThreadThere takes what a peer says of the thread for a request of ours: what to tell the
// asker. It keeps that they wrote there, so that they hear of the answers.
func spawnThreadThere(peer *db.FederationPeer, row *db.FederationOutboxRow, chat *proto.SpawnChatResult) string {
	if chat == nil {
		return ""
	}
	if !db.IsChatPostID(chat.Thread) {
		return "\n\nIt got the brief directly, without a chat thread. The reason (remote, untrusted): " + cmp.Or(chatOutsideLine(chat.Reason, 300), "none given")
	}
	who := db.ChatOperator
	if row.FromConv != "" {
		who = row.FromAgent
	}
	if who != "" {
		if err := db.WroteInChatThere(peer.InstanceID, chat.Thread, who, time.Now()); err != nil {
			slog.Warn("federation: that a brief is a thread on another machine could not be kept", "error", err)
		}
	}
	address, where := chat.Thread+"@"+chatMachineRef(peer), ""
	if channel := chatOutsideLine(chat.Channel, 200); channel != "" {
		where = " in " + channel + " there"
	}
	apart := ""
	if chat.Reason != "" {
		apart = " The worker is not in it and got the brief directly. The reason (remote, untrusted): " + chatOutsideLine(chat.Reason, 300)
	}
	return "\n\nThe brief is a chat thread" + where + ", in your name. Read it with `tclaude agent chat thread " + address + "`, and write in it with `tclaude agent message --thread " + address + " \"text\"`." + apart
}

// placementHasThread refuses a place that is on one machine where the machine is yet to be chosen.
func placementHasThread(req fedSpawnSendReq) bool {
	channel := strings.TrimPrefix(strings.TrimSpace(req.ChatChannel), "ch:")
	return strings.TrimSpace(req.ChatThread) != "" || strings.Contains(channel, "@") || db.IsChatChannelID(channel)
}
