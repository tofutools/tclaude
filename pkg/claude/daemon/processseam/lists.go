package processseam

import (
	"context"
	"net/http"
	"net/url"
	"reflect"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/paf"
	"github.com/tofutools/tclaude/pkg/pwf"
)

// The two lists. Each entry is the function of the other side itself, or says at its side why it is
// not. pkg/claude/daemon fills them, and serve refuses to start while one is missing: an entry that
// nobody handed in never answers, so that no check can be passed by its absence.

// Agentd is what the processes have from agentd.
type Agentd struct {
	Who     Who
	Rights  Rights
	Workers Workers
	Mail    Mail
	Board   Board
	Audit   Audit

	// GroupPages are the drawing boards and pages of all groups. It asks nobody: only for the operator.
	GroupPages func() (map[int64][]core.ProcessGroupDrawingBoard, map[int64][]core.ProcessGroupPage)
	// Bundle collects an agent for a file. It asks nobody: check PermAgentBundleExport first.
	Bundle func(conv string, withHistory bool) (*agentbundle.Bundle, error)
}

// Who says whose a request is.
type Who struct {
	Of func(r *http.Request) Caller
	// AgentConv is the conversation of the confirmed agent that asks, "" for everybody else.
	AgentConv func(r *http.Request) string
	// Authed is the caller of a request, and answers one that is neither agent nor operator.
	Authed func(w http.ResponseWriter, r *http.Request) (conv string, operator, ok bool)
	// ForMachine reports whether the request is an action of a linked machine on an agent here,
	// whose standing on a run must not count for the machine.
	ForMachine func(r *http.Request) bool
	// GrantedGroup is the group that a linked machine's grant is for, 0 for none; granted says that
	// the request came by such a grant.
	GrantedGroup func(r *http.Request) (group int64, granted bool)
	// AsksOperator reports whether the caller wants the operator asked when a right is missing.
	AsksOperator func(r *http.Request) bool
	// DashboardLogin answers a refusal itself.
	DashboardLogin func(w http.ResponseWriter, r *http.Request) bool
	// ChangeBy is by whose authority the request changes something, for the end of trust in a machine.
	ChangeBy func(r *http.Request) db.ChangeBy
}

// About is what an action is about, as far as the rights on processes go.
type About struct {
	Group, Template string
	// Agent is the stable id of the agent that is acted on.
	Agent string
}

// Rights are agentd's checks. Require…, RefuseLocked and MayAmend answer a refusal themselves, and
// ask the operator when the caller wants that.
type Rights struct {
	Require      func(w http.ResponseWriter, r *http.Request, slug string, about About) (caller string, ok bool)
	RequireGroup func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup, about About) (caller string, ok bool)
	// RequireOver is for an action on another agent.
	RequireOver func(w http.ResponseWriter, r *http.Request, slug, targetConv string, about About) (caller string, ok bool)
	// RequireAgent lets confirmed agents through only.
	RequireAgent    func(w http.ResponseWriter, r *http.Request) (conv string, ok bool)
	RequireNotify   func(w http.ResponseWriter, r *http.Request) (caller string, ok bool)
	RequireBoard    func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, write bool) bool
	RequireRunRead  func(w http.ResponseWriter, r *http.Request, runID string) (caller string, ok bool)
	RequireTemplate func(w http.ResponseWriter, r *http.Request, id string, write bool) (caller string, ok bool)
	// RequireGroupRuns is for reading the runs of one group.
	RequireGroupRuns func(w http.ResponseWriter, r *http.Request, group string) (caller string, ok bool)
	// RefuseLocked refuses an agent what the operator has locked; true says that it did.
	RefuseLocked func(w http.ResponseWriter, r *http.Request, kind, id, what string) bool

	// Allows asks nobody. An error is a no.
	Allows func(r *http.Request, conv, slug string) bool
	// Holds is Allows without a request: what grants and denies say of the agent now.
	Holds func(conv, slug string) bool
	// Stands is Holds without what was granted for a while only.
	Stands func(conv, slug string) bool
	// PassedBy is the right by which the last Require… let the request through.
	PassedBy func(r *http.Request) string
	// Listed says which templates an agent without the global right to read may list. limited is
	// false when that isn't the question, and reads is nil when there are none.
	Listed func(r *http.Request) (reads func(id string) bool, limited bool)

	// MayAmend lets an amendment through whose workers get no more than caller may give, or that
	// the operator approves (approved).
	MayAmend func(w http.ResponseWriter, r *http.Request, caller, runID string, definition *engine.Definition, summary engine.AmendSummary) (approved, ok bool)
	// SayWorkers is what a proposed amendment's workers get, in words.
	SayWorkers func(a db.ProcessRunAmendment, summary engine.AmendSummary) string
	// Facts has the operator see what facts makes of the request's body, when asked about it;
	// Review is the text of an import's review for that.
	Facts  func(r *http.Request, facts func(body []byte) string) *http.Request
	Review func(lead string, review agentwire.ImportReview) string
	// TrustEnded answers a change that the end of the trust in a machine forbids; true says that it did.
	TrustEnded func(w http.ResponseWriter, err error) bool
}

// Plan is a worker that a step wants.
type Plan struct {
	Run, Node string
	Group     *db.AgentGroup
	Profile   string
	// Owner is the conversation of the agent by whose authority it is spawned, "" for the operator.
	Owner       string
	Name, Brief string
}

// Worker is a planned worker, whose rights were checked when it was planned. It can be launched
// once, and only for the run and step that it was planned for.
type Worker interface {
	// SetBrief replaces the brief; the saved prompts stay in front of it.
	SetBrief(body string) *core.SpawnFailure
	Launch(run, node, agentID string) (*core.SpawnOutcome, *core.SpawnFailure)
}

// Workers are the agents that the processes start and end.
type Workers struct {
	// Plan checks everything that a worker of an unattended start is checked for. Without a worker,
	// status and detail say why.
	Plan func(p Plan) (worker Worker, status, detail string)
	// Unstartable says why a worker with this profile could not start as things are, nil when it could.
	Unstartable func(g *db.AgentGroup, profile, ownerConv string) (*core.Unstartable, *core.SpawnFailure)
	// SavesAnyway says that the caller has decided to save what can't start, and AskToSave asks the
	// operator about it. It answers a refusal itself.
	SavesAnyway func(r *http.Request) bool
	AskToSave   func(w http.ResponseWriter, r *http.Request, u *core.Unstartable, what string) bool
	// Refused, NotLaunched and Rearm are the one notice of a worker that can't start.
	Refused     func(source core.ManagedRefusalSource, kind, detail string)
	NotLaunched func(source core.ManagedRefusalSource, fail *core.SpawnFailure)
	Rearm       func(key string)
	// Retire retires a worker that a run spawned, unless guard says no right before; Finish ends its pane.
	Retire func(conv, reason string, guard func() error) error
	Finish func(conv string)
	// Launched is how the agent's conversation was started.
	Launched func(conv string) (Launched, error)
}

// Launched is how a conversation was started. Row is nil when that isn't known.
type Launched struct {
	Dir, Harness, Sandbox string
	Row                   *db.SessionRow
}

// Mail is how somebody is told something.
type Mail struct {
	Queue func(m *db.AgentMessage) (int64, error)
	// Tell and Ask show a message to the operator that stands in the mailbox already.
	Tell func(m *db.HumanMessage)
	Ask  func(m *db.HumanMessage)
	// Offer shows one with choices.
	Offer func(m *db.HumanMessage, group string)
	// Mirror, Answered and Ended keep the task board's copy of a message as it is.
	Mirror   func(id int64)
	Answered func(orig *db.HumanMessage, choice int, text string)
	Ended    func(ids []int64, why, actor string)
}

// Board are the tasks that wait for another.
type Board struct {
	WaitersBefore func(t *db.GroupTask) []string
	TellWaiters   func(g *db.AgentGroup, t *db.GroupTask, status, note string, waiters []string, wasOperator bool)
}

// Audit notes something for the audit's row of the request. The record itself is agentd's.
type Audit struct {
	Detail func(r *http.Request, detail string)
	// NothingDone says that the request changed nothing.
	NothingDone func(r *http.Request)
}

// Processes is what agentd has from the processes.
type Processes struct {
	Routes  Routes
	Runs    Runs
	Machine Machine
	Cards   Cards
	Tasks   Tasks
	Saved   Saved
	Carried CarriedList
	Upkeep  Upkeep

	// Missing names what the processes lack of their own list.
	Missing func() []string
}

// Routes are the processes' handlers. wrap puts the dashboard's login around them.
type Routes struct {
	Register          func(mux *http.ServeMux)
	RegisterDashboard func(mux *http.ServeMux, wrap func(http.HandlerFunc) http.HandlerFunc)
	RegisterSnippets  func(mux *http.ServeMux)
}

// MaxRequestBytes bounds the body of a request about a run.
const MaxRequestBytes = db.MaxProcessRunParamsBytes + db.MaxProcessRunAuthorizationsBytes + 16<<10

// Runs is what agentd does with runs.
type Runs struct {
	Decode func(w http.ResponseWriter, r *http.Request, into any) error
	// StartOwned starts a run that actor owns, and answers. It asks nobody: check the right first.
	StartOwned func(w http.ResponseWriter, r *http.Request, request RunRequest, actor string, scope db.ProcessRunScope)
	Refuse     func(w http.ResponseWriter, err error)
	// Cancel asks nobody.
	Cancel func(runID, actor, note string) error
	// Wake has the run's waiting steps looked at again.
	Wake func(runID string)
	// Oversees and HoldsConcern are what an agent's right to read a run may come from. "" is nobody.
	Oversees     func(runID, agentID string) bool
	HoldsConcern func(runID, agentID string) bool
}

// Machine is what a linked machine is told of a run, and what decides whether it may touch one.
type Machine struct {
	// CanSpawn reports whether the run may have a worker spawned; what can't be read, can.
	CanSpawn func(run *db.ProcessRun) bool
	// Redact and RedactEvents keep only what a linked machine may see of a run, and of its events.
	Redact       func(doc map[string]any)
	RedactEvents func(doc map[string]any)
}

// Cards are the operator's answers to a card of a run.
type Cards struct {
	Amendment func(orig *db.HumanMessage, a db.ProcessRunAmendment, decision string, body core.HumanMessageReply) (map[string]any, *core.HumanReplyFailure)
	Concern   func(orig *db.HumanMessage, c db.ProcessRunConcern, decision string, body core.HumanMessageReply) (map[string]any, *core.HumanReplyFailure)
	Waiting   func(orig *db.HumanMessage, card db.ProcessWaitingCard, decision string, body core.HumanMessageReply) (map[string]any, *core.HumanReplyFailure)
}

// Tasks are the board's tasks that a process works on.
type Tasks struct {
	// Valid answers a choice that can't be used itself.
	Valid   func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, choice string) bool
	Start   func(r *http.Request, g *db.AgentGroup, t *db.GroupTask, template string, asCaller bool) core.TaskProcessStart
	OnStart func(r *http.Request, g *db.AgentGroup, t *db.GroupTask, asCaller ...bool) *core.TaskProcessStart
}

// Saved are the templates of a group.
type Saved struct {
	Of func(ctx context.Context, groupID int64) []core.ProcessGroupProcess
	// Exists answers when there is none.
	Exists func(w http.ResponseWriter, r *http.Request, id string) bool
}

// Carried are the workflows that an export takes along.
type Carried struct {
	IDs []string
	// Own adds the workflows the exported thing has: a group's saved
	// processes, or the templates of an agent's active runs.
	Own bool
}

// CarriedFromQuery reads them from an export's request.
func CarriedFromQuery(q url.Values) Carried {
	return Carried{IDs: q["workflow"], Own: q.Get("workflows") == "own"}
}

// Any reports whether anything is taken along.
func (c Carried) Any() bool { return c.Own || len(c.IDs) > 0 }

// CarriedList is what an export does with them.
type CarriedList struct {
	// Load answers a refusal itself.
	Load    func(w http.ResponseWriter, r *http.Request, c Carried, own func() ([]string, error)) ([]pwf.Bundle, bool)
	OfAgent func(conv string) func() ([]string, error)
	OfGroup func(groupID int64) func() ([]string, error)
	Scan    func(bundles []pwf.Bundle) []paf.Finding
	Write   func(w *paf.Writer, bundles []pwf.Bundle, agents []string, linked bool) error
}

// Upkeep is what the daemon does for the processes by itself.
type Upkeep struct {
	RemoveLegacy     func() error
	WipeIncompatible func() error
	Run              func(stop <-chan struct{})
	Shutdown         func(ctx context.Context) error
	// HoldStarts lets nothing new begin in any run until release is called.
	HoldStarts func() (release func())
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
