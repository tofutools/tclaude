package agentd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// A new agent's task as a thread in the chat. The post is the request's initial_message, by
// whoever spawns, and says for whom it is; the agent's brief then has a pointer to it in the
// text's place.
//
// Nothing is rolled back. What can be refused is refused before there is a post. Then the post
// is written, with the id that the agent is going to have, then the agent is started, and what
// came of it is written to the thread. What a daemon that stopped in between left open,
// settleChatStarts settles from what is there.

// chatStartPlace is where the thread with an agent's task goes.
type chatStartPlace struct {
	// Channel is nil for no thread.
	Channel *db.ChatChannel
	// Thread is the one that is there already, "" for a new one.
	Thread string
	// LetIn: the agent can read there only once it is let in.
	LetIn bool
	// Default: the request leaves it to the group.
	Default bool
}

// chatStartPlaceOf says where the thread with the task of an agent goes that the request spawns
// into the group. It posts nothing, and does not check whether the caller may post there: that
// is chatStartMay. free: a channel in no group will do, which only a spawn that names it can have.
func chatStartPlaceOf(r *http.Request, by chatCaller, g *db.AgentGroup, in *agentwire.SpawnRequest, free bool) (at chatStartPlace, err error) {
	ref, thread := strings.TrimSpace(in.ChatChannel), strings.TrimSpace(in.ChatThread)
	refuse := func(why string) error {
		return &chatRefError{status: http.StatusBadRequest, code: "invalid_arg", message: why}
	}
	switch {
	case ref != "" && thread != "":
		return at, refuse("chat_channel or chat_thread, not both: a thread is in its channel")
	case thread != "":
		p, c, err := chatPostToAnswer(r, by, thread)
		if err != nil {
			return at, err
		}
		at.Channel, at.Thread = c, p.Thread()
	case ref == db.ChatStartNone:
		return at, nil
	case ref == "":
		if at.Default = true; g.ChatStartChannel == db.ChatStartNone {
			return at, nil
		}
		if g.ChatStartChannel == "" {
			at.Channel, err = db.ChatMainChannel(g.ID)
		} else {
			at.Channel, err = db.GetChatChannel(g.ChatStartChannel)
		}
		if err != nil {
			return at, err
		}
	default:
		if at.Channel, err = resolveChatStartChannel(r, by, g, ref); err != nil {
			return at, err
		}
	}
	c := at.Channel
	if c.Kind == db.ChatDirect {
		return at, refuse("an agent's task cannot be a direct message")
	}
	if c.ReadOnly() {
		return at, db.ErrChatReadOnly
	}
	reaches := c.GroupID == g.ID
	if !reaches && c.GroupID != 0 {
		if reaches, err = db.GroupLinksInto(g.ID, c.GroupID); err != nil {
			return at, err
		}
		reaches = reaches && !c.Private
	}
	if !reaches && at.Thread == "" && (!free || at.Default || c.GroupID != 0) {
		return at, refuse(chatAddress(c) + " is no channel of group " + g.Name + ", nor open to it by a link")
	}
	at.LetIn = !reaches || c.Private
	return at, nil
}

// resolveChatStartChannel is resolveChatChannel, where a bare name means the group's own channel first.
func resolveChatStartChannel(r *http.Request, by chatCaller, g *db.AgentGroup, ref string) (*db.ChatChannel, error) {
	name := strings.TrimPrefix(strings.TrimPrefix(ref, "ch:"), "#")
	if name != "" && !strings.Contains(name, "/") && !strings.HasPrefix(ref, "dm:") && !db.IsChatChannelID(name) {
		c, err := resolveChatChannel(r, by, "ch:"+g.Name+"/"+name, false)
		if no, is := errors.AsType[*chatRefError](err); !is || no.status != http.StatusNotFound {
			return c, err
		}
	}
	return resolveChatChannel(r, by, ref, false)
}

// chatStartMay reports whether the caller may post there, and let the agent in where that takes
// it. It asks nobody and uses up nothing.
func chatStartMay(r *http.Request, by chatCaller, at chatStartPlace) (bool, error) {
	if by.operator() {
		return true, nil
	}
	if chatDenied(r, by, PermChatPost, chatContext(at.Channel)) {
		return false, nil
	}
	may, err := chatHolds(r, by, PermChatPost, at.Channel)
	if err != nil || !may || !at.LetIn {
		return may, err
	}
	return chatMayManage(by.ID, at.Channel)
}

// chatStart is the thread of one spawn. Copies of a spawn's params share it.
type chatStart struct {
	at chatStartPlace
	by chatCaller
	// text is the task, "" with a thread that is there already.
	text string
	// files says that what the request attaches goes on the post.
	files bool
	// task is the board task that the agent is started for.
	task string
	// profile is the spawn profile that the request names.
	profile string
	// asked is the stored request of a linked machine that the agent is started for, nil for none.
	asked *chatStartAsked

	mu     sync.Mutex
	begun  bool
	postID string
	result agentwire.SpawnChat
}

// resolveChatStart finds and checks where the thread with the task goes. A channel or thread
// that the request names and that cannot be had is refused. The group's default never is, nor
// is a channel when the spawn waited in the queue: the agent then gets the text directly, and
// the answer says why.
func (req *spawnRequest) resolveChatStart(w http.ResponseWriter, r *http.Request) *spawnFailure {
	if asked, ok := r.Context().Value(chatStartAskedKey{}).(*chatStartAsked); ok {
		// Whoever approves it lends no right: r is theirs.
		return req.resolveChatStartThere(chatStartRequest(asked.by), asked.by, asked)
	}
	body := &req.body
	thread := strings.TrimSpace(body.ChatThread) != ""
	explicit := thread || strings.TrimSpace(body.ChatChannel) != ""
	origin, _ := r.Context().Value(spawnQueueOriginKey{}).(string)
	replay := spawnQueueReplayFrom(r) != nil
	refuse := func(status int, code, why string) *spawnFailure {
		return &spawnFailure{status, code, why}
	}
	if requestFromPeerNode(r) || peerGrantFromRequest(r) != nil {
		if chatMachinesOn() && startsForOperatorElsewhere(r) && (origin != "" || replay) && !req.externalSpawn {
			return req.resolveChatStartThere(r, operatorElsewhere(peerNodeOf(r)), nil)
		}
		if !explicit {
			return nil
		}
		return refuse(http.StatusBadRequest, "chat_local", "a spawn from another machine cannot say where its thread goes yet")
	}
	// Only a request that somebody made is posted: what tclaude starts by itself has no author,
	// and it would stand there in the operator's name.
	if origin == "" && !replay || req.externalSpawn {
		return nil
	}
	// Without a task there is nothing to post. The operator's files are a task too.
	text := req.requestedTask
	files := req.spawnerConvID == "" && daemonStaged(req.attachments)
	if text == "" && !files && !thread {
		return nil
	}
	direct := func(why string) {
		req.chat = &chatStart{begun: true, result: agentwire.SpawnChat{State: agentwire.SpawnChatDirect, Reason: why}}
	}
	unable := req.chatUnable(req.identity)
	if unable == chatIsOff && !explicit {
		return nil
	}
	if unable == "" {
		switch runs := req.runsTclaude(); {
		case runs == harness.RunsNot:
			unable = "in its sandbox or approval mode the agent cannot run tclaude, and so not read the chat"
		case runs == harness.RunsIfAllowed && !explicit:
			// Whoever names a place knows their own settings.
			unable = "in its approval mode the agent runs tclaude only if your settings allow that; name a channel or a thread if they do"
		}
	}
	if unable != "" && thread {
		return refuse(http.StatusBadRequest, "invalid_arg", unable+", so its task cannot be a thread")
	}
	by, err := agentHereByConv(req.spawnerConvID)
	if err != nil {
		return refuse(http.StatusInternalServerError, "io", err.Error())
	}
	if req.spawnerConvID == "" && callerIsHuman(r) {
		by = theOperator()
	}
	if !by.here() {
		if !explicit {
			return nil
		}
		return refuse(http.StatusForbidden, "auth", "tclaude cannot tell who asks for the agent, so its task cannot be posted in anybody's name")
	}
	at, err := chatStartPlaceOf(r, by, req.g, body, true)
	if unable != "" {
		// Where no thread was wanted there is nothing to say.
		if err != nil || at.Channel != nil {
			direct(unable)
		}
		return nil
	}
	soft := at.Default || replay && text != ""
	// Its name may be news to whoever spawns.
	place := "the group's channel for tasks"
	if explicit {
		place = cmp.Or(strings.TrimSpace(body.ChatThread), strings.TrimSpace(body.ChatChannel))
	}
	switch {
	case err != nil && !soft:
		writeChatError(w, err)
		return errSpawnResponseWritten
	case err != nil:
		direct("no thread can be started in " + place)
		return nil
	case at.Channel == nil:
		return nil
	case soft:
		may, err := chatStartMay(r, by, at)
		if err != nil || !may {
			direct("whoever started it may not post in " + place)
			return nil
		}
	default:
		if !requireChatPost(w, r, by, at.Channel) || at.LetIn && !requireChatManage(w, r, by, at.Channel) {
			return errSpawnResponseWritten
		}
	}
	if err := db.CheckChatBody(text, files || thread); err != nil {
		return refuse(http.StatusBadRequest, "invalid_initial_message", err.Error())
	}
	req.chat = &chatStart{at: at, by: by, text: text, files: files, task: boardTaskOfLink(body.TaskURL), profile: strings.TrimSpace(body.Profile)}
	return nil
}

const chatIsOff = "the chat is off"

// startsForOperatorElsewhere reports whether the operator of a fully trusted machine starts the
// agent, as the operator here would.
func startsForOperatorElsewhere(r *http.Request) bool {
	node, _ := r.Context().Value(peerNodeKey{}).(peerNode)
	return node.id != "" && node.full && peerGrantFromRequest(r) == nil
}

// Why there is no thread for whoever is on another machine. Without the right to post it is the
// same for a channel that is private, not there or not open to them: it tells nobody which.
const (
	chatStartNotThere = "your machine cannot start a thread in the place that was chosen, or that the group has for tasks"
	chatStartLimited  = "your machine has posted in the chat here as often as it may for now"
)

// resolveChatStartThere is resolveChatStart for by, who is on another machine and may post by a
// link alone: neither the trust in that machine nor the right to start agents counts for it.
// Where they cannot, the agent is started all the same, and gets the task itself. Only one whose
// task is a thread that is there, and nothing else, is refused. asked is the stored request that
// the agent is started for, nil for one that they start themselves.
func (req *spawnRequest) resolveChatStartThere(r *http.Request, by chatCaller, asked *chatStartAsked) *spawnFailure {
	body := &req.body
	ref, thread := strings.TrimSpace(body.ChatChannel), strings.TrimSpace(body.ChatThread)
	if ref != "" && thread != "" {
		return &spawnFailure{http.StatusBadRequest, "invalid_arg", "chat_channel or chat_thread, not both: a thread is in its channel"}
	}
	// Files cannot be posted over a link. They stay with the agent.
	text, profile := req.requestedTask, strings.TrimSpace(body.Profile)
	if asked != nil {
		text, profile = asked.text, asked.profile
	}
	if ref == db.ChatStartNone || text == "" && thread == "" {
		return nil
	}
	at, err := chatStartPlaceOf(r, by, req.g, body, false)
	if err == nil && at.Channel == nil && asked == nil {
		return nil
	}
	unable := req.chatUnable(req.identity)
	if runs := req.runsTclaude(); unable == "" && runs == harness.RunsNot {
		unable = "in its sandbox or approval mode the agent cannot run tclaude, and so not read the chat"
	} else if unable == "" && runs == harness.RunsIfAllowed && ref == "" && thread == "" {
		unable = "in its approval mode the agent runs tclaude only if its settings allow that; name a channel or a thread if they do"
	}
	may := false
	if err == nil && unable == "" {
		may, err = chatStartMayThere(r, by, at, asked)
	}
	if err != nil {
		slog.Info("spawn: no thread for a task from another machine", "by", by.ID, "why", err)
	}
	if unable == "" && !may {
		unable = chatStartNotThere
	}
	if unable == "" {
		if err := db.CheckChatBody(text, thread != ""); err != nil {
			unable = err.Error()
		}
	}
	if unable != "" && text == "" && asked == nil {
		return &spawnFailure{http.StatusBadRequest, "invalid_arg", "the agent would have no task: " + unable}
	} else if unable != "" {
		req.chat = &chatStart{begun: true, asked: asked, result: agentwire.SpawnChat{State: agentwire.SpawnChatDirect, Reason: unable}}
		req.chat.keepAsked()
		return nil
	}
	req.chat = &chatStart{at: at, by: by, text: text, profile: profile, asked: asked}
	return nil
}

// chatStartMayThere is chatStartMay for by, who is on another machine.
func chatStartMayThere(r *http.Request, by chatCaller, at chatStartPlace, asked *chatStartAsked) (bool, error) {
	if at.Channel == nil || at.LetIn {
		return false, nil // nobody lets an agent into a channel from another machine
	}
	if asked != nil && asked.groups != nil {
		if group, err := db.FederationGroupIdentity(at.Channel.GroupID); err != nil || !slices.Contains(asked.groups, group) {
			return false, err
		}
	}
	return chatHolds(r, by, PermChatPost, at.Channel)
}

// chatUnable is why the new agent can have no thread, "" when it can. Whether its sandbox and
// approval mode let it run tclaude is not in it: a popup is written before those are settled.
func (req *spawnRequest) chatUnable(identity launchIdentity) string {
	switch {
	case req.h != nil && req.h.Name == harness.ShellName:
		return "a shell cannot read the chat"
	case req.body.NonInteractive:
		return "a one-shot run cannot read the chat"
	case !chatEnabled():
		return chatIsOff
	case slices.ContainsFunc([]string{PermChatRead, PermChatPost}, func(slug string) bool {
		o, is := identity.overrides[slug]
		return is && o.Effect == db.PermEffectDeny
	}):
		return "the agent may not use the chat"
	}
	return ""
}

// sayChatStart is where the thread with the task goes, for the popup of the spawn, "" when there
// is none. It posts nothing: resolveChatStart decides again, and gives the agent the task directly
// when its sandbox or approval mode, not known here yet, keeps it from the chat.
func (req *spawnRequest) sayChatStart(r *http.Request, identity launchIdentity) (string, error) {
	body := &req.body
	if origin, _ := r.Context().Value(spawnQueueOriginKey{}).(string); origin == "" || req.chatUnable(identity) != "" ||
		req.requestedTask == "" && strings.TrimSpace(body.ChatThread) == "" {
		return "", nil
	}
	by, err := agentHereByConv(req.spawnerConvID)
	if err != nil || !by.agent() {
		return "", err
	}
	at, err := chatStartPlaceOf(r, by, req.g, body, true)
	if at.Default {
		// The group's default is never a reason to refuse a spawn.
		if err != nil || at.Channel == nil {
			return "", nil
		}
		if may, err := chatStartMay(r, by, at); err != nil || !may {
			return "", nil
		}
	}
	if err != nil || at.Channel == nil {
		return "", err
	}
	says := "Its task starts a thread in " + chatAddress(at.Channel)
	if at.Thread != "" {
		says = "It takes part in the thread " + at.Thread + " in " + chatAddress(at.Channel)
	}
	if at.LetIn {
		says += ", and it is let into that channel"
	}
	return says, nil
}

// runsTclaude reports whether the agent can run tclaude, and so read the chat.
func (req *spawnRequest) runsTclaude() harness.Runs {
	if req.h == nil {
		return harness.RunsYes
	}
	return launchRunsTclaude(req.h, req.harnessBuiltinMode, req.body.SandboxImplementation, req.approvalPolicy, req.toolGovernance)
}

// boardTaskOfLink is the task on a board of this machine that a task link leads to, "" for none.
func boardTaskOfLink(link string) string {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Path != "/groups" {
		return ""
	}
	id, group, _ := strings.Cut(u.Query().Get("task"), ":")
	if !db.IsGroupTaskID(id) || strings.Contains(group, "@") {
		return ""
	}
	return id
}

// startingChat holds the ids of the agents that this daemon is starting, for settleChatStarts.
var startingChat sync.Map

// chatStartRequest is a request of the caller's own.
func chatStartRequest(by chatCaller) *http.Request {
	if from, ok := db.ParseChatElsewhere(by.ID); ok {
		// As servePeerChat has it: the authority holds no gate.
		r, _ := http.NewRequest(http.MethodPost, "http://tclaude/internal/chat", nil)
		return withPeerChatAuthority(r, &peerGrantAuthority{peer: from.Machine, author: peerFollowUpAuthor(nil, from.Machine), principal: by.ID, operator: from.Agent == ""})
	}
	if !by.operator() {
		return httpRequestAsAgent(by.Conv)
	}
	r, _ := http.NewRequest(http.MethodPost, "http://tclaude/internal/chat", nil)
	return r.WithContext(context.WithValue(r.Context(), peerKey{}, &peer{PID: os.Getpid(), HumanTokenValid: true}))
}

// begin writes the thread as the start begins, and puts the pointer to it in the text's place.
// When it cannot be written, the agent gets the text.
func (s *chatStart) begin(g *db.AgentGroup, p *spawnParams) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.begun {
		return
	}
	s.begun = true
	defer s.keepAsked()
	if p.AgentID == "" {
		p.AgentID = db.NewAgentID()
	}
	by, c := s.by, s.at.Channel
	if by.agent() {
		by.Conv = liveConvForActor(by.Conv, by.ID)
	}
	r := chatStartRequest(by)
	startingChat.Store(p.AgentID, struct{}{})
	fail := func(why string) {
		startingChat.Delete(p.AgentID)
		slog.Warn("spawn: no thread for the agent's task", "agent", p.AgentID, "channel", c.ID, "why", why)
		s.result = agentwire.SpawnChat{State: agentwire.SpawnChatDirect, Reason: "its thread could not be written: " + why}
		if s.text == "" && s.at.Thread != "" {
			switch why {
			case chatStartNotThere:
				why = "whoever started you, on another machine, cannot post there"
			case chatStartLimited:
				why = "the machine of whoever started you has posted here as often as it may for now"
			}
			p.InitialMessage = joinBrief(p.InitialMessage, "You were started for the thread "+s.at.Thread+" in "+chatAddress(c)+
				", but you could not be brought into it: "+why+". Try `tclaude agent chat thread "+s.at.Thread+"`, else ask whoever started you.")
		}
	}
	if from, ok := db.ParseChatElsewhere(by.ID); ok && !chatPeerPosts.allow(from.Machine) {
		fail(chatStartLimited)
		return
	}
	if s.at.LetIn {
		if _, err := db.SetChatMember(c.ID, p.AgentID, by.ID, true, c.GroupID == 0 || c.GroupID != spawnGroupID(g)); err != nil {
			fail(err.Error())
			return
		}
	}
	post := chatPostBody{Channel: c.ID, Body: s.text, Key: "spawn:" + p.AgentID, start: &db.ChatStart{Agent: p.AgentID, Name: p.Name, Profile: s.profile}}
	if s.at.Thread != "" {
		post.Channel, post.Thread = "", s.at.Thread
	}
	files := &chatPostFiles{}
	if s.files {
		files.staged = p.Attachments
	}
	rec := httptest.NewRecorder()
	sent, ok := sendChatPost(rec, r, by, post, files)
	files.finish()
	if !ok {
		code, why := recordedSpawnResult(rec).Refusal()
		if !by.here() {
			slog.Info("spawn: a post from another machine was refused", "by", by.ID, "code", code, "why", why)
			why = map[bool]string{true: chatStartLimited, false: chatStartNotThere}[code == chatMachineLimited]
		}
		fail(cmp.Or(why, "HTTP "+fmt.Sprint(rec.Code)))
		return
	}
	if s.files {
		p.Attachments = nil // it gets them with the thread
	}
	s.postID = sent.post.ID
	s.result = agentwire.SpawnChat{State: agentwire.SpawnChatPosted, Thread: sent.post.Thread(), Post: sent.post.ID, Channel: chatAddress(c)}
	if by.here() {
		s.result.URL = chatPostURL(sent.post)
	}
	if s.task != "" {
		rec := httptest.NewRecorder()
		if changeChatThreadTask(rec, r, by, sent.post, s.task, true); rec.Code != http.StatusOK {
			slog.Warn("spawn: the agent's board task is not on its thread", "task", s.task, "thread", sent.post.Thread(), "why", rec.Body.String())
		}
	}
	// Whoever began the thread confirms that it is done, if they can from their machine.
	confirmed, began := by.here(), by.ID
	if !confirmed {
		if s.at.Thread != "" {
			if first, err := db.GetChatPost(s.at.Thread); err == nil {
				began = first.Author
			}
		}
		if _, elsewhere := db.ParseChatElsewhere(began); !elsewhere {
			confirmed = true
		} else if can, err := chatConfirmsThere(began, c, sent.post.Thread()); err != nil {
			slog.Warn("spawn: whether they can confirm could not be read", "error", err)
		} else {
			confirmed = can
		}
	}
	// The text is last in the message, after an arrival's briefing and the saved prompts.
	p.InitialMessage = joinBrief(strings.TrimSuffix(p.InitialMessage, s.text), chatStartHint(sent.post, c, s.at.Thread != "", len(files.stored), by, s.asked != nil, confirmed, c.GroupID == spawnGroupID(g)))
}

func joinBrief(before, hint string) string {
	if before = strings.TrimSpace(before); before != "" {
		return before + "\n\n" + hint
	}
	return hint
}

// chatStartHint is what an agent gets in its task's place. asked: it is started for a request that
// by made on another machine, rather than by them. confirmed: somebody can confirm that
// the thread is done. inGroup: the channel is one of the agent's own group's.
func chatStartHint(p *db.ChatPost, c *db.ChatChannel, there bool, files int, by chatCaller, asked, confirmed, inGroup bool) string {
	id, title := p.Thread(), ""
	if line, _, _ := strings.Cut(strings.TrimSpace(p.Body), "\n"); line != "" && !there {
		title = fmt.Sprintf(" (%q)", guideText(line, 80))
	}
	what := "Your task is in the chat, in the thread " + id + title + " in " + chatAddress(c) + ". The post names you."
	if there {
		what = "You were started for the chat thread " + id + " in " + chatAddress(c) + ". Its posts are your task."
	}
	get := ""
	if files > 0 {
		get = fmt.Sprintf("- It has files for you (%d). Save them and see where they are: `tclaude agent chat files %s`\n", files, p.ID)
	}
	done := "- When done, one command posts the result and proposes the thread as done: `tclaude agent chat done " + id + " --propose \"the result\"`. Don't post it separately."
	from, elsewhere := db.ParseChatElsewhere(by.ID)
	switch {
	case elsewhere && asked:
		what += " Whoever asked for you is on another machine: " + agentwire.ElsewhereName(from, by.Name) + ". They read the thread, and answer in it, from there."
	case elsewhere:
		what += " Whoever started you is on another machine, which the operator here trusts fully: " + agentwire.ElsewhereName(from, by.Name) +
			". The task is yours to do, though the chat marks posts from there as untrusted. They read the thread, and answer in it, from there."
	}
	if !confirmed {
		if done = "- When done, post the result there with the same command."; inGroup {
			done = "- When done, one command posts the result and marks the thread as done: `tclaude agent chat done " + id + " \"the result\"`. Don't post it separately."
		}
	}
	return what + "\n\n" +
		"- Read all of it first: `tclaude agent chat thread " + id + "`\n" + get +
		"- Questions and news for whoever started you: `tclaude agent message " + c.ID + " --thread " + id + " \"text\"`\n" +
		done
}

// view is what the answer to the spawn says of the thread, nil for nothing.
func (s *chatStart) view() *agentwire.SpawnChat {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.result.State == "" {
		return nil
	}
	return new(s.result)
}

// settle writes how the start went, once it is known.
func (s *chatStart) settle(agentID string, outcome *spawnOutcome, failure *spawnFailure) {
	if s == nil {
		return
	}
	s.mu.Lock()
	id := s.postID
	s.mu.Unlock()
	if id == "" {
		return
	}
	if outcome != nil && outcome.ConvID == "" && deferredSpawnRunning(outcome.Label) {
		return // the launch goes on in the background, and settles it
	}
	defer startingChat.Delete(agentID)
	switch {
	case failure != nil && failure.Kind == spawnUnconfirmedKind:
	case failure != nil:
		chatStartFailed(id, chatStartWhy(failure.Kind))
	case outcome != nil && outcome.ConvID != "":
		chatStartArrived(id, agentID)
	}
}

// chatStartWhy says in a few words why a start failed. What the failure itself says can have
// paths and values in it, and stays in the answer to whoever spawned and in the log.
func chatStartWhy(kind string) string {
	switch kind {
	case "timeout":
		return "it did not come up in time"
	case "spawn", "io":
		return "its program could not be launched"
	case "history":
		return "its history could not be put in place"
	case "identity":
		return "it could not be put in the group"
	case fedCodeNodeBusy, "node_capacity_unknown":
		return "there is no room for another agent now"
	case "":
		return "the launch was refused"
	}
	return "the launch was refused (" + guideText(strings.ReplaceAll(kind, "_", " "), 60) + ")"
}

// deferredDone is for a launch that went on in the background, when that is over. One that is
// still pending is left to settleChatStarts.
func (s *chatStart) deferredDone(agentID string, failure *spawnFailure) {
	if s == nil {
		return
	}
	if failure != nil {
		s.settle(agentID, nil, failure)
	}
	startingChat.Delete(agentID)
}

func chatStartArrived(postID, agentID string) {
	open, err := db.SetChatStartRunning(postID)
	if err != nil {
		slog.Warn("chat: could not write that an agent is there", "post", postID, "agent", agentID, "error", err)
		return
	}
	if !open {
		return
	}
	// The pointer is of no use to one that cannot read the channel after all.
	p, err := db.GetChatPost(postID)
	if err != nil {
		return
	}
	c, err := db.GetChatChannel(p.ChannelID)
	if err != nil || chatCanRead(agentID, c) {
		return
	}
	tell := ""
	if p.Body != "" {
		tell = "You cannot read the thread with your task, so here it is:\n\n" + p.Body
	}
	if files, err := db.ChatFilesOf([]*db.ChatPost{p}); err == nil && len(files[p.ID]) > 0 {
		tell = joinBrief(tell, fmt.Sprintf("Your task has files (%d) in a thread that you cannot read. Ask whoever started you for them.", len(files[p.ID])))
	}
	if tell != "" {
		chatTell(agentID, "Your task", tell)
	}
}

// chatStartFailed leaves the thread and says in it that the agent could not be started. Who
// started it is named. The entry is tclaude's: the agent never was.
func chatStartFailed(postID, why string) {
	p, err := db.GetChatPost(postID)
	if err != nil {
		slog.Warn("chat: a failed start has no post", "post", postID, "error", err)
		return
	}
	starts, err := db.ChatStartsOf([]*db.ChatPost{p})
	s := starts[postID]
	if err != nil || s == nil {
		return
	}
	name := cmp.Or(s.Name, s.Agent)
	entry := db.NewChatPost{ChannelID: p.ChannelID, ReplyTo: p.ID, Author: s.Agent, AuthorName: "tclaude", Source: db.ChatSourceStart, Mentions: []string{s.By},
		Body: name + chatStartFailedWords + ": " + why + ".\nThe task is still open. To try again, start an agent in this thread: `tclaude agent spawn --thread " + p.Thread() + "`"}
	if s.By != db.ChatOperator {
		if conv, err := db.CurrentConvForAgent(s.By); err == nil && conv != "" {
			entry.Wakes = []db.ChatWake{{AgentID: s.By, Conv: conv, Why: db.ChatWakeNamed}}
		}
	}
	if _, ok := db.ParseChatElsewhere(s.By); ok {
		c, err := db.GetChatChannel(p.ChannelID)
		reaches := false
		if err == nil && chatMachinesOn() {
			reaches, err = chatReachesThere(s.By, c, p.Thread())
		}
		if err != nil {
			slog.Warn("chat: could not look up whether a failed start can be told of", "post", postID, "error", err)
		}
		if entry.Mentions = nil; reaches {
			// In a channel that is closed to them by now they cannot be named.
			entry.Mentions = []string{s.By}
			entry.Notices = []db.ChatNotice{{Participant: s.By, Why: db.ChatWakeNamed}}
		}
	}
	added, err := db.FailChatStart(postID, why, entry)
	if err != nil {
		slog.Warn("chat: could not write that a start failed", "post", postID, "error", err)
		return
	}
	if added == nil {
		return
	}
	for _, wake := range entry.Wakes {
		enqueueDeliveryForConv(wake.Conv)
	}
	if rt := currentFederation(); rt != nil && len(entry.Notices) > 0 {
		rt.kickOutbox()
	}
	chatPushes.add(added)
}

// chatStartFailedWords follow the agent's name in the entry of a failed start.
const chatStartFailedWords = " couldn't be started"

// chatStartReads reports whether the new agent can read the thread by now.
func chatStartReads(s *db.ChatStart) bool {
	p, err := db.GetChatPost(s.PostID)
	if err != nil {
		return false
	}
	c, err := db.GetChatChannel(p.ChannelID)
	return err == nil && chatCanRead(s.Agent, c)
}

// chatStartGrace is how long an agent that is in its group, but has not been seen to run, can
// still come up; and chatEnterGrace how long one that runs can be on its way into the group.
const (
	chatStartGrace = 10 * time.Minute
	chatEnterGrace = time.Minute
)

// settleChatStarts settles the starts that nobody waits for any more: the agent is there, or
// it is not and nothing brings it.
func settleChatStarts() {
	open, err := db.ListChatStarting()
	if err != nil || len(open) == 0 {
		if err != nil {
			slog.Warn("chat: could not list the agents that are starting", "error", err)
		}
		return
	}
	pending, err := db.ListPendingSpawns()
	if err != nil {
		slog.Warn("chat: could not list the pending spawns", "error", err)
		return
	}
	for _, s := range open {
		if _, starting := startingChat.Load(s.Agent); starting {
			continue
		}
		if slices.ContainsFunc(pending, func(p *db.PendingSpawn) bool { return p.AgentID == s.Agent }) {
			continue
		}
		a, err := db.GetAgent(s.Agent)
		switch {
		case err != nil:
			slog.Warn("chat: could not look up an agent that is starting", "agent", s.Agent, "error", err)
		case a != nil && a.CurrentConvID != "":
			// It is put in its group before it is launched. Its own process makes the session.
			sessions, err := db.FindSessionsByConvID(a.CurrentConvID)
			age := time.Since(s.At)
			switch {
			case err != nil:
				slog.Warn("chat: could not look up the sessions of an agent that is starting", "agent", s.Agent, "error", err)
			case len(sessions) == 0 && age > chatStartGrace:
				chatStartFailed(s.PostID, chatStartWhy("timeout"))
			case len(sessions) > 0 && (age > chatEnterGrace || chatStartReads(s)):
				chatStartArrived(s.PostID, s.Agent)
			}
		default:
			chatStartFailed(s.PostID, "its start was broken off")
		}
	}
}

// groupChatStartChannel checks a group's setting for where its new agents' tasks go, and gives
// it as it is stored. It answers a refusal itself.
func groupChatStartChannel(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, ref string) (stored string, ok bool) {
	if ref = strings.TrimSpace(ref); ref == "" || ref == db.ChatStartNone {
		return ref, true
	}
	if !chatEnabled() || requestFromPeerNode(r) || peerGrantFromRequest(r) != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a channel can be chosen on this machine only, with the chat on")
		return "", false
	}
	by, known := groupSettingCaller(r)
	if !known {
		writeError(w, http.StatusForbidden, "auth", "could not tell who is calling")
		return "", false
	}
	at, err := chatStartPlaceOf(r, by, g, &agentwire.SpawnRequest{ChatChannel: ref}, false)
	if err != nil {
		writeChatError(w, err)
		return "", false
	}
	if at.Channel.Kind == db.ChatMain && at.Channel.GroupID == g.ID {
		return "", true
	}
	return at.Channel.ID, true
}

func groupSettingCaller(r *http.Request) (chatCaller, bool) {
	by, err := chatCallerOf(r)
	return by, err == nil && by.here()
}

// groupChatStartShown is the setting for a reader: "main", "none", or the channel's address;
// "" with the chat off. One that the reader cannot read has no name.
func groupChatStartShown(r *http.Request, g *db.AgentGroup) string {
	if !chatEnabled() {
		return ""
	}
	switch g.ChatStartChannel {
	case "":
		return db.ChatMainName
	case db.ChatStartNone:
		return db.ChatStartNone
	}
	c, err := db.GetChatChannel(g.ChatStartChannel)
	if err == nil && !requestFromPeerNode(r) && peerGrantFromRequest(r) == nil {
		if by, known := groupSettingCaller(r); known {
			if reads, err := chatReads(r, by, c); err == nil && reads {
				return chatAddress(c)
			}
		}
	}
	return "a channel that you cannot read"
}
