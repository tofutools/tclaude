// Package taskboardseam is what agentd and the task board have from each other.
package taskboardseam

import (
	"context"
	"net/http"
	"reflect"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/groupexport"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/drawingboard"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The two lists. Each entry is the function of the other side itself, or says at its side why it is
// not. serve refuses to start while one is missing: an entry that nobody handed in never answers, so
// that no check can be passed by its absence.
//
// The board asks whole questions about rights. What a grant, a deny or an approval request looks
// like inside stays with agentd.

// Agentd is what the task board has from agentd.
type Agentd struct {
	Who       Who
	Rights    Rights
	Mail      Mail
	Inbox     Inbox
	Approvals Approvals
	Trackers  Trackers
	PRs       PRs
	Drawings  Drawings
	Audit     Audit
	Routes    Routes
	Chat      Chat
	Runs      Runs

	// Idle reports whether the conversation of these sessions runs and does nothing: no turn, no
	// subagent, no background shell or monitor.
	Idle func(sessions []*db.SessionRow) bool
}

// Machine is the linked machine behind a request.
type Machine struct {
	// ID is its instance id, "" when no machine is behind the request.
	ID string
	// Author names who acts there, for people; Principal does by stable ids, for what keys on it.
	Author, Principal string
	// Agent is set when one of its agents acts, not its operator.
	Agent bool
	// Granted is set when the request came by single grants. Without it the machine has
	// unrestricted trust, and its request runs as this machine's operator.
	Granted bool
}

// Who says whose a request is.
type Who struct {
	// AgentConv is the conversation of the confirmed agent that asks, "" for everybody else.
	AgentConv func(r *http.Request) string
	// AgentID is the same agent's stable id and conversation.
	AgentID func(r *http.Request) (agentID, conv string)
	// Operator reports whether the request has the operator's authority, which that of a machine
	// with unrestricted trust has too: see Machine.
	Operator func(r *http.Request) bool
	Machine  func(r *http.Request) Machine
	// ForMachine reports whether the request is an action of a linked machine, by a grant or on
	// an agent here.
	ForMachine func(r *http.Request) bool
	// AsksOperator reports whether the caller wants the operator asked when a right is missing.
	AsksOperator func(r *http.Request) bool
	// Title is the name of an agent's conversation, for people.
	Title func(conv string) string
}

// Rights are agentd's checks. Require… and GroupActive answer a refusal themselves, and Require…
// asks the operator when the caller wants that.
type Rights struct {
	Require      func(w http.ResponseWriter, r *http.Request, slug string) bool
	RequireGroup func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup) bool
	// RequireOver is for an action on an agent, named by its stable id and its conversation.
	RequireOver func(w http.ResponseWriter, r *http.Request, slug string, g *db.AgentGroup, agentID, conv string) bool
	// GroupActive refuses an archived group.
	GroupActive func(w http.ResponseWriter, g *db.AgentGroup) bool

	// Uses asks nobody whether the agent holds slug in the group. A yes is noted as the right that
	// let the request through; Holds is the same without the note.
	Uses  func(r *http.Request, conv, slug string, g *db.AgentGroup) bool
	Holds func(r *http.Request, conv, slug string, g *db.AgentGroup) (bool, error)
	// Denied reports whether an explicit deny of slug is in force for the agent in the group.
	Denied func(r *http.Request, conv, slug string, g *db.AgentGroup) bool
	// PassesLock reports whether the agent's grant of slug lets it past the writer lock of the
	// group's board, for its tasks. PassesOptionsLock is for the board's options, and stricter: only
	// a grant of its own, of a group or by sudo counts, and only one that names the group.
	PassesLock        func(r *http.Request, conv, slug string, g *db.AgentGroup) bool
	PassesOptionsLock func(r *http.Request, conv, slug string, g *db.AgentGroup) bool
	// Forget drops the right that was noted for the request, and Note notes one.
	Forget func(r *http.Request)
	Note   func(r *http.Request, slug string)
	// Approved reports whether the operator let this very request through for slug.
	Approved func(r *http.Request, slug, conv string) bool

	// MachineHolds reports whether a grant of slug to the linked machine covers the group.
	// MachineReadsOptions and MachineWritesOptions are for the options of the group's board.
	MachineHolds         func(machine string, group int64, slug string) bool
	MachineReadsOptions  func(machine string, group int64) bool
	MachineWritesOptions func(machine string, group int64) bool
}

// Mail is the agents' mail.
type Mail struct {
	Queue          func(m *db.AgentMessage) (int64, error)
	QueueWithFiles func(m *db.AgentMessage, files []db.AgentMessageAttachment) (int64, error)
	// Store keeps files for a message in dir, and Room says for a message's sender whether they fit.
	Store func(dir string, files []proto.AttachmentPayload) ([]db.AgentMessageAttachment, string, error)
	Room  func(m *db.AgentMessage) (fits func(paths []string) error, err error)
	// ToMachine queues mail for an agent on a linked machine.
	ToMachine func(o core.FedOutgoing) error
}

// Inbox is the operator's: the messages that a question on the board can stand for.
type Inbox struct {
	Reply func(ctx context.Context, body core.HumanMessageReply) *core.HumanReplyFailure
	// Dismiss dismisses a decision and tells who asked. code and msg say why it could not.
	Dismiss func(id int64, why string) (code, msg string, ok bool)
	// Previewable and Markdown say how a file can be shown.
	Previewable func(a *db.HumanMessageAttachment) bool
	Markdown    func(a *db.HumanMessageAttachment) bool
}

// Approvals are agents' requests to the operator that a question on the board stands for. The board
// knows them by id only.
type Approvals struct {
	Pending func(id string) bool
	// Answer decides one as the operator picked on the board.
	Answer func(id, pick string) *core.HumanReplyFailure
}

// Trackers are the issue trackers that a task can come from.
type Trackers struct {
	// Import reads an issue or a pull request from its tracker, as the caller of r and with that
	// caller's rights. It returns the status, the answer, and why there is none.
	Import func(r *http.Request, path string, body any) (status int, answer []byte, why string)
	// IssueID checks an awb issue id, and Server the address of an awb server.
	IssueID func(raw string) (string, error)
	Server  func(raw string) (string, error)
	// Label is a link's short name.
	Label func(link string) string
}

// PR is what was last read about a pull request.
type PR struct {
	State, Title string
	Checks       *core.PrChecksSummary
	Reviews      *core.PrReviewSummary
}

// PRs are pull and merge requests.
type PRs struct {
	Number func(link string) (int, bool)
	// Read gives what is known about each of the links, by link. It asks no forge.
	Read func(links []string) map[string]PR
}

// DrawingPart is what of a drawing board is drawn: everything, some elements or a region.
type DrawingPart struct {
	Elements []string
	Region   *drawingboard.Box
	Scale    float64
}

// Drawings are the drawing boards. Both answer a refusal themselves.
type Drawings struct {
	// PNG draws a board that the caller may read.
	PNG func(w http.ResponseWriter, r *http.Request, board string, part DrawingPart) (img *drawingboard.Image, version int64, ok bool)
	// MachinePNG has a linked machine draw one of its boards; node is the machine's instance id.
	MachinePNG func(w http.ResponseWriter, r *http.Request, machine, board string, part DrawingPart) (img *drawingboard.Image, version int64, node string, ok bool)
}

// Audit is what the audit log says about a request.
type Audit struct {
	Detail func(r *http.Request, detail string)
	Group  func(r *http.Request, group string)
	// Target is the conversation of the agent that is acted on.
	Target func(r *http.Request, conv string)
}

// Routes are the wrappers of agentd's routes, and where the dashboard is.
type Routes struct {
	// Group finds the group that a route names.
	Group func(fn func(http.ResponseWriter, *http.Request, *db.AgentGroup)) http.HandlerFunc
	// Dashboard is around a route of the dashboard.
	Dashboard func(next http.HandlerFunc) http.HandlerFunc
	// DashboardURL is where the dashboard is, "" while it is off.
	DashboardURL func() string
}

// Chat is what the board has from the chat. agentd only passes it on.
type Chat struct {
	// StampTasks puts the threads on tasks.
	StampTasks func(r *http.Request, views []core.TaskboardTaskView)
	// TaskThread is the thread that a new task names, and by who puts the task there. It answers a
	// refusal itself.
	TaskThread func(w http.ResponseWriter, r *http.Request, thread string) (by string, post *db.ChatPost, ok bool)
}

// Runs are what the board has from the processes. agentd only passes it on.
type Runs struct {
	// Valid answers a choice that can't be used itself.
	Valid   func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, choice string) bool
	Start   func(r *http.Request, g *db.AgentGroup, t *db.GroupTask, template string, asCaller bool) core.TaskProcessStart
	OnStart func(r *http.Request, g *db.AgentGroup, t *db.GroupTask, asCaller ...bool) *core.TaskProcessStart
}

// Taskboard is what agentd has from the task board, for itself, the chat and the processes.
type Taskboard struct {
	Serve     Serve
	Access    Access
	Tasks     Tasks
	Questions Questions
	Setup     Setup
	Machines  Machines
	Upkeep    Upkeep

	// Missing names what the board lacks from agentd.
	Missing func() []string
}

// Serve are the board's handlers.
type Serve struct {
	Register          func(mux *http.ServeMux)
	RegisterDashboard func(mux *http.ServeMux)
	Context           func(w http.ResponseWriter, r *http.Request)
}

// Access is who may use a group's board.
type Access struct {
	// Reads asks nobody.
	Reads func(r *http.Request, conv string, g *db.AgentGroup) bool
	// Require answers a refusal itself.
	Require func(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, write bool) bool
	// CarriesSetup reports whether a copy of the group carries its board's setup for the caller.
	CarriesSetup func(r *http.Request, g *db.AgentGroup) bool
}

// Tasks are the tasks of a board.
type Tasks struct {
	Views func(r *http.Request, group string, tasks []*db.GroupTask) ([]core.TaskboardTaskView, error)
	// WaitersBefore are the tasks that wait for one, and TellWaiters says to them how it ended.
	WaitersBefore func(t *db.GroupTask) []string
	TellWaiters   func(r *http.Request, g *db.AgentGroup, t *db.GroupTask, status, note string, waiters []string, wasOperator bool)
	// Stalled returns the check whether a task's agent sits idle, as of now, for many tasks.
	Stalled func(now time.Time) func(t *db.GroupTask) bool
}

// Questions keep the board's copy of what an agent asks the operator elsewhere.
type Questions struct {
	Message  func(id int64)
	Answered func(m *db.HumanMessage, choice int, text string)
	Ended    func(ids []int64, why, actor string)
	// Put puts a question on the asking agent's board, and Done records how it ended: with a pick,
	// or, without one, closed for the reason why.
	Put  func(agentID, group string, question func() *db.GroupTaskQuestion)
	Done func(source, pick, why string)
	// CloseLeftApprovals closes the questions of requests that ended with the last daemon.
	CloseLeftApprovals func()
}

// SetupPreview is a board's setup as a preview shows it: the columns, the hidden built-in columns,
// and the option keys it sets.
type SetupPreview struct {
	Columns       []groupexport.TaskboardColumn `json:"columns,omitempty"`
	BuiltinStates map[string]string             `json:"builtin_states,omitempty"`
	// Set lists the option keys the setup sets (boardopts.Options.SetKeys).
	Set []string `json:"set,omitempty"`
}

// Setup is a board's setup, which travels with its group. The strings returned are warnings.
type Setup struct {
	Clean   func(tb *groupexport.Taskboard, existing []string) (*groupexport.Taskboard, []string)
	Apply   func(g *db.AgentGroup, tb *groupexport.Taskboard, actor string) ([]string, error)
	Copy    func(from, to *db.AgentGroup, actor string) ([]string, error)
	Preview func(tb *groupexport.Taskboard) *SetupPreview
	// Stored reads the setup that a template keeps, nil for none.
	Stored func(raw string) *groupexport.Taskboard
}

// Machines is the board as linked machines see it. Which boards one may read is agentd's to say.
type Machines struct {
	// Context answers with the boards that reads lets through, with the options where options does.
	Context func(w http.ResponseWriter, r *http.Request, reads, options func(group int64) bool)
	// Counts sums the tasks of the boards that reads lets through, nil for none.
	Counts func(reads func(group int64) bool) *core.TaskboardCounts
	// Redact takes the questions to this machine's operator out of what is written to the writer it
	// returns. end sends the answer.
	Redact func(w http.ResponseWriter) (out http.ResponseWriter, end func())
	// HoldOptions holds back a linked machine's board context until end drops the options of each
	// group that reads doesn't let through. end is nil for every other route.
	HoldOptions func(w http.ResponseWriter, pattern string) (out http.ResponseWriter, end func(reads func(group string) bool))
	// Asked notices a question that an agent here asks on a linked machine's board. record, nil
	// when none is asked, keeps it once the machine has taken it, so that the answer is let in.
	Asked func(w http.ResponseWriter, pattern, contentType string, body []byte) (out http.ResponseWriter, record func(machine, agentID string))
	// LetsIn reports whether mail answers such a question. undo puts the question back.
	LetsIn func(machine string, env *proto.Envelope, mail proto.MailPayload) (ok bool, undo func())
}

// Upkeep is what runs beside the routes, until stop closes.
type Upkeep struct {
	Sweep     func(stop <-chan struct{})
	IdleSweep func(stop <-chan struct{})
}

// Missing names the entries of a list that nobody handed in.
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
