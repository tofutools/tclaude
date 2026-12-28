package agentd

import (
	"net/http"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/taskboardseam"
)

// need is what the task board has from agentd. Its files use nothing else of it, and none of it
// before a request or a sweep comes: it is handed in after the package's variables are set.
var need taskboardseam.Agentd

// SetTaskboardNeeds hands it in. Call it before anything is served.
func SetTaskboardNeeds(a taskboardseam.Agentd) { need = a }

// TaskboardForAgentd is what agentd has from the task board.
func TaskboardForAgentd() taskboardseam.Taskboard {
	return taskboardseam.Taskboard{
		Serve:  taskboardseam.Serve{Register: registerTaskboardRoutes, RegisterDashboard: registerDashboardTaskboardRoutes, Context: handleTaskboardContext},
		Access: taskboardseam.Access{Reads: agentReadsTaskboard, Require: requireTaskboard, CarriesSetup: agentCarriesTaskboardSetup},
		Tasks: taskboardseam.Tasks{
			Views: taskboardViews, WaitersBefore: taskboardWaitersBefore, TellWaiters: mailTaskboardWaiters,
			Stalled: func(now time.Time) func(t *db.GroupTask) bool {
				s := newTaskboardStaller(now)
				return func(t *db.GroupTask) bool { _, ok := s.stalled(t); return ok }
			},
		},
		Questions: taskboardseam.Questions{
			Message: mirrorHumanMessage, Answered: humanMessageAnswered, Ended: humanMessagesEnded,
			Put: mirrorQuestion, Done: mirroredQuestionEnded, CloseLeftApprovals: sweepMirroredApprovals,
		},
		Setup: taskboardseam.Setup{
			Clean: sanitizeTaskboardSetup, Apply: applyTaskboardSetup, Copy: copyTaskboardSetup, Preview: taskboardSetupViewOf, Stored: templateTaskboard,
		},
		Machines: taskboardseam.Machines{
			Context: writeTaskboardContextFor, Counts: sumTaskboardCounts, LetsIn: taskboardAnswerMailAuthorized,
			Redact: func(w http.ResponseWriter) (http.ResponseWriter, func()) {
				rw := newRedactMirroredWriter(w)
				return rw, rw.finish
			},
			HoldOptions: func(w http.ResponseWriter, pattern string) (http.ResponseWriter, func(reads func(group string) bool)) {
				if pattern != agentPeerContextRoute {
					return w, nil
				}
				f := newPeerContextOptionsFilter(w)
				return f, f.finish
			},
			Asked: func(w http.ResponseWriter, pattern, contentType string, body []byte) (http.ResponseWriter, func(machine, agentID string)) {
				if pattern != peerQuestionAskRoute && (pattern != peerQuestionCreateRoute || !peerCreateAsksQuestion(contentType, body)) {
					return w, nil
				}
				c := &peerQuestionCapture{ResponseWriter: w}
				return c, func(machine, agentID string) { recordPeerQuestion(machine, agentID, c.body.Bytes()) }
			},
		},
		Upkeep:  taskboardseam.Upkeep{Sweep: startTaskboardSweep, IdleSweep: startTaskboardIdleSweep},
		Missing: func() []string { return taskboardseam.Missing(need) },
	}
}

// taskboardGroupRoute finds the group that a route names. It asks for agentd's wrapper when a request
// comes: the route tables are made before anything is handed in.
func taskboardGroupRoute(fn func(http.ResponseWriter, *http.Request, *db.AgentGroup)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { need.Routes.Group(fn)(w, r) }
}
