package agentd

import (
	"cmp"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// An agent's --ask-human prompt as a question on the task board (taskboard_mirror.go). The board
// never sees the prompt: it gets the finished question, and hears how the prompt ended.

// Option keys of a mirrored --ask-human prompt: the decisions of
// POST /api/access-requests/{id}/decision.
const (
	approvalPickApprove      = "approve"
	approvalPickAlways       = "always"
	approvalPickAlwaysScoped = "always_scoped"
	approvalPickDeny         = "deny"
)

func approvalQuestionSource(id string) string { return db.GroupTaskQuestionSourceApproval + id }

// approvalFactsOnBoard is how long what approving does may be for the board's question, whose
// text ends at GroupTaskQuestionBodyMax.
const approvalFactsOnBoard = 4 << 10

// approvalQuestion is the board's question for an agent's pending
// --ask-human prompt: Allow, Always allow (where the prompt offers it,
// scoped or not), Deny. nil when what it does is too long to be shown there: it is asked
// where it can be read whole.
func approvalQuestion(req *approvalRequest) *db.GroupTaskQuestion {
	// A title can be anything: it gets no lines of its own, and what approving does comes first.
	who := clipRunes(onOneLine(cmp.Or(req.convTitle, req.agentID)), 80)
	title := fmt.Sprintf("%s asks for %s", who, req.perm)
	var ctx []string
	// Indented, so that it is shown as it is.
	facts := req.facts()
	if len(facts) > approvalFactsOnBoard {
		return nil
	}
	if facts != "" {
		ctx = append(ctx, "What approving does:\n\n    "+strings.ReplaceAll(facts, "\n", "\n    "))
	}
	if req.targetGroup != "" {
		ctx = append(ctx, "Group: "+req.targetGroup)
	}
	if req.targetConvID != "" {
		ctx = append(ctx, "On: "+clipRunes(onOneLine(cmp.Or(req.targetConvTitle, req.targetConvID)), 80))
	}
	if req.scopeDisplay != "" {
		ctx = append(ctx, "Scope: "+req.scopeDisplay)
	}
	if req.method != "" || req.path != "" {
		ctx = append(ctx, "Request: `"+strings.TrimSpace(req.method+" "+req.path)+"`")
	}
	ctx = append(ctx, "Unanswered, it is denied when it times out. It is also in Messages → Access requests.")
	opts := []db.GroupTaskQuestionOption{{Key: approvalPickApprove, Label: "Allow", Description: "this request only"}}
	if req.autoGrantable {
		opts = append(opts, db.GroupTaskQuestionOption{Key: approvalPickAlways, Label: "Always allow",
			Description: "grant " + req.perm + " to this agent"})
		if req.scopeJSON != "" && isScopedAutoGrantableSlug(req.perm) {
			opts = append(opts, db.GroupTaskQuestionOption{Key: approvalPickAlwaysScoped, Label: "Always allow, scoped",
				Description: core.TruncateBytes("grant "+req.perm+" for "+req.scopeDisplay, db.GroupTaskQuestionDescMax)})
		}
	}
	opts = append(opts, db.GroupTaskQuestionOption{Key: approvalPickDeny, Label: "Deny"})
	return &db.GroupTaskQuestion{Title: title, Body: strings.Join(ctx, "\n\n"), Options: opts,
		Source: approvalQuestionSource(req.id)}
}

// mirrorApproval puts an agent's pending --ask-human prompt on the board. A
// linked node's access request is this node's operator's alone: not mirrored.
func mirrorApproval(req *approvalRequest) {
	if req == nil || req.peerAccess != nil || req.agentID == "" {
		return
	}
	theTaskboard.Questions.Put(req.agentID, req.targetGroup, func() *db.GroupTaskQuestion { return approvalQuestion(req) })
}

// approvalResolved tells the board how an agent's --ask-human prompt ended,
// whoever decided it.
func approvalResolved(req *approvalRequest, outcome string) {
	if req == nil || req.peerAccess != nil {
		return
	}
	pick, closed := "", "Timed out: denied"
	switch outcome {
	case "timed out":
	case approvalWithdrawn:
		closed = "Withdrawn: the agent stopped waiting"
	case "approved":
		pick = approvalPickApprove
	case "always":
		pick = approvalPickAlways
	case "always (scoped)":
		pick = approvalPickAlwaysScoped
	case "declined":
		pick = approvalPickDeny
	default:
		slog.Warn("taskboard mirror: an --ask-human outcome without a board answer", "request", req.id, "outcome", outcome)
	}
	theTaskboard.Questions.Done(approvalQuestionSource(req.id), pick, closed)
}

// approvalIsPending reports whether the prompt still waits for the operator.
func approvalIsPending(id string) bool { return pendingApproval(id) != nil }

// answerApprovalFromBoard decides the prompt as the operator picked on the board.
func answerApprovalFromBoard(id, pick string) *core.HumanReplyFailure {
	req := pendingApproval(id)
	if req == nil {
		return core.ReplyFail(http.StatusConflict, "not_pending", "the access request is decided or expired already")
	}
	sent, fail := decideApproval(req, pick)
	if fail == nil && !sent {
		fail = core.ReplyFail(http.StatusConflict, "decided", "the access request was decided already")
	}
	return fail
}
