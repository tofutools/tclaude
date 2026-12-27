package agentd

import (
	"cmp"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// What waits in the chat for this node's operator, for the operator of a linked machine: usually
// the same person, at another desk. They read the questions and the proposals that wait here, and
// the threads of those, and answer them as this node's operator. Nothing else of the chat is open
// by this: no list of channels, no search, and no thread that waits for somebody else. An agent
// over there never gets it, whoever it acts for.
//
// Two rights, of which neither brings the other along, cover the channels of their groups, private
// ones too, and without a scope all of them and the operator's direct messages. Full trust has
// both, once this node's operator was told of it (tellOfPeerHumanChat). The switch per machine
// (db.PeerHumanChat) shuts it whatever its rights.
const (
	PermHumanChatRead   = "human.chat.read"
	PermHumanChatAnswer = "human.chat.answer"
)

const (
	peerHumanChatRows = 50
	// peerHumanChatLine is how much of a post a row has; the thread has all of it.
	peerHumanChatLine = 1000
	// peerHumanChatStays is how long a thread can be read and answered in after it was last in
	// the list, so that it doesn't close under the hands of whoever answers it.
	peerHumanChatStays = 10 * time.Minute

	peerHumanChatAnswerPath = "/api/human-chat/answer"
)

func addPeerHumanChatRules(rules map[string]peerViewRule) {
	rules["GET /api/human-chat"] = peerViewRule{feature: "human.chat", requires: PermHumanChatRead, group: true, humanChat: true, serve: servePeerHumanChat(peerHumanChatList)}
	rules["GET /api/human-chat/thread"] = peerViewRule{feature: "human.chat", requires: PermHumanChatRead, group: true, humanChat: true, serve: servePeerHumanChat(peerHumanChatThread)}
	rules["POST "+peerHumanChatAnswerPath] = peerViewRule{feature: "human.chat.answer", requires: PermHumanChatAnswer, group: true, humanChat: true, write: servePeerHumanChat(peerHumanChatAnswer)}
}

// peerHumanChatOpen reports whether the machine's rights count at all: the chat is on, the
// operator has not shut it for the machine, and full trust opens it only once they were told.
func peerHumanChatOpen(peer string) bool {
	if !chatMachinesOn() {
		return false
	}
	is, err := db.GetPeerHumanChat(peer)
	return err == nil && !is.Off && (is.Told || !db.FederationPeerUnrestricted(peer))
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
		handler(w, r, v, theOperatorAt(proto.SafeName(peerDisplay(v.peer), false)))
	}
}

// peerHumanChatShown remembers when a machine was last shown a thread in its list.
var peerHumanChatShown = struct {
	sync.Mutex
	at map[[2]string]time.Time
}{at: map[[2]string]time.Time{}}

func peerHumanChatShow(peer string, threads []string, now time.Time) {
	peerHumanChatShown.Lock()
	defer peerHumanChatShown.Unlock()
	for key, at := range peerHumanChatShown.at {
		if now.Sub(at) > peerHumanChatStays {
			delete(peerHumanChatShown.at, key)
		}
	}
	for _, thread := range threads {
		peerHumanChatShown.at[[2]string{peer, thread}] = now
	}
}

func peerHumanChatStillShown(peer, thread string, now time.Time) bool {
	peerHumanChatShown.Lock()
	defer peerHumanChatShown.Unlock()
	at, ok := peerHumanChatShown.at[[2]string{peer, thread}]
	return ok && now.Sub(at) <= peerHumanChatStays
}

type peerHumanChatRow struct {
	chatThreadJSON
	Channel  chatChannelJSON `json:"channel"`
	First    chatPostJSON    `json:"first"`
	Question *chatPostJSON   `json:"question,omitempty"`
	Proposal *chatPostJSON   `json:"proposal,omitempty"`
	Last     *chatPostJSON   `json:"last,omitempty"`
	// Answerable: the machine holds the right to answer here too.
	Answerable bool `json:"answerable"`
}

// peerHumanChatList serves the questions and the proposals that wait for the operator, the
// longest waiting first, ?part=questions or confirm with ?after=<thread> for the next ones.
func peerHumanChatList(w http.ResponseWriter, r *http.Request, v *peerView, by chatCaller) {
	if !chatPeerQuery(w, r, "part", "after") {
		return
	}
	part, after := r.URL.Query().Get("part"), r.URL.Query().Get("after")
	if part != "" && part != "questions" && part != "confirm" || after != "" && part == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "part is questions or confirm, and after goes with one")
		return
	}
	peer, out, shown := v.peer.InstanceID, map[string]any{}, []string{}
	for _, one := range []struct {
		name string
		list func() ([]db.ChatThread, error)
	}{
		{"questions", func() ([]db.ChatThread, error) { return db.ListChatWaiting(db.ChatOperator) }},
		{"confirm", db.ListChatProposals},
	} {
		if part != "" && part != one.name {
			continue
		}
		threads, err := one.list()
		if err != nil {
			writeChatError(w, err)
			return
		}
		rows, total, more, err := peerHumanChatPart(peer, by, threads, one.name == "confirm", after)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, row := range rows {
			shown = append(shown, row.Thread)
		}
		out[one.name], out[one.name+"_total"], out[one.name+"_more"] = rows, total, more
	}
	peerHumanChatShow(peer, shown, time.Now())
	writeJSON(w, http.StatusOK, out)
}

func peerHumanChatPart(peer string, by chatCaller, threads []db.ChatThread, confirm bool, after string) (rows []peerHumanChatRow, total int, more bool, err error) {
	rows = []peerHumanChatRow{}
	channels := map[string]*db.ChatChannel{}
	skip := after != ""
	for _, t := range threads {
		if confirm && t.ProposedTo != db.ChatOperator {
			continue
		}
		c, seen := channels[t.ChannelID]
		if !seen {
			if c, err = db.GetChatChannel(t.ChannelID); err != nil {
				return nil, 0, false, err
			}
			if c.ReadOnly() || !peerHumanChatHolds(peer, PermHumanChatRead, c) {
				c = nil
			}
			channels[t.ChannelID] = c
		}
		if c == nil {
			continue
		}
		total++
		if skip {
			skip = t.RootID != after
			continue
		}
		if more = more || len(rows) == peerHumanChatRows; more {
			continue
		}
		row, err := peerHumanChatRowOf(peer, by, t, c, confirm)
		if err != nil {
			return nil, 0, false, err
		}
		rows = append(rows, row)
	}
	if skip {
		// The last one that was shown waits no more: from the start again.
		return peerHumanChatPart(peer, by, threads, confirm, "")
	}
	return rows, total, more, nil
}

func peerHumanChatRowOf(peer string, by chatCaller, t db.ChatThread, c *db.ChatChannel, confirm bool) (row peerHumanChatRow, err error) {
	first, err := db.GetChatPost(t.RootID)
	if err != nil {
		return row, err
	}
	posts := []*db.ChatPost{first}
	var second *db.ChatPost
	if confirm {
		second, err = db.GetChatPost(t.ProposedPost)
	} else {
		second, err = db.ChatWaitedQuestion(t)
	}
	if err != nil {
		return row, err
	}
	if second != nil && second.ID != first.ID {
		posts = append(posts, second)
		if confirm {
			if later, err := db.ChatAnswerSince(t, second); err != nil {
				return row, err
			} else if later != nil {
				posts = append(posts, later)
			}
		}
	}
	views, err := chatPostViews(by, posts)
	if err != nil {
		return row, err
	}
	for i := range views {
		peerHumanChatStrip(&views[i])
		views[i] = chatShorten(views[i], peerHumanChatLine)
	}
	row = peerHumanChatRow{chatThreadJSON: chatThreadView(t), Channel: peerHumanChatChannel(c, by), First: views[0],
		Answerable: peerHumanChatHolds(peer, PermHumanChatAnswer, c)}
	row.stripForPeerHuman()
	if len(views) > 1 && confirm {
		row.Proposal = &views[1]
	} else if len(views) > 1 {
		row.Question = &views[1]
	}
	if len(views) > 2 {
		row.Last = &views[2]
	}
	return row, nil
}

// peerHumanChatChannel is the channel by what a row says of it, and no more.
func peerHumanChatChannel(c *db.ChatChannel, by chatCaller) chatChannelJSON {
	is := chatChannelView(c, by)
	return chatChannelJSON{ID: is.ID, Address: is.Address, Kind: is.Kind, Group: is.Group, Name: is.Name, Private: is.Private,
		ReadOnly: is.ReadOnly, NoGroup: is.NoGroup, CreatedAt: is.CreatedAt, LastSeq: is.LastSeq, Version: is.Version}
}

// peerHumanChatStrip leaves the post itself. What it points at is not opened with it: other
// channels stay names, and so do files, tasks and pull requests.
func peerHumanChatStrip(p *chatPostJSON) {
	chatForElsewhere(p)
	p.FileLinks, p.Channels, p.Retry = nil, nil, nil
	if p.State != nil {
		p.State.stripForPeerHuman()
	}
}

func (t *chatThreadJSON) stripForPeerHuman() {
	t.forElsewhere()
	t.Tasks, t.PRs, t.MorePRs, t.Hint = nil, nil, 0, ""
}

// peerHumanChatFind returns the thread's first post when the machine may read it: it waits for
// the operator, or did until a moment ago. Every other reason is the same 404.
func peerHumanChatFind(peer, id string) (*db.ChatPost, *db.ChatChannel, error) {
	none := &chatRefError{status: http.StatusNotFound, code: "not_found", message: "no such thread waits for the operator"}
	if !db.IsChatPostID(id) {
		return nil, nil, none
	}
	p, c, err := findChatPost(id)
	if known := (*chatRefError)(nil); errors.As(err, &known) {
		return nil, nil, none
	} else if err != nil {
		return nil, nil, err
	}
	if p.RootID != "" || !peerHumanChatHolds(peer, PermHumanChatRead, c) {
		return nil, nil, none
	}
	states, err := db.ChatThreadsOf([]*db.ChatPost{p})
	if err != nil {
		return nil, nil, err
	}
	t := states[p.ID]
	if t.Done || t.WaitsFor != db.ChatOperator && t.ProposedTo != db.ChatOperator {
		if !peerHumanChatStillShown(peer, p.ID, time.Now()) {
			return nil, nil, none
		}
	}
	return p, c, nil
}

// peerHumanChatThread serves the thread ?post= with a page of its answers. It marks nothing as
// read here.
func peerHumanChatThread(w http.ResponseWriter, r *http.Request, v *peerView, by chatCaller) {
	if !chatPeerQuery(w, r, "post", "limit", "before", "after") {
		return
	}
	p, c, err := peerHumanChatFind(v.peer.InstanceID, r.URL.Query().Get("post"))
	if err != nil {
		writeChatError(w, err)
		return
	}
	ask, err := chatAskOf(r, c, p.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	first, err := chatPostViews(by, []*db.ChatPost{p})
	if err != nil {
		writeChatError(w, err)
		return
	}
	found, err := chatFind(by, ask, c, p.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	peerHumanChatStrip(&first[0])
	for i := range found.posts {
		peerHumanChatStrip(&found.posts[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"first": first[0], "replies": found.posts, "older": found.older, "newer": found.newer,
		"channel": peerHumanChatChannel(c, by), "answerable": !c.ReadOnly() && peerHumanChatHolds(v.peer.InstanceID, PermHumanChatAnswer, c)})
}

// peerHumanChatAnswer answers in a thread as this node's operator, by the code that their own
// answers go through. The post says from which machine it came.
func peerHumanChatAnswer(w http.ResponseWriter, r *http.Request, v *peerView, by chatCaller) {
	var body struct {
		Thread string `json:"thread"`
		// Body is the answer, or goes with one of the others.
		Body string `json:"body"`
		// Pick are numbers of options of Question, as it was shown.
		Pick     []int  `json:"pick"`
		Question string `json:"question"`
		// Confirm that the thread is done, as it was at version Seen, or say that it is NotYet.
		Confirm bool   `json:"confirm"`
		Seen    int64  `json:"seen"`
		NotYet  bool   `json:"not_yet"`
		Key     string `json:"key"`
	}
	if !decodePeerActionLimit(w, r, &body, chatPeerPostBodyLimit) {
		return
	}
	peer := v.peer.InstanceID
	p, c, err := peerHumanChatFind(peer, body.Thread)
	if err != nil {
		writeChatError(w, err)
		return
	}
	v.groupName = c.GroupName
	if !peerHumanChatHolds(peer, PermHumanChatAnswer, c) {
		writeError(w, http.StatusForbidden, "permission", "requires "+PermHumanChatAnswer)
		return
	}
	picks, words := len(body.Pick) > 0, strings.TrimSpace(body.Body)
	if body.Confirm && body.NotYet || picks && (body.Confirm || body.NotYet) || picks != (body.Question != "") ||
		body.Confirm != (body.Seen > 0) || !picks && !body.Confirm && !body.NotYet && words == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "give one answer: words, a pick with its question, confirm with the version that was read, or not_yet")
		return
	}
	post := chatPostBody{Thread: p.ID, Body: body.Body, Key: body.Key, Pick: body.Pick, Question: body.Question}
	v.auditDetail = "answer thread=" + p.ID
	switch {
	case body.Confirm:
		// Always a post, as nothing else in the thread says from where it was done.
		v.auditDetail = "confirm thread=" + p.ID
		post.Body, post.Done, post.confirm, post.seen = cmp.Or(words, "Confirmed."), true, true, body.Seen
	case body.NotYet:
		v.auditDetail = "not yet thread=" + p.ID
		post.Body, post.reopen = cmp.Or(words, "Not done yet."), true
	}
	sent, ok := sendChatPost(w, r, by, post, &chatPostFiles{})
	if !ok {
		return
	}
	state, err := chatThreadState(by, p.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	state.stripForPeerHuman()
	writeJSON(w, http.StatusOK, map[string]any{"id": sent.post.ID, "seq": sent.post.Seq, "created": sent.created, "state": state})
}
