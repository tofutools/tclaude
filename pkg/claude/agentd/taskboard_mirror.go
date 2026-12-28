package agentd

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Mirrors onto the board (tk_8b2c86f7, docs/taskboard.md): a notify-human
// message that asks something, and an agent's --ask-human prompt, are also
// questions on the board, so everything waiting on the operator is in one
// place. The original stays exactly where it is and keeps its own flow; the
// board's question names it as its source (db.GroupTaskQuestion.Source).
//
//   - Answering on the board answers the original through its own path (the
//     Messages reply or decision, the Access-requests decision), and the
//     answer reaches the agent only that way: the board sends no mail of its
//     own.
//   - The original answered, dismissed, deleted or timed out anywhere writes
//     the board's answer or closes its question, from the one place each
//     original ends (serveHumanMessagesReply, dismissDecisions, the approval
//     waiter's recordResolved).
//
// The question lands on the board of the group taskboardMirrorGroup picks, on
// the asker's current task there, or on a new question task for the
// operator. Mirroring fails soft: the original is never held up by it.

// taskboardMirrorGroup is the group whose board a mirrored question of
// agentID lands on: hint (the group the original names) if the agent is a
// member there; else the group of the task it started most recently; else
// its first group. Only an active group counts. nil when the board is off or
// the agent is in no active group: the original is then not mirrored.
func taskboardMirrorGroup(agentID, hint string) *db.AgentGroup {
	if agentID == "" {
		return nil
	}
	if cfg, _ := config.Load(); !cfg.TaskboardEnabled() {
		return nil
	}
	groups, err := db.ListGroupsForAgent(agentID)
	if err != nil {
		slog.Warn("taskboard mirror: list the asker's groups", "agent", agentID, "err", err)
		return nil
	}
	var active []*db.AgentGroup
	for _, g := range groups {
		if !g.IsArchived() {
			active = append(active, g)
		}
	}
	if len(active) == 0 {
		return nil
	}
	if hint != "" {
		for _, g := range active {
			if g.Name == hint {
				return g
			}
		}
	}
	if gid, err := db.CurrentGroupTaskGroupOf(agentID); err == nil && gid != 0 {
		for _, g := range active {
			if g.ID == gid {
				return g
			}
		}
	}
	return active[0]
}

func notifyQuestionSource(id int64) string {
	return db.GroupTaskQuestionSourceNotify + strconv.FormatInt(id, 10)
}

// humanMessageQuestion is what a notify-human message asks the operator, or
// nil for one that asks nothing: a decision (options), or a message whose
// subject, or with no subject its first line, ends in "?". A process
// obligation and a senderless message are not mirrored.
func humanMessageQuestion(m *db.HumanMessage) *db.GroupTaskQuestion {
	if m == nil || m.FromAgent == "" || m.ProcessCommandID != "" {
		return nil
	}
	title, body := strings.TrimSpace(m.Subject), strings.TrimSpace(m.Body)
	if title == "" {
		first, rest, _ := strings.Cut(body, "\n")
		title, body = strings.TrimSpace(first), strings.TrimSpace(rest)
	}
	if len(m.Options) == 0 && !strings.HasSuffix(title, "?") {
		return nil
	}
	q := &db.GroupTaskQuestion{Title: title, Body: body, Source: notifyQuestionSource(m.ID)}
	for i, o := range m.Options {
		opt := db.GroupTaskQuestionOption{Key: strconv.Itoa(i + 1), Label: o}
		if len(o) > db.GroupTaskQuestionLabelMax {
			opt.Label, opt.Description = core.TruncateBytes(o, db.GroupTaskQuestionLabelMax-len("…"))+"…", o
		}
		q.Options = append(q.Options, opt)
	}
	if m.Recommended > 0 && m.Recommended <= len(m.Options) {
		q.Recommend = strconv.Itoa(m.Recommended)
	}
	return q
}

// mirrorHumanMessage puts notify-human message id on the board when it asks
// something.
func mirrorHumanMessage(id int64) {
	m, err := db.GetHumanMessage(id)
	if err != nil {
		slog.Warn("taskboard mirror: load a notify-human message", "message", id, "err", err)
		return
	}
	q := humanMessageQuestion(m)
	if q == nil {
		return
	}
	g := taskboardMirrorGroup(m.FromAgent, m.GroupName)
	if g == nil {
		return
	}
	if _, _, err := db.MirrorGroupTaskQuestion(g.ID, m.FromAgent, q); err != nil {
		slog.Warn("taskboard mirror: notify-human question", "message", m.ID, "group", g.Name, "err", err)
	}
}

// humanMessageAnswered records on the board the operator's answer to
// notify-human message orig: its decision (choice, 1-based, with note), or a
// reply. A reply without a pick does not answer a decision.
func humanMessageAnswered(orig *db.HumanMessage, choice int, text string) {
	var picked []string
	switch {
	case choice > 0:
		picked = []string{strconv.Itoa(choice)}
	case len(orig.Options) > 0:
		return
	case text == "":
		text = "(replied with attachments)"
	}
	// Messages takes a longer reply than a board answer holds.
	if r := []rune(text); len(r) > db.GroupTaskAnswerTextMax {
		text = string(r[:db.GroupTaskAnswerTextMax-1]) + "…"
	}
	if _, _, err := db.AnswerGroupTaskQuestionBySource(notifyQuestionSource(orig.ID), picked, text, core.MirrorActorOperator, false); err != nil {
		slog.Warn("taskboard mirror: record a notify-human answer", "message", orig.ID, "err", err)
	}
}

// humanMessagesEnded closes the board questions of notify-human messages
// that ended unanswered (dismissed, deleted).
func humanMessagesEnded(ids []int64, why, actor string) {
	for _, id := range ids {
		if err := db.CloseGroupTaskQuestionBySource(notifyQuestionSource(id), why, actor, false); err != nil {
			slog.Warn("taskboard mirror: close a notify-human question", "message", id, "err", err)
		}
	}
}

// mirrorQuestion puts the question that agentID asked elsewhere on the board of the group that
// taskboardMirrorGroup picks. question is asked for only when there is one; nil is not mirrored.
func mirrorQuestion(agentID, hint string, question func() *db.GroupTaskQuestion) {
	g := taskboardMirrorGroup(agentID, hint)
	if g == nil {
		return
	}
	q := question()
	if q == nil {
		return
	}
	if _, _, err := db.MirrorGroupTaskQuestion(g.ID, agentID, q); err != nil {
		slog.Warn("taskboard mirror: put a question on the board", "source", q.Source, "group", g.Name, "err", err)
	}
}

// mirroredQuestionEnded records on the board how the original of the question
// with this source ended: with the operator's pick, or, without one, closed
// for the reason why. A question task made for it is archived.
func mirroredQuestionEnded(source, pick, why string) {
	var err error
	if pick == "" {
		err = db.CloseGroupTaskQuestionBySource(source, why, core.MirrorActorSystem, true)
	} else {
		_, _, err = db.AnswerGroupTaskQuestionBySource(source, []string{pick}, "", core.MirrorActorOperator, true)
	}
	if err != nil {
		slog.Warn("taskboard mirror: record how a question ended", "source", source, "pick", pick, "err", err)
	}
}

// sweepMirroredApprovals closes the board questions of --ask-human prompts a
// previous daemon run left pending: they died with it. A prompt of this run,
// raised while the daemon was still starting, stays.
func sweepMirroredApprovals() {
	live := func(source string) bool {
		id, ok := strings.CutPrefix(source, db.GroupTaskQuestionSourceApproval)
		return ok && approvalIsPending(id)
	}
	if err := db.CloseGroupTaskQuestionsBySourcePrefix(db.GroupTaskQuestionSourceApproval,
		"Expired: the daemon restarted", core.MirrorActorSystem, true, live); err != nil {
		slog.Warn("taskboard mirror: close the last run's --ask-human prompts", "err", err)
	}
}

// answerMirroredQuestion answers on the board a question mirrored from
// another place: through its source, which records the answer on the board
// as it takes it. Only the operator answers it here, as there; a linked node
// answers the original in this node's human inbox, under its rules.
func answerMirroredQuestion(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, t *db.GroupTask, q *db.GroupTaskQuestion, picked []string, text string, dismiss bool) {
	if taskboardActor(r) != core.MirrorActorOperator || taskboardPeerAuthor(r) != "" {
		writeError(w, http.StatusForbidden, "operator_only",
			fmt.Sprintf("Q%d mirrors %s: only the operator answers it, here or where it was asked", q.N, q.Source))
		return
	}
	if !q.Open() {
		writeError(w, http.StatusConflict, "answered", fmt.Sprintf("Q%d of task %s is %s", q.N, t.ID, q.State))
		return
	}
	if dismiss {
		dismissMirroredQuestion(w, r, g, t, q, text)
		return
	}
	key := ""
	for _, p := range picked {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if key != "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "pick one option")
			return
		}
		for _, o := range q.Options {
			if o.Key == p || strings.EqualFold(o.Label, p) {
				key = o.Key
			}
		}
		if key == "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", fmt.Sprintf("%q is none of the question's options", p))
			return
		}
	}
	if key == "" && len(q.Options) > 0 {
		writeError(w, http.StatusBadRequest, "invalid_arg", "pick one of the options (a note can go with it)")
		return
	}
	switch {
	case strings.HasPrefix(q.Source, db.GroupTaskQuestionSourceNotify):
		id, err := strconv.ParseInt(strings.TrimPrefix(q.Source, db.GroupTaskQuestionSourceNotify), 10, 64)
		if err != nil {
			writeError(w, http.StatusConflict, "invalid_source", "unknown source "+q.Source)
			return
		}
		choice, _ := strconv.Atoi(key)
		if _, fail := replyHumanMessage(r.Context(), core.HumanMessageReply{ID: id, Body: text, Choice: choice}); fail != nil {
			switch fail.Code {
			case "not_found":
				humanMessagesEnded([]int64{id}, "Deleted in Messages", core.MirrorActorSystem)
			case "decided", "dismissed":
				syncMirroredHumanMessage(id)
			}
			fail.Write(w)
			return
		}
	case strings.HasPrefix(q.Source, db.GroupTaskQuestionSourceApproval):
		id := strings.TrimPrefix(q.Source, db.GroupTaskQuestionSourceApproval)
		if strings.TrimSpace(text) != "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "an access request takes a pick, no text")
			return
		}
		if fail := answerApprovalFromBoard(id, key); fail != nil {
			fail.Write(w)
			return
		}
	default:
		writeError(w, http.StatusConflict, "invalid_source", "unknown source "+q.Source)
		return
	}
	setAuditDetail(r, fmt.Sprintf("answered Q%d on %s via %s", q.N, t.ID, q.Source))
	out, err := db.GetGroupTask(t.ID)
	if err != nil {
		writeTaskboardError(w, err)
		return
	}
	writeTaskboardTask(w, r, http.StatusOK, g, out)
}

// dismissMirroredQuestion dismisses the decision in Messages that q mirrors,
// which closes q. An access request is denied, not dismissed.
func dismissMirroredQuestion(w http.ResponseWriter, r *http.Request, g *db.AgentGroup, t *db.GroupTask, q *db.GroupTaskQuestion, why string) {
	id, err := strconv.ParseInt(strings.TrimPrefix(q.Source, db.GroupTaskQuestionSourceNotify), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "an access request is allowed or denied, not dismissed")
		return
	}
	why = strings.TrimSpace(why)
	if len(why) > core.MaxDismissReasonLen {
		writeError(w, http.StatusBadRequest, "invalid_arg", "the reason is too long")
		return
	}
	results, dismissed := dismissDecisions([]int64{id}, db.HumanDismissedByOperator, why, nil)
	if len(dismissed) == 0 {
		if results[0].Code == "not_found" {
			humanMessagesEnded([]int64{id}, "Deleted in Messages", core.MirrorActorSystem)
		} else {
			syncMirroredHumanMessage(id)
		}
		writeError(w, http.StatusConflict, results[0].Code, results[0].Error)
		return
	}
	nudgeDismissedDecisions(dismissed, why)
	setAuditDetail(r, fmt.Sprintf("dismissed Q%d on %s via %s", q.N, t.ID, q.Source))
	out, err := db.GetGroupTask(t.ID)
	if err != nil {
		writeTaskboardError(w, err)
		return
	}
	writeTaskboardTask(w, r, http.StatusOK, g, out)
}

// syncMirroredHumanMessage brings the board's question of notify-human
// message id in line with the message, when it was decided or dismissed
// without the board hearing of it.
func syncMirroredHumanMessage(id int64) {
	m, err := db.GetHumanMessage(id)
	if err != nil || m == nil {
		return
	}
	switch {
	case m.Decision != "":
		for i, o := range m.Options {
			if o == m.Decision {
				humanMessageAnswered(m, i+1, "")
				return
			}
		}
	case !m.DismissedAt.IsZero():
		humanMessagesEnded([]int64{id}, "Dismissed in Messages", core.MirrorActorSystem)
	}
}
