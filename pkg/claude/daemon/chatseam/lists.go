package chatseam

import (
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"reflect"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The two lists. Each entry is the function of the other side itself, or says at its side why it is
// not. pkg/claude/daemon fills them, and serve refuses to start while one is missing: an entry that
// nobody handed in never answers, so that no check can be passed by its absence.

// Agentd is what the chat has from agentd.
type Agentd struct {
	Who      Who
	Rights   Rights
	Mail     Mail
	Boards   Boards
	Files    Files
	PRs      PRs
	Machines Machines
	Audit    Audit
}

// Who says whose a request is, and makes requests in somebody's name.
type Who struct {
	CallerOf   func(r *http.Request) (Caller, error)
	IsOperator func(r *http.Request) bool
	// AgentConv is the conversation of the confirmed agent that asks, "" for everybody else.
	AgentConv func(r *http.Request) string
	// Process is what the calling process was taken for, for the log.
	Process func(r *http.Request) string
	// FromPeerNode and FromPeerGrant report whether the request came over a linked machine.
	FromPeerNode  func(r *http.Request) bool
	FromPeerGrant func(r *http.Request) bool

	// AskAs is a request of the agent with this conversation, only for asking what it may do. With
	// "" it is nobody's. Never hand it to a route's handler.
	AskAs func(conv string) *http.Request
	// StartAs is a request of the caller's own, with the operator's authority when it is the
	// operator: for asking what they may do, and for the first post and the board task of the thread of an agent
	// that they start. Never hand it to a route's handler. It isn't AskAs, and can't stand in for it.
	StartAs func(by Caller) *http.Request

	// OperatorsName reports whether a word means the operator.
	OperatorsName func(word string) bool
	// DashboardLogin answers a refusal itself.
	DashboardLogin func(w http.ResponseWriter, r *http.Request) bool
	// LoginOver reports whether the login of a remote dashboard has ended.
	LoginOver func(r *http.Request) bool
}

// Audit notes something for the audit's row of the request. The record itself is agentd's.
type Audit struct {
	// Label is what was acted on, and Group the group it was in.
	Label func(r *http.Request, label string)
	Group func(r *http.Request, group string)
	// Detail is short and never holds what somebody wrote.
	Detail func(r *http.Request, detail string)
}

// About is what an action is about, as far as the chat's rights go.
type About struct {
	// Channel is the channel acted in, nil for none.
	Channel *db.ChatChannel
	// Making says that the action makes one more channel.
	Making bool
}

// In is an action in the channel.
func In(c *db.ChatChannel) About { return About{Channel: c} }

// Rights are agentd's checks. Require… and GroupActive answer a refusal themselves.
type Rights struct {
	Require      func(w http.ResponseWriter, r *http.Request, slug string, about About) (string, bool)
	RequireGroup func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup, about About) (string, bool)
	RequireHuman func(w http.ResponseWriter, r *http.Request, action string) bool
	// RequireOver is for an action on another agent.
	RequireOver func(w http.ResponseWriter, r *http.Request, slug, targetConv string) (string, bool)
	GroupActive func(w http.ResponseWriter, g *db.AgentGroup) bool
	// Allows asks nobody.
	Allows func(r *http.Request, conv, slug string, about About) bool
	// Denied reports whether an explicit deny is in force.
	Denied func(r *http.Request, by Caller, slug string, about About) bool
	// GrantNames reports whether a grant's channel= names the channel.
	GrantNames func(r *http.Request, by Caller, slug string, c *db.ChatChannel) bool
	// OwnLimit is how many channels the caller may make.
	OwnLimit func(r *http.Request, by Caller, g *db.AgentGroup, cfg *config.Config) (limit *int, held bool, err error)
	// Verdict is what the grants and denies say of the slug, whatever their scope; Unscoped is
	// that for an action that nothing is known of. Only core.PermAllow is a yes.
	Verdict  func(r *http.Request, conv, slug string) core.PermResolution
	Unscoped func(r *http.Request, conv, slug string) core.PermResolution
	// Forget drops the permission that an earlier check noted for the audit.
	Forget func(r *http.Request)
}

// Mail is how somebody is told something.
type Mail struct {
	// Route is the rule of who may write to whom. It answers a refusal itself.
	Route       func(w http.ResponseWriter, r *http.Request, fromID, targetID string) (groupID int64, viaName string, ok bool)
	IsRecipient func(conv string, m *db.AgentMessage) bool
	Queue       func(m *db.AgentMessage) (id int64, pending int, err error)
	QueueFiles  func(m *db.AgentMessage, attachments []db.AgentMessageAttachment) (id int64, pending int, err error)
	// Deliver and Nudge look at what waits for a conversation, or an agent.
	Deliver func(conv string)
	Nudge   func(agentID string)
	// Still waits a moment until no notice is on its way to the conversation, and keeps it so.
	Still func(conv string) (unlock func(), ok bool)
	// NoticeWaits and WakeLater are the gap between two notices to one agent.
	NoticeWaits func(conv string, sess *db.SessionRow, now time.Time) (any, taken bool)
	WakeLater   func(conv, label string, d time.Duration, urgent bool)
	// RunsTclaude reports whether the agent can run tclaude, and so read the chat.
	RunsTclaude func(conv string) harness.Runs
	// TellOperator shows the operator a notification.
	TellOperator func(fromConv, fromTitle, group, subject, body string)
	// DashboardURL is where the dashboard is, "" before it runs.
	DashboardURL func() string
}

// AgentNow is how an agent is doing.
type AgentNow struct {
	Status        string
	SubagentCount int
}

// Boards are the task boards and the agents.
type Boards struct {
	Reads       func(r *http.Request, conv string, g *db.AgentGroup) bool
	MachineSees func(peer string, groupID int64) bool
	Tasks       func(r *http.Request, group string, tasks []*db.GroupTask) ([]core.TaskboardTaskView, error)
	ReadsFleet  func(r *http.Request, conv string) bool
	PeerGroups  func(r *http.Request, conv string, human bool) ([]*db.AgentGroup, error)
	// Now takes one look at all agents. It answers a refusal itself.
	Now func(w http.ResponseWriter, r *http.Request) (of func(conv string) AgentNow, ok bool)
}

// Files are the files that go with a post, and the links to files in its text.
type Files struct {
	Receive     func(reader *multipart.Reader, incoming string) ([]*db.HumanMessageAttachment, error)
	StoreInline func(dir string, atts []proto.AttachmentPayload) ([]db.AgentMessageAttachment, string, error)
	View        func(messageID int64, a *db.HumanMessageAttachment) *core.DashboardHumanMessageAttachment
	// CheckRoom refuses files past the limits; Mine is the sender's share of what is stored.
	CheckRoom func(sent []db.SentFile, paths []string, announced int64, files int) error
	Mine      func(sent []db.SentFile, add []string) (used, more int64)

	// The operator's uploads, which only agentd knows as such.
	Consume      func(token string) ([]db.AgentMessageAttachment, string, error)
	Staged       func(path string) (os.FileInfo, bool)
	OpenStaged   func(base, path string) (*os.File, error)
	RemoveStaged func(dir string) error
	SortStaged   func(dir string, entries []os.DirEntry)

	OfferLinks func(key, sender, body string, store func([]db.HumanFileLink) error, show func()) *core.FileLinkOffer
	LinksHere  func(w http.ResponseWriter, r *http.Request) bool
	ServeLink  func(w http.ResponseWriter, r *http.Request, link db.HumanFileLink)
}

// PRs is what agentd knows of pull requests.
type PRs struct {
	Key     func(url string) string
	Same    func(a, b string) bool
	Number  func(url string) int
	OnForge func(url string) bool
	Valid   func(url string, strict bool) error
	Proxied func() (bool, error)
	// MayLink and Policy are the checks before an agent's or the operator's link is taken.
	MayLink func(ctx context.Context, conv, dir, url string) (string, error)
	Policy  func(url string) error

	// Known has the states by key, and the titles.
	Known    func(urls []string) (state, title map[string]string)
	Checks   func(urls []string) map[string]*core.PrChecksSummary
	Reviews  func(urls []string) map[string]*core.PrReviewSummary
	CacheKey func(url string) string
	Fresh    func(url string, now time.Time) bool
	Refresh  func(agentID, url string)
}

// Machines are the linked machines.
type Machines struct {
	// Kick, Take and Ack do nothing, or say yes, while federation is off, as there is nobody to count.
	Kick     func()
	Take     func(peer string, n int) bool
	Queue    func(o core.FedOutgoing) (*db.FederationOutboxRow, error)
	Announce func()
	OwnID    func() (string, error)
	// Ask sends one request to a linked machine, As in an agent's name, and Admit counts it.
	Ask   func(ctx context.Context, peer *db.FederationPeer, req core.FedPeerViewRequest) (core.FedPeerViewReply, error)
	As    func(ctx context.Context, a *proto.PeerViewAgent) context.Context
	Admit func(agentID string) (done func(), refused string, audit bool)

	// What the machine's own grants say.
	SeesGroup      func(peer string, groupID int64) bool
	HoldsUnscoped  func(peer, slug string) bool
	HoldsSomewhere func(peer, slug string) bool
	// HumanChat is whether the machine's operator holds the right in the channel.
	HumanChat func(peer, slug string, c *db.ChatChannel) bool

	// Carries reports whether a link carries the chat for whoever has asked for the rest themselves.
	Carries func(l *db.FederationGroupLink) bool
	// LinkTo is the link by which somebody here uses the channels of a group there, nil for none.
	LinkTo   func(r *http.Request, conv, slug, peer, remoteGroupID string) (*db.FederationGroupLink, error)
	MailLink func(r *http.Request, conv, peer, remoteID string) *db.FederationGroupLink
	Opened   func(links []db.FederationGroupLink) (subject, body string, opens []string, err error)
}

// Chat is what agentd has from the chat.
type Chat struct {
	Routes  Routes
	Reads   Reads
	Posts   Posts
	Notices Notices
	Starts  Starts
	Groups  Groups
	Upkeep  Upkeep
	// Missing names what the chat did not get of its own list.
	Missing func() []string
	// Snapshot is the chat's part of the dashboard's snapshot, nil while the chat is off.
	Snapshot func(cfg *config.Config) any
}

// PeerRoute is a route for somebody on a linked machine, in a group that a link opens to them.
type PeerRoute = func(w http.ResponseWriter, r *http.Request, by Caller, g *db.AgentGroup)

// PeerAudit is what a handler says for the audit of a view.
type PeerAudit struct{ Group, Detail string }

// PeerHumanRoute is a route for the operator of a linked machine, in the name of this one's.
type PeerHumanRoute struct {
	// Holds is the right that the machine needs, Write whether it changes something, and Summary
	// whether an answer that has not changed is not sent again.
	Holds          string
	Write, Summary bool
	Serve          func(w http.ResponseWriter, r *http.Request, peer *db.FederationPeer, audit *PeerAudit, by Caller)
}

// Routes are the chat's own. agentd registers them behind its gates.
type Routes struct {
	Register func(mux *http.ServeMux)
	// wrap is agentd's, for each route of the dashboard.
	RegisterDashboard func(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc)
	Live              func(w http.ResponseWriter, r *http.Request)
	FileLink          func(w http.ResponseWriter, r *http.Request)
	GroupCounts       func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup)
	PeerHumanSwitch   func(w http.ResponseWriter, r *http.Request)
	// Error answers an error of the chat.
	Error func(w http.ResponseWriter, err error)

	// Peer and PeerHuman are by pattern. PeerAdmits and PeerHumanAdmits count what a machine asks for, and
	// answer a refusal themselves; PeerGroup is the group that a link opens to the caller, nil for none.
	Peer            func() map[string]PeerRoute
	PeerAdmits      func(w http.ResponseWriter, r *http.Request, machine string) bool
	PeerGroup       func(by Caller, identity string) (*db.AgentGroup, error)
	PeerHuman       func() map[string]PeerHumanRoute
	PeerHumanOpen   func(peer string) bool
	PeerHumanAdmits func(w http.ResponseWriter, r *http.Request, peer string) bool
}

// Reads is what agentd reads in the chat.
type Reads struct {
	May         func(r *http.Request, by Caller, c *db.ChatChannel) (bool, error)
	Refuse      func(w http.ResponseWriter, r *http.Request, by Caller, slug string)
	ShownTo     func(r *http.Request, by Caller) (func(conv string) bool, error)
	Address     func(c *db.ChatChannel) string
	ReadableIDs func(id string) ([]string, error)
	Operators   func() []string
	OverPRs     func(r *http.Request, by Caller) []string
	PRHint      func(r *http.Request, conv, url string) string
	// StampTasks puts the threads on tasks, and TaskThread is the one that a new task names.
	StampTasks func(r *http.Request, views []core.TaskboardTaskView)
	TaskThread func(w http.ResponseWriter, r *http.Request, thread string) (by Caller, post *db.ChatPost, ok bool)
	// GroupsThere are the identities of the groups on that machine where the caller holds slug.
	GroupsThere func(r *http.Request, by Caller, slug string, only *db.FederationPeer) ([]string, error)
	Places      func(by Caller, g *db.AgentGroup) *core.ChatPlacesJSON
}

// PostFiles are the files that come with a post or a message.
type PostFiles interface {
	// Multipart reports whether they came with the request, rather than in its JSON.
	Multipart() bool
	Any() bool
	// SetInline and SetCopies say what the message has: files in its JSON, and how many recipients.
	SetInline(files []proto.AttachmentPayload)
	SetCopies(n int)
	Store(w http.ResponseWriter, by Caller) bool
	Stored() []db.ChatFile
	Finish()
}

// Answer is an answer by mail to a message that the chat sent.
type Answer struct {
	Body, Title string
	// Crossed, Seen and Later are as in a post's request.
	Crossed string
	Seen    int64
	Later   bool
	// All tells everybody in the thread, not only whose post it answers.
	All   bool
	Files PostFiles
}

// Posts is what agentd writes in the chat.
type Posts struct {
	NoFiles    func() PostFiles
	ReadFiles  func(w http.ResponseWriter, r *http.Request, name string, decode func(first io.Reader) bool) (PostFiles, bool)
	CheckRoom  func(by Caller, paths []string, announced int64, files int) error
	OfferLinks func(sender string, posts ...*db.ChatPost) *core.FileLinkOffer
	// Answer and AnswerThere take an answer, to a post here or on a linked machine.
	Answer      func(w http.ResponseWriter, r *http.Request, conv string, messageID int64, a Answer) bool
	AnswerThere func(w http.ResponseWriter, r *http.Request, conv string, m *db.AgentMessage, a Answer) bool
	// Replace gives the message and the post that it is another text. An error is one that says
	// that it can't be changed any more; any other it answers itself, and is not done.
	Replace func(w http.ResponseWriter, r *http.Request, conv string, m *db.AgentMessage, post *db.ChatPost, body string) (done bool, err error)
}

// Wake is a message that tells of posts here.
type Wake interface {
	Posts() []db.ChatWokenBy
	Why() string
	Closed() bool
	// Seen is up to which number whoever reads the message has read the thread then, 0 when
	// that can't be said.
	Seen() int64
	Nudge(messageID int64) (text string, whole bool)
}

// ThereNotice is a message that tells of a post on a linked machine.
type ThereNotice interface {
	Row() db.ChatNoticeThere
	// ThreadThere is the thread with its machine, and FromName the author marked as from outside.
	ThreadThere() string
	Address() string
	AuthorName() string
	FromName() string
	Ended() bool
	// Seen is as in Wake.
	Seen() int64
	Nudge(messageID int64) (text string, whole bool)
}

// Notices are the messages that tell an agent of posts. Of and OfThere give nil for another message.
type Notices struct {
	Of         func(m *db.AgentMessage) (Wake, error)
	Fill       func(m *db.AgentMessage)
	OfThere    func(m *db.AgentMessage) ThereNotice
	FillThere  func(m *db.AgentMessage, text *core.ChatThereText) ThereNotice
	ReadThere  func(m *db.AgentMessage) (text *core.ChatThereText, gone, off bool)
	CanAnswer  func(m *db.AgentMessage, there ThereNotice) bool
	ToldWhole  func(m *db.AgentMessage)
	MayGoTo    func(agentID, conv string) bool
	WithoutOld func(agentID string, msgs []*db.AgentMessage, mayGive func() bool) []*db.AgentMessage
	Reactions  func(agentID string) (line string, told func())
	WithNews   func(conv, notice string) (text string, told func())
}

// Spawn is the request for an agent whose task may become a thread.
type Spawn struct {
	Group *db.AgentGroup
	Body  *agentwire.SpawnRequest
	// Harness is nil when it is not known.
	Harness     *harness.Harness
	Task        string
	SpawnerConv string
	Attachments []string
	Identity    core.LaunchIdentity
	// Runs is whether the agent can run tclaude.
	Runs func() harness.Runs
	// External says that tclaude starts it for something outside, Queued that somebody's request put
	// it in the queue, and Replay that it comes from there.
	External, Queued, Replay bool
	// Elsewhere is the operator of a fully trusted machine who starts it, nobody for all others.
	Elsewhere Caller
	// Asked is the stored request of a linked machine that it is started for, nil for none.
	Asked *StartAsked
}

// StartAsked is the stored request that an agent is started for.
type StartAsked struct {
	Request int64
	By      Caller
	// Text is the brief, "" once it stands in the thread.
	Text string
	// Profile is the one that was asked for: what is chosen here is not told.
	Profile string
	// Groups are those in which the asker's machine lets them post, nil when they are its operator
	// in a view of this machine.
	Groups []string
	// Earlier is the thread of a launch that failed, which has the brief.
	Earlier *proto.SpawnChatResult
}

// Agent is what a thread changes in the launch of its agent.
type Agent struct {
	ID, Name, Message string
	Attachments       []string
}

// Thread is the thread of one spawn. Copies of a spawn's params share it.
type Thread interface {
	// Begin writes the thread as the start begins.
	Begin(g *db.AgentGroup, a *Agent)
	Settle(agentID string, outcome *core.SpawnOutcome, failure *core.SpawnFailure)
	DeferredDone(agentID string, failure *core.SpawnFailure)
	View() *agentwire.SpawnChat
}

// Starts are agents whose task is a thread.
type Starts struct {
	// Resolve finds and checks where the thread goes, nil for none. Say has it in words.
	Resolve func(w http.ResponseWriter, r *http.Request, s Spawn) (Thread, *core.SpawnFailure)
	Say     func(r *http.Request, s Spawn) (string, error)
	PlaceOf func(r *http.Request, by Caller, g *db.AgentGroup, in *agentwire.SpawnRequest, free bool) (core.ChatStartPlace, error)
	// MayThere is for somebody on a linked machine.
	MayThere func(r *http.Request, by Caller, at core.ChatStartPlace, asked *StartAsked) (bool, error)
	Settle   func()
}

// Groups are the chat of a group, in its settings, its export and its deletion.
type Groups struct {
	RequireDelete func(w http.ResponseWriter, r *http.Request) bool
	Export        func(r *http.Request, g *db.AgentGroup) (*groupexport.Chat, string, error)
	// Import settles what of an export's chat comes along; without says that none may.
	Import       func(exp *groupexport.Export, without, fromPeer bool) (warnings []string, err error)
	StartChannel func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, ref string) (stored string, ok bool)
	StartShown   func(r *http.Request, g *db.AgentGroup) string
}

// Upkeep is what the daemon does for the chat by itself.
type Upkeep struct {
	// Decide settles whether the chat is on, where the config does not say. It comes before the rest.
	Decide         func()
	TidyFiles      func()
	TellOfLinks    func()
	RunLinksNotice func(stop <-chan struct{})
	SettleUntold   func(now time.Time)
	PassProposals  func(now time.Time)
	Push           func(now time.Time)
	SendNotices    func(now time.Time)
	NoticeCurrent  func(row db.FederationOutboxRow) (bool, error)
	// AcceptNotice takes a notice from a linked machine; allow counts it, and answer sends the reply.
	AcceptNotice func(peer *db.FederationPeer, env *proto.Envelope, allow func(peer string) bool, answer func(proto.AckPayload))
}

// Missing names the entries of a list that nobody handed in, as Rights.Require.
func Missing(list any) (out []string) { return missing(reflect.ValueOf(list), "") }

func missing(v reflect.Value, at string) (out []string) {
	for i := range v.NumField() {
		name := at + v.Type().Field(i).Name
		switch f := v.Field(i); f.Kind() {
		case reflect.Struct:
			out = append(out, missing(f, name+".")...)
		case reflect.Func:
			if f.IsNil() {
				out = append(out, name)
			}
		}
	}
	return out
}
