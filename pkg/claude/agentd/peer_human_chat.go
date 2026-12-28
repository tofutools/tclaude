package agentd

import (
	"cmp"
	"errors"
	"fmt"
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
	rules["GET /api/human-chat"] = peerViewRule{feature: "human.chat", requires: PermHumanChatRead, group: true, humanChat: true, summary: true, serve: servePeerHumanChat(peerHumanChatList)}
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
		handler(w, r, v, theOperatorAt(peer, proto.SafeName(peerDisplay(v.peer), false)))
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
// longest waiting first, or with ?count=1 only how many. ?part=questions or confirm with ?after=, the part's _next, for the next
// ones.
func peerHumanChatList(w http.ResponseWriter, r *http.Request, v *peerView, by chatCaller) {
	if !chatPeerQuery(w, r, "part", "after", "count") {
		return
	}
	most := peerHumanChatRows
	if r.URL.Query().Get("count") == "1" {
		most = 0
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
		rows, total, next, err := peerHumanChatPart(peer, by, threads, one.name == "confirm", after, most)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, row := range rows {
			shown = append(shown, row.Thread)
		}
		if out[one.name+"_total"] = total; most == 0 {
			continue
		}
		out[one.name] = rows
		if next != "" {
			out[one.name+"_next"] = next
		}
	}
	peerHumanChatShow(peer, shown, time.Now())
	writeJSON(w, http.StatusOK, out)
}

func peerHumanChatPart(peer string, by chatCaller, threads []db.ChatThread, confirm bool, after string, most int) (rows []peerHumanChatRow, total int, next string, err error) {
	rows = []peerHumanChatRow{}
	channels := map[string]*db.ChatChannel{}
	var last db.ChatThread
	// A thread that changed may be elsewhere in the list now, so its version is part of the place.
	place := func(t db.ChatThread) string { return fmt.Sprintf("%s.%d", t.RootID, t.Version) }
	skip := after != ""
	for _, t := range threads {
		if confirm && t.ProposedTo != db.ChatOperator {
			continue
		}
		c, seen := channels[t.ChannelID]
		if !seen {
			if c, err = db.GetChatChannel(t.ChannelID); err != nil {
				return nil, 0, "", err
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
			skip = place(t) != after
			continue
		}
		if len(rows) == most {
			if most > 0 {
				next = place(last)
			}
			continue
		}
		row, err := peerHumanChatRowOf(peer, by, t, c, confirm)
		if err != nil {
			return nil, 0, "", err
		}
		rows, last = append(rows, row), t
	}
	if skip {
		// The last one that was shown changed or waits no more: from the start again.
		return peerHumanChatPart(peer, by, threads, confirm, "", most)
	}
	return rows, total, next, nil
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
// the operator, or did until a moment ago, or for what they said they will explain. Every other reason is the same 404.
// With the key of an answer that is there already it finds the thread for the second try.
func peerHumanChatFind(peer, id, key string) (*db.ChatPost, *db.ChatChannel, db.ChatThread, error) {
	none := db.ChatThread{}
	p, c, err := peerHumanChatRoot(peer, id)
	if err != nil {
		return nil, nil, none, err
	}
	states, err := db.ChatThreadsOf([]*db.ChatPost{p})
	if err != nil {
		return nil, nil, none, err
	}
	t, now := states[p.ID], time.Now()
	if !t.Done && (t.WaitsFor == db.ChatOperator || t.ProposedTo == db.ChatOperator) {
		peerHumanChatShow(peer, []string{p.ID}, now)
		return p, c, t, nil
	}
	if peerHumanChatStillShown(peer, p.ID, now) {
		return p, c, t, nil
	}
	if !t.Done {
		// They said that they will explain, and whoever asked waits for it.
		if due, err := db.ChatExplanationDue(p.ID, db.ChatOperator); err != nil || due {
			return p, c, t, err
		}
	}
	if key != "" {
		if used, err := db.ChatKeyUsed(c.ID, db.ChatOperator, key); err != nil || used {
			return p, c, t, err
		}
	}
	return nil, nil, none, errNoHumanChatThread()
}

func errNoHumanChatThread() error {
	return &chatRefError{status: http.StatusNotFound, code: "not_found", message: "no such thread waits for the operator"}
}

// peerHumanChatRoot returns the first post of a thread in a channel that the machine's right covers.
func peerHumanChatRoot(peer, id string) (*db.ChatPost, *db.ChatChannel, error) {
	none := errNoHumanChatThread()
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
	return p, c, nil
}

// peerHumanChatThread serves the thread ?post= with a page of its answers. It marks nothing as
// read here.
func peerHumanChatThread(w http.ResponseWriter, r *http.Request, v *peerView, by chatCaller) {
	if !chatPeerQuery(w, r, "post", "limit", "before", "after") {
		return
	}
	p, c, _, err := peerHumanChatFind(v.peer.InstanceID, r.URL.Query().Get("post"), "")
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
		// Question is the post that asked, or proposed the thread as done, as it was shown: an
		// answer to another one than waits now is refused.
		Question string `json:"question"`
		// Pick are numbers of its options.
		Pick []int `json:"pick"`
		// Confirm that the thread is done, as it was at version Seen, or say that it is NotYet.
		Confirm bool  `json:"confirm"`
		Seen    int64 `json:"seen"`
		NotYet  bool  `json:"not_yet"`
		// Dismiss the question, and with Explain say in the thread what to do instead.
		Dismiss bool   `json:"dismiss"`
		Explain bool   `json:"explain"`
		Key     string `json:"key"`
	}
	if !decodePeerActionLimit(w, r, &body, chatPeerPostBodyLimit) {
		return
	}
	peer := v.peer.InstanceID
	p, c, state, err := peerHumanChatFind(peer, body.Thread, body.Key)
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
	ways := 0
	for _, one := range []bool{picks, body.Confirm, body.NotYet, body.Dismiss} {
		if one {
			ways++
		}
	}
	if ways > 1 || ways == 0 && words == "" || body.Question == "" || body.Confirm != (body.Seen > 0) ||
		body.Dismiss && words != "" || body.Explain && !body.Dismiss {
		writeError(w, http.StatusBadRequest, "invalid_arg", "give the question that is answered, and one answer: words, a pick, confirm with the version that was read, not_yet, or dismiss, with explain or without")
		return
	}
	post := chatPostBody{Thread: p.ID, Body: body.Body, Key: body.Key, Pick: body.Pick}
	if retry, err := db.ChatKeyUsed(c.ID, by.ID, body.Key); err != nil {
		writeChatError(w, err)
		return
	} else if !retry {
		if same, err := peerHumanChatSame(state, body.Question, body.NotYet); err != nil || !same {
			writeChatError(w, cmp.Or(err, db.ErrChatChangedMeanwhile))
			return
		}
	}
	if picks {
		post.Question = body.Question
	}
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
	var sent chatSent
	var ok bool
	if body.Dismiss {
		v.auditDetail = "dismiss question thread=" + p.ID
		asked, err := db.GetChatPost(body.Question)
		if err == nil && asked.Thread() != p.ID {
			err = db.ErrChatPostNotFound
		} else if err == nil && asked.Asks != by.ID {
			err = db.ErrChatNotYourQuestion
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		sent, ok = sendChatQuestionEnd(w, r, by, asked, body.Explain, "", body.Key)
	} else {
		sent, ok = sendChatPost(w, r, by, post, &chatPostFiles{})
	}
	if !ok {
		return
	}
	now, err := chatThreadState(by, p.ID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	now.stripForPeerHuman()
	writeJSON(w, http.StatusOK, map[string]any{"id": sent.post.ID, "seq": sent.post.Seq, "created": sent.created, "state": now})
}

// peerHumanChatSame reports whether what waits for the operator in the thread is still the question
// or the proposal that they were shown. When nothing waits any more, words are one more answer, but
// "not yet" would open again what somebody has settled.
func peerHumanChatSame(t db.ChatThread, question string, notYet bool) (bool, error) {
	if t.ProposedTo != "" || notYet {
		return t.ProposedPost == question, nil
	}
	if t.WaitsFor != db.ChatOperator {
		return true, nil
	}
	asked, err := db.ChatWaitedQuestion(t)
	return asked == nil || asked.ID == question, err
}
