package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// The chat's routes (docs/chat-reference.md), all behind features.chat.

const (
	chatPageDefault = 30
	chatPageMax     = 200
)

// chatRoutes are served to agents and the CLI on the daemon's socket, and to
// the operator's dashboard.
var chatRoutes = []struct {
	pattern string
	handler func(http.ResponseWriter, *http.Request, chatseam.Caller)
}{
	{"GET /v1/chat/channels", handleChatChannels},
	{"POST /v1/chat/channels", handleChatChannelCreate},
	{"PATCH /v1/chat/channels", handleChatChannelEdit},
	{"GET /v1/chat/places", handleChatPlaces},
	{"GET /v1/chat/places/threads", handleChatPlaceThreads},
	{"GET /v1/chat/members", handleChatMembers},
	{"POST /v1/chat/members", handleChatAddMember},
	{"DELETE /v1/chat/members", handleChatRemoveMember},
	{"POST /v1/chat/admins", handleChatAdminAdd},
	{"DELETE /v1/chat/admins", handleChatAdminRemove},
	{"GET /v1/chat/invitations", handleChatInvitations},
	{"POST /v1/chat/invitations", handleChatInvitationAdd},
	{"DELETE /v1/chat/invitations", handleChatInvitationCancel},
	{"POST /v1/chat/invitations/answer", handleChatInvitationAnswer},
	{"GET /v1/chat/history", handleChatHistory},
	{"GET /v1/chat/catch-up", handleChatCatchUp},
	{"POST /v1/chat/posts", handleChatPost},
	{"PATCH /v1/chat/posts", handleChatPostEdit},
	{"PATCH /v1/chat/questions", handleChatQuestionEnd},
	{"DELETE /v1/chat/posts", handleChatPostDelete},
	{"POST /v1/chat/copies", handleChatCopy},
	{"POST /v1/chat/folds", handleChatFold},
	{"POST /v1/chat/reactions", handleChatReactionAdd},
	{"DELETE /v1/chat/reactions", handleChatReactionRemove},
	{"GET /v1/chat/emojis", handleChatEmojis},
	{"GET /v1/chat/sending", handleChatSending},
	{"GET /v1/chat/posts/{post}/files", handleChatFiles},
	{"GET /v1/chat/posts/{post}/files/{file}", handleChatFile},
	{"GET /v1/chat/threads", handleChatThread},
	{"PATCH /v1/chat/threads", handleChatThreadState},
	{"GET /v1/chat/waiting", handleChatWaiting},
	{"POST /v1/chat/waiting/drop", handleChatWaitingDrop},
	{"POST /v1/chat/read", handleChatRead},
	{"GET /v1/chat/mutes", handleChatMutes},
	{"POST /v1/chat/mutes", handleChatMute},
	{"DELETE /v1/chat/mutes", handleChatUnmute},
	{"POST /v1/chat/mutes/seen", handleChatBackSeen},
	{"POST /v1/chat/direct", handleChatDirectList},
	{"GET /v1/chat/unread", handleChatUnread},
	{"POST /v1/chat/wakes", handleChatWakes},
	{"GET /v1/chat/mailboxes", handleChatMailboxes},
	{"GET /v1/chat/search", handleChatSearch},
	{"GET /v1/chat/refs", handleChatRefs},
}

func registerChatRoutes(mux *http.ServeMux) {
	for _, route := range chatRoutes {
		mux.HandleFunc(route.pattern, chatRoute(route.handler))
	}
}

func registerDashboardChatRoutes(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc) {
	for _, route := range chatRoutes {
		mux.HandleFunc(route.pattern, wrap(chatRoute(route.handler)))
	}
}

type chatChannelJSON struct {
	ID string `json:"id"`
	// Address is what a command takes for the channel: ch:group/name, or its
	// id when it is archived. A direct message is dm:<who>, or its id for the
	// operator when it is between two agents.
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Group   string `json:"group,omitempty"`
	Name    string `json:"name"`
	Descr   string `json:"description,omitempty"`
	Private bool   `json:"private"`
	// ReadOnly: the channel or its group is archived, or its group deleted.
	ReadOnly     bool   `json:"read_only"`
	ArchivedAt   string `json:"archived_at,omitempty"`
	GroupDeleted bool   `json:"group_deleted,omitempty"`
	// NoGroup: it was made in no group, so that only who was let in is in it.
	NoGroup   bool   `json:"no_group,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt string `json:"created_at"`
	LastSeq   int64  `json:"last_seq"`
	Version   int64  `json:"version"`
	// MembersVersion goes up when somebody comes, goes, is invited or changes standing.
	MembersVersion int64 `json:"members_version"`
	// Admins are the ids of its admins, of those who are in it.
	Admins []string `json:"admins,omitempty"`
	// ByLink is, in an agent's list, the group of its own from which a link lets it use the
	// channel, when nothing else does.
	ByLink string `json:"by_link,omitempty"`
	// LinksIn are, in the operator's list, the groups whose agents use the channel by a link.
	LinksIn []string `json:"links_in,omitempty"`
	// OpenThreads are its threads that are not done.
	OpenThreads int `json:"open_threads,omitempty"`
	// Along says, in the operator's lists and pages, that they are not in the
	// channel: "direct" between two agents, "private", or "left".
	Along string `json:"along,omitempty"`
	// ReadSeq and Unread are in the operator's lists and pages.
	ReadSeq *int64          `json:"read_seq,omitempty"`
	Unread  *chatUnreadJSON `json:"unread,omitempty"`
	// Mute is there while the operator has the whole channel muted.
	Mute *chatMuteJSON `json:"mute,omitempty"`
	// Closed, RecentAt and Waits are at the operator's own direct messages: it is closed in the
	// list, when it was used last, and that something in it waits for them (chat_direct_list.go).
	Closed   bool   `json:"closed,omitempty"`
	RecentAt string `json:"recent_at,omitempty"`
	Waits    bool   `json:"waits,omitempty"`
	// Machine is the linked machine that the channel is on, "" for this one.
	Machine string `json:"machine,omitempty"`
}

func chatChannelView(c *db.ChatChannel, by chatseam.Caller) chatChannelJSON {
	var members []db.ChatMember
	if c.Kind == db.ChatDirect {
		// A failed read leaves the id, which is an address too.
		members, _ = db.ListChatMembers(c.ID)
	}
	out := chatChannelViewWith(c, by, members, core.ChatParticipantName)
	if c.Kind == db.ChatTopic && by.Here() {
		// A failed read leaves them out, as with the names.
		admins, _ := db.ChatAdmins(c.ID)
		out.Admins = admins[c.ID]
	}
	return out
}

// chatChannelViewWith is chatChannelView with a direct channel's members, and what
// gives their names, for a list of many.
func chatChannelViewWith(c *db.ChatChannel, by chatseam.Caller, members []db.ChatMember, name func(id string) string) chatChannelJSON {
	out := chatChannelJSON{ID: c.ID, Address: chatAddress(c), Kind: c.Kind, Group: c.GroupName, Name: c.Name, Descr: c.Descr,
		Private: c.Private, ReadOnly: c.ReadOnly(), ArchivedAt: core.Rfc3339(c.ArchivedAt), GroupDeleted: c.GroupDeleted(), NoGroup: c.Ungrouped,
		CreatedBy: c.CreatedBy, CreatedAt: core.Rfc3339(c.CreatedAt), LastSeq: c.LastSeq, Version: c.Version, MembersVersion: c.MembersVersion}
	if c.Kind != db.ChatDirect {
		return out
	}
	out.Name = chatDirectName(members, by, name)
	if other := chatOther(members, by.ID); other != "" {
		out.Address = "dm:" + other
	}
	return out
}

type chatPostJSON struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	Seq       int64  `json:"seq"`
	Thread    string `json:"thread,omitempty"`
	// Author is an agent id or "operator".
	Author     string `json:"author"`
	AuthorName string `json:"author_name,omitempty"`
	// FromMachine is the linked machine from which this machine's operator wrote it.
	FromMachine string `json:"from_machine,omitempty"`
	// Outside: it was written on another machine.
	Outside bool   `json:"outside,omitempty"`
	Body    string `json:"body"`
	// Title is the subject of a message between agents, AlsoTo who else got
	// it. Earlier: it went to an earlier generation of the agent. Cut: it is
	// longer than a post can be, and whole only in the mailbox.
	Title   string            `json:"title,omitempty"`
	AlsoTo  []chatParticipant `json:"also_to,omitempty"`
	Earlier bool              `json:"earlier_generation,omitempty"`
	Cut     bool              `json:"cut,omitempty"`
	// LeftOut is how many characters max_chars= took off the end.
	LeftOut int `json:"left_out,omitempty"`
	// Source is set for an automatic notice: the part of tclaude it is from.
	Source    string `json:"source,omitempty"`
	CreatedAt string `json:"created_at"`
	EditedAt  string `json:"edited_at,omitempty"`
	DeletedAt string `json:"deleted_at,omitempty"`
	Version   int64  `json:"version"`
	// Waking is what chose whom it woke: "silent", "only" or "", mostly by the word in Body.
	Waking string `json:"waking,omitempty"`
	// InReplyTo is the post of its thread that it answers.
	InReplyTo *chatInReplyToJSON `json:"in_reply_to,omitempty"`
	// Mentions are the participants it names, as they were called then, with
	// the id "channel" for everybody.
	Mentions []chatParticipant                       `json:"mentions,omitempty"`
	Files    []*core.DashboardHumanMessageAttachment `json:"files,omitempty"`
	// FileLinks are for the operator: the files on this machine that Body names and that the
	// author can read (docs/chat-reference.md).
	FileLinks []core.DashboardFileLink `json:"file_links,omitempty"`
	// Channels are those it names with "#" that the reader can read.
	Channels []agentwire.ChatLink `json:"channels,omitempty"`
	// Choices are on a question that gives options, Pick on an answer that picks.
	Choices *chatChoicesJSON `json:"choices,omitempty"`
	Pick    *chatPickJSON    `json:"pick,omitempty"`
	// Asked is on a question, with options or without.
	Asked *chatAskedJSON `json:"question,omitempty"`
	// WillExplain is on the answer that dismissed a question: whoever asked is to wait for what its
	// author writes next in the thread.
	WillExplain bool `json:"will_explain,omitempty"`
	// Reactions are in the order in which each emoji came first.
	Reactions []chatReactionJSON `json:"reactions,omitempty"`
	// TaskFor is the agent that was started with this post as its task.
	TaskFor *chatStartJSON `json:"task_for,omitempty"`
	// State is the thread's that starts at this post, when it has one.
	State *chatThreadJSON `json:"state,omitempty"`
	// Retry is on the entry of a failed start, for the operator, while it is the thread's newest.
	Retry *chatRetryJSON `json:"retry,omitempty"`
	// Copied is on a copy, and Continued on a post that new threads started with (chat_copies.go).
	Copied    *chatCopiedJSON     `json:"copied,omitempty"`
	Continued []chatContinuedJSON `json:"continued,omitempty"`
	// Folded is on an answer that is folded for everybody in its thread (chat_folds.go).
	Folded *chatFoldedJSON `json:"folded,omitempty"`
	// Found is the answer that fits a channel's filter, when the post itself does not.
	Found *chatFoundJSON `json:"found,omitempty"`
}

// chatStartJSON says for whom a post is a task, and in a thread's state for whom its newest is.
type chatStartJSON struct {
	chatParticipant
	// State is "starting", "running" or "failed", and Why the reason of the last.
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
}

// chatRetryJSON is what a start that failed was asked with, for another try.
type chatRetryJSON struct {
	Name    string `json:"name"`
	Profile string `json:"profile"`
}

func chatStartView(s *db.ChatStart) *chatStartJSON {
	if s == nil {
		return nil
	}
	who := chatParticipant{ID: s.Agent, Name: core.ChatParticipantName(s.Agent)}
	if who.Name == s.Agent && s.Name != "" {
		who.Name = s.Name
	}
	return &chatStartJSON{chatParticipant: who, State: s.State, Why: s.Why}
}

func chatMentionViews(mentions []db.ChatMention) []chatParticipant {
	out := []chatParticipant{}
	for _, m := range mentions {
		one := chatParticipant{ID: m.Participant, Name: m.Name}
		operator := one.ID == db.ChatOperator || one.ID == db.ChatImportedOperator
		if e, ok := db.ParseChatElsewhere(one.ID); ok {
			one.Name = agentwire.ElsewhereName(e, m.Name)
		} else if one.Name == "" || operator {
			one.Name = core.ChatParticipantName(one.ID)
		}
		if operator && m.Name != one.Name && m.Name != one.ID {
			one.Written = m.Name
		}
		out = append(out, one)
	}
	return out
}

// chatAuthorFor is chatShownAuthor for the reader, and the machine from which the operator wrote the
// post. What a machine is called here is nothing for another one.
func chatAuthorFor(by chatseam.Caller, p *db.ChatPost) (name, machine string) {
	if !by.Here() {
		p = core.ChatMadeBy(p) // chatCopyText says whose words they are
	}
	if !by.Here() && p.Author == db.ChatOperator {
		return core.OperatorCalled(), ""
	}
	return core.ChatShownAuthor(p), core.ChatOperatorMachine(p)
}

// chatForElsewhere leaves out what is of use on this machine only: where a file is served, and why
// an agent did not start.
func chatForElsewhere(view *chatPostJSON) {
	if view.Source == db.ChatSourceStart && view.DeletedAt == "" {
		// The entry of a failed start begins with the agent's name.
		name, _, _ := strings.Cut(view.Body, chatStartFailedWords)
		view.Body = name + chatStartFailedWords
	}
	for _, f := range view.Files {
		f.URL = ""
	}
	if view.TaskFor != nil {
		view.TaskFor.Why = ""
	}
	if view.State != nil {
		view.State.forElsewhere()
	}
}

func (t *chatThreadJSON) forElsewhere() {
	t.Untold = "" // of a third machine it is none of theirs
	if t.Start != nil {
		t.Start.Why = ""
	}
}

func chatPostViews(by chatseam.Caller, posts []*db.ChatPost) ([]chatPostJSON, error) {
	threads, err := db.ChatThreadsOf(posts)
	if err != nil {
		return nil, err
	}
	mentions, err := db.ChatMentionsOf(posts)
	if err != nil {
		return nil, err
	}
	files, err := db.ChatFilesOf(posts)
	if err != nil {
		return nil, err
	}
	links, err := chatLinkViews(chatReader(by), posts)
	if err != nil {
		return nil, err
	}
	reactions, err := db.ChatReactionsOf(posts)
	if err != nil {
		return nil, err
	}
	tasks, err := chatThreadTaskViews(by, posts)
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, p := range posts {
		if p.RootID == "" {
			roots = append(roots, p.ID)
		}
	}
	prs, err := chatThreadPRViews(by, roots, tasks)
	if err != nil {
		return nil, err
	}
	starts, err := db.ChatStartsOf(posts)
	if err != nil {
		return nil, err
	}
	copied, continued, err := chatCopyViews(by, posts)
	if err != nil {
		return nil, err
	}
	folded, err := chatFoldViews(by, posts, mentions)
	if err != nil {
		return nil, err
	}
	replied, err := db.ChatRepliedOf(posts)
	if err != nil {
		return nil, err
	}
	out := make([]chatPostJSON, 0, len(posts))
	for _, p := range posts {
		view := chatPostJSON{ID: p.ID, ChannelID: p.ChannelID, Seq: p.Seq, Thread: p.RootID, Author: p.Author, AuthorName: p.AuthorName,
			Body: p.Body, Source: p.Source, CreatedAt: core.Rfc3339(p.CreatedAt), EditedAt: core.Rfc3339(p.EditedAt),
			DeletedAt: core.Rfc3339(p.DeletedAt), Version: p.Version, Mentions: chatMentionViews(mentions[p.ID]),
			Files: chatFileViews(files[p.ID]), Channels: links[p.ID], Reactions: chatReactionViews(reactions[p.ID])}
		view.AuthorName, view.FromMachine = chatAuthorFor(by, p)
		view.Copied, view.Continued = copied[p.ID], continued[p.ID]
		if p.Source == db.ChatSourceCopy {
			view.Source = ""
		}
		if !by.Here() {
			// Another machine may not know what a copy is.
			view.Body = chatCopyText(p)
		}
		if p.DeletedAt.IsZero() {
			view.InReplyTo = chatInReplyToView(by, replied, p.InReplyTo)
		}
		view.TaskFor = chatStartView(starts[p.ID])
		view.Outside = by.Here() && core.ChatFromOutside(p)
		view.Title, view.Earlier, view.Cut = p.Title, p.Mail.Earlier, p.Mail.Cut
		for _, id := range p.Mail.AlsoTo {
			view.AlsoTo = append(view.AlsoTo, chatParticipant{ID: id, Name: core.ChatParticipantName(id)})
		}
		if by.Operator() && p.Source == db.ChatSourceStart {
			s, err := db.NewestChatStart(p.RootID)
			if err != nil {
				return nil, err
			}
			if s != nil && s.Agent == p.Author && s.State == db.ChatStartFailed {
				view.Retry = &chatRetryJSON{Name: s.Name, Profile: s.Profile}
			}
		}
		if by.Operator() {
			view.FileLinks = core.FileLinkViews(p.Body, p.FileLinks, "/api/chat-posts/"+p.ID+"/file-links/")
		}
		if view.Choices, view.Asked, err = chatQuestionViews(by, p); err != nil {
			return nil, err
		}
		if !chatStillAsks(view) {
			view.Folded = folded[p.ID]
		}
		view.WillExplain, view.Waking = p.EndsToExplain(), p.Waking
		if p.Pick != nil {
			view.Pick = &chatPickJSON{ChatPick: *p.Pick, Words: p.Pick.Words}
		}
		if t, ok := threads[p.ID]; ok {
			view.State = new(chatThreadView(t))
			view.State.Tasks = tasks[p.ID]
			view.State.PRs, view.State.MorePRs = chatFirstPRs(prs[p.ID])
		}
		if !by.Here() {
			chatForElsewhere(&view)
		}
		out = append(out, view)
	}
	return out, nil
}

// writeChatError answers a failed store call or lookup.
func writeChatError(w http.ResponseWriter, err error) {
	var ref *chatRefError
	var invalid *db.ChatInvalidError
	var limit *db.ChatLimitError
	switch {
	case errors.As(err, &ref) && ref.crossed != nil:
		core.WriteJSON(w, ref.status, map[string]any{"code": ref.code, "error": ref.message, "crossed": ref.crossed})
	case errors.As(err, &ref):
		core.WriteError(w, ref.status, ref.code, ref.message)
	case errors.As(err, &invalid):
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
	case errors.As(err, &limit):
		core.WriteError(w, http.StatusConflict, "channel_limit", err.Error())
	case errors.Is(err, db.ErrChatNoCopies):
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
	case errors.Is(err, db.ErrChatAgentAway):
		core.WriteError(w, http.StatusConflict, "away", err.Error())
	case errors.Is(err, db.ErrChatReadOnly):
		core.WriteError(w, http.StatusConflict, "read_only", err.Error())
	case errors.Is(err, db.ErrChatChangedMeanwhile):
		core.WriteError(w, http.StatusConflict, "changed_meanwhile", err.Error())
	case errors.Is(err, db.ErrChatNotProposed):
		core.WriteError(w, http.StatusConflict, "not_proposed", err.Error())
	case errors.Is(err, db.ErrChatReactionLimit), errors.Is(err, db.ErrChatReactionPeople), errors.Is(err, db.ErrChatReactionEmojis):
		core.WriteError(w, http.StatusConflict, "reaction_limit", err.Error())
	case errors.Is(err, db.ErrChatNameTaken):
		core.WriteError(w, http.StatusConflict, "exists", err.Error())
	case errors.Is(err, db.ErrChatNotAsked):
		core.WriteError(w, http.StatusForbidden, "auth", err.Error())
	case errors.Is(err, db.ErrChatNotYourQuestion), errors.Is(err, db.ErrChatNotToExplain):
		core.WriteError(w, http.StatusForbidden, "auth", err.Error())
	case errors.Is(err, db.ErrChatQuestionPicked), errors.Is(err, db.ErrChatQuestionEnded):
		core.WriteError(w, http.StatusConflict, "answered", err.Error())
	case errors.Is(err, db.ErrChatChoiceClosed):
		core.WriteError(w, http.StatusConflict, "choice_closed", err.Error())
	case errors.Is(err, db.ErrChatPickMeanwhile):
		core.WriteError(w, http.StatusConflict, "picked_meanwhile", err.Error())
	case errors.Is(err, db.ErrChatKeyConflict):
		core.WriteError(w, http.StatusConflict, "key_conflict", err.Error())
	case errors.Is(err, db.ErrChatNotInvited):
		core.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, db.ErrChatChannelNotFound), errors.Is(err, db.ErrChatPostNotFound):
		core.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
	}
}

func readChatBody(w http.ResponseWriter, r *http.Request, into any) bool {
	return decodeChatBody(w, http.MaxBytesReader(w, r.Body, core.ChatBodyMaxBytes), into)
}

func decodeChatBody(w http.ResponseWriter, body io.Reader, into any) bool {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return false
	}
	return true
}

// handleChatChannels lists the channels that the caller can read, all of them
// or those in ?group=. ?archived=1 adds archived ones, and for the
// operator what is kept of deleted groups. ?machines=1 adds those that links open on other
// machines, and in machines_silent which of them don't answer; ?machines=only has nothing else.
func handleChatChannels(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	onlyArchived := r.URL.Query().Get("archived") == "only"
	archived := onlyArchived || r.URL.Query().Get("archived") == "1"
	// What the operator is not in is left out unless they ask for it.
	along := by.Operator() && r.URL.Query().Get("along") == "1"
	asked, err := chatListAskedFor(r)
	if err != nil {
		writeChatError(w, err)
		return
	}
	var groups []*db.AgentGroup
	name := r.URL.Query().Get("group")
	if along && asked.pairsAfter != "" {
		moreChatPairs(w, by, asked)
		return
	}
	if r.URL.Query().Get("machines") == "only" && name == "" {
		answer := map[string]any{}
		if err := addChatChannelsThere(r, by, []chatChannelJSON{}, answer); err != nil {
			writeChatError(w, err)
			return
		}
		core.WriteJSON(w, http.StatusOK, answer)
		return
	}
	if name != "" {
		g, err := db.GetAgentGroupByName(name)
		if err != nil {
			writeChatError(w, err)
			return
		}
		if g != nil {
			groups = append(groups, g)
		}
	} else if groups, err = chatListedGroups(r, by); err != nil {
		writeChatError(w, err)
		return
	}
	admins, err := db.ChatAdmins("")
	if err != nil {
		writeChatError(w, err)
		return
	}
	out, withGroup := []chatChannelJSON{}, map[string]string{}
	for _, g := range groups {
		if g.IsArchived() && !archived {
			continue
		}
		channels, err := chatGroupChannels(g.ID, archived)
		if err != nil {
			writeChatError(w, err)
			return
		}
		linksIn, err := chatLinksInto(by, g)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, c := range channels {
			if ok, err := chatReads(r, by, c); err != nil {
				writeChatError(w, err)
				return
			} else if ok {
				view := chatChannelViewWith(c, by, nil, nil)
				view.Admins = admins[c.ID]
				if !c.Private {
					view.LinksIn = linksIn
				}
				if via, err := chatOnlyByLink(r, by, c); err != nil {
					writeChatError(w, err)
					return
				} else if via != nil {
					view.ByLink = via.Name
				}
				if g.IsArchived() {
					withGroup[c.ID] = core.Rfc3339(g.ArchivedAt)
				}
				out = append(out, view)
			}
		}
	}
	if name != "" && len(out) == 0 && (!by.Operator() || len(groups) == 0) {
		core.WriteError(w, http.StatusNotFound, "not_found", "no group "+name+" with a channel that you can read")
		return
	}
	if name == "" {
		ungrouped, err := db.ListChatUngroupedChannels(archived)
		if err == nil {
			ungrouped, err = chatReadable(r, by, ungrouped)
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, c := range ungrouped {
			view := chatChannelViewWith(c, by, nil, nil)
			view.Admins = admins[c.ID]
			out = append(out, view)
		}
	}
	totals := map[string]any{}
	if name == "" && !onlyArchived {
		// Direct messages: the caller's own, and when the operator reads along
		// also those between agents.
		direct, err := db.ListChatChannelsOf(by.ID, true)
		if along {
			direct, err = db.ListChatDirectChannels()
		}
		if err != nil {
			writeChatError(w, err)
			return
		}
		whose := by.ID
		if along {
			whose = ""
		}
		members, err := db.ListChatDirectMembers(whose)
		if err != nil {
			writeChatError(w, err)
			return
		}
		names := map[string]string{}
		nameOf := func(id string) string {
			if _, ok := names[id]; !ok {
				names[id] = core.ChatParticipantName(id)
			}
			return names[id]
		}
		if by.Operator() {
			if direct, err = asked.direct(direct, members, totals); err != nil {
				writeChatError(w, err)
				return
			}
		}
		for _, c := range direct {
			if ok, err := chatReads(r, by, c); err != nil {
				writeChatError(w, err)
				return
			} else if ok {
				out = append(out, chatChannelViewWith(c, by, members[c.ID], nameOf))
			}
		}
	}
	if archived && by.Operator() && name == "" {
		kept, err := db.ListChatDeletedGroupChannels()
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, c := range kept {
			out = append(out, chatChannelView(c, by))
		}
	}
	if onlyArchived {
		out = slices.DeleteFunc(out, func(c chatChannelJSON) bool { return !c.ReadOnly })
	}
	out = asked.archivedPage(out, withGroup, totals)
	if err := addChatUnread(by, out); err != nil {
		writeChatError(w, err)
		return
	}
	if !along {
		out = slices.DeleteFunc(out, func(c chatChannelJSON) bool { return c.Along != "" })
	}
	if r.URL.Query().Get("unread") == "1" {
		out = slices.DeleteFunc(out, func(c chatChannelJSON) bool { return c.Unread == nil })
	}
	answer := map[string]any{"channels": out}
	if len(totals) > 0 {
		answer["totals"] = totals
	}
	// Other machines are asked only by who asks for them: this list is read often.
	if r.URL.Query().Get("machines") == "1" && name == "" {
		if err := addChatChannelsThere(r, by, out, answer); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if by.Operator() {
		if err := addChatMutes(answer); err != nil {
			writeChatError(w, err)
			return
		}
	}
	core.WriteJSON(w, http.StatusOK, answer)
}

// addChatChannelsThere puts the channels on other machines behind those that are given.
func addChatChannelsThere(r *http.Request, by chatseam.Caller, channels []chatChannelJSON, answer map[string]any) error {
	there, silent, err := chatChannelsThere(r, by)
	if err != nil {
		return err
	}
	if by.Operator() {
		mutes, err := readChatMutesThere()
		if err != nil {
			return err
		}
		mutes.show(there)
		for _, one := range silent {
			mutes.show(one.Channels)
		}
	}
	answer["channels"] = append(channels, there...)
	if len(silent) > 0 {
		answer["machines_silent"] = silent
	}
	return nil
}

func handleChatChannelCreate(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		Group string `json:"group"`
		Name  string `json:"name"`
		Descr string `json:"description"`
		// Private: only those who are invited can read it.
		Private bool `json:"private"`
		// NoGroup makes it in no group, private.
		NoGroup bool `json:"no_group"`
		chatFirstMembers
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if body.NoGroup {
		if body.Group != "" {
			core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a channel is in a group or in none, not both")
			return
		}
		if !by.Operator() {
			if _, ok := need.Rights.Require(w, r, core.PermChatChannelsCreateUngrouped, chatseam.About{Making: true}); !ok {
				return
			}
		}
		chatMakeChannel(w, r, by, nil, db.NewChatChannel{Ungrouped: true, Name: body.Name, Descr: body.Descr, CreatedBy: by.ID}, body.chatFirstMembers)
		return
	}
	var g *db.AgentGroup
	if body.Group == "" {
		groups, err := chatOwnGroups(by)
		if err != nil {
			writeChatError(w, err)
			return
		}
		for _, own := range groups {
			if own.IsArchived() {
				continue
			}
			if g != nil {
				core.WriteError(w, http.StatusBadRequest, "ambiguous", "in which group? Name it with --group, or as ch:group/name")
				return
			}
			g = own
		}
	} else {
		var err error
		if g, err = db.GetAgentGroupByName(body.Group); err != nil {
			writeChatError(w, err)
			return
		}
	}
	if g == nil {
		core.WriteError(w, http.StatusNotFound, "not_found", "no such group")
		return
	}
	need.Audit.Group(r, g.Name)
	if !by.Operator() {
		// Count 1 asks for the right; how many are allowed is asked with the channel.
		if _, ok := need.Rights.RequireGroup(w, r, core.PermChatChannelsCreate, g, chatseam.About{Making: true}); !ok {
			return
		}
	}
	if !need.Rights.GroupActive(w, g) {
		return
	}
	in := by.Operator()
	if !in {
		var err error
		if in, err = chatInGroup(by, g.ID); err != nil {
			writeChatError(w, err)
			return
		}
	}
	chatMakeChannel(w, r, by, g, db.NewChatChannel{GroupID: g.ID, Name: body.Name, Descr: body.Descr, Private: body.Private, CreatedBy: by.ID, Guest: !in}, body.chatFirstMembers)
}

// chatMakeChannel makes a channel that the caller may make, in the group g or with nil in
// none, and answers with it.
func chatMakeChannel(w http.ResponseWriter, r *http.Request, by chatseam.Caller, g *db.AgentGroup, in db.NewChatChannel, first chatFirstMembers) {
	cfg, _ := config.Load()
	slug := core.PermChatChannelsCreateUngrouped
	if g != nil {
		slug = core.PermChatChannelsCreate
	}
	ownLimit, held, err := need.Rights.OwnLimit(r, by, g, cfg)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if !held {
		ownLimit = nil // past the gate, so a human allowed this one call
	}
	in.Limit, in.OwnLimit = cfg.ChatMaxChannels(), ownLimit
	c, err := db.CreateChatChannel(in)
	if own := (*db.ChatOwnLimitError)(nil); errors.As(err, &own) {
		writeChatOwnLimit(w, r, by, slug, own)
		return
	} else if err != nil {
		writeChatError(w, err)
		return
	}
	need.Audit.Label(r, chatAddress(c))
	var out struct {
		chatChannelJSON
		chatFirstResult
	}
	if first.any() {
		out.chatFirstResult = chatAddFirst(by, c, first)
		need.Audit.Detail(r, fmt.Sprintf("%d agents added, %d not", len(out.Added), len(out.NotAdded)))
		if now, err := db.GetChatChannel(c.ID); err == nil {
			c = now
		}
	}
	out.chatChannelJSON = chatChannelView(c, by)
	core.WriteJSON(w, http.StatusOK, out)
}

// handleChatChannelEdit renames, describes, archives or unarchives a channel.
func handleChatChannelEdit(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	var body struct {
		Channel  string  `json:"channel"`
		Name     *string `json:"name"`
		Descr    *string `json:"description"`
		Archived *bool   `json:"archived"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	edits := body.Name != nil || body.Descr != nil
	if edits == (body.Archived != nil) {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "send a name or a description, or archived")
		return
	}
	c, err := resolveChatChannel(r, by, body.Channel, body.Archived != nil && !*body.Archived)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if c.Kind == db.ChatDirect {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a direct message has no name and is not archived")
		return
	}
	need.Audit.Group(r, c.GroupName)
	need.Audit.Label(r, chatAddress(c))
	if !requireChatManage(w, r, by, c) {
		return
	}
	was := c
	if edits {
		c, err = db.EditChatChannel(c.ID, body.Name, body.Descr)
	} else {
		cfg, _ := config.Load()
		// Opened again by whom it counts for. When another admin does it, it counts for the
		// maker all the same, but is not refused for that.
		var ownLimit *int
		if !*body.Archived && c.CreatedBy == by.ID && (c.GroupID != 0 || c.Ungrouped) {
			var g *db.AgentGroup
			var groupErr error
			if !c.Ungrouped {
				g, groupErr = db.GetAgentGroupByID(c.GroupID)
			}
			if groupErr == nil && (g != nil || c.Ungrouped) {
				ownLimit, _, groupErr = need.Rights.OwnLimit(r, by, g, cfg)
			}
			if groupErr != nil {
				writeChatError(w, groupErr)
				return
			}
		}
		c, err = db.SetChatChannelArchived(c.ID, *body.Archived, cfg.ChatMaxChannels(), ownLimit)
	}
	if own := (*db.ChatOwnLimitError)(nil); errors.As(err, &own) {
		slug := core.PermChatChannelsCreate
		if was.Ungrouped {
			slug = core.PermChatChannelsCreateUngrouped
		}
		writeChatOwnLimit(w, r, by, slug, own)
		return
	} else if err != nil {
		writeChatError(w, err)
		return
	}
	core.WriteJSON(w, http.StatusOK, chatChannelView(c, by))
}

// handleChatHistory serves a page of a channel's posts, the oldest first.
func handleChatHistory(w http.ResponseWriter, r *http.Request, by chatseam.Caller) {
	if there, err := chatIsThere(by, r.URL.Query().Get("channel")); err != nil {
		writeChatError(w, err)
		return
	} else if there != nil {
		chatPageThere(w, r, by, there, "history", "channel")
		return
	}
	c, err := resolveChatChannel(r, by, r.URL.Query().Get("channel"), false)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if q := r.URL.Query(); q.Has("unread") && chatFiltering(q) {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "unread is all that is new, and goes with no filter")
		return
	}
	if r.URL.Query().Has("unread") {
		chatUnreadAnswer(w, r, by, c)
		return
	}
	chatPageAnswer(w, r, by, c, "", "posts", map[string]any{})
}
