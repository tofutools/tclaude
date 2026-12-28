package taskboard

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tofutools/tclaude/pkg/claude/common/boardopts"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// A task's comments and activity stream (tcl-jipq70, docs/taskboard.md),
// after awb's activity design (db/group_task_comments.go).
//
//	GET    /v1/taskboard/tasks/{id}/activity        the stream, oldest first (taskboard.read)
//	GET    /v1/taskboard/tasks/{id}/comments        the comments (taskboard.read)
//	POST   /v1/taskboard/tasks/{id}/comments        {body, key?}; multipart: a "comment" part and "file" parts
//	PATCH  /v1/taskboard/tasks/{id}/comments/{cid}  {body}: the author's edit
//	DELETE /v1/taskboard/tasks/{id}/comments/{cid}  the author's delete (a tombstone)
//
// Commenting takes taskboard.write, or taskboard.own on one's own group's
// board; editing and deleting take the same and being the comment's author.
// GET …/events answers the same stream (`taskboard history`).

// taskboardChangeView is one field's change on the wire.
type taskboardChangeView struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// taskboardCommentView is a comment on the wire. Body is always its current
// body; a tombstone has none.
type taskboardCommentView struct {
	ID          int64                          `json:"id"`
	Kind        string                         `json:"kind"`
	Body        string                         `json:"body"`
	Key         string                         `json:"key,omitempty"`
	Author      string                         `json:"author"`
	AuthorName  string                         `json:"author_name,omitempty"`
	At          string                         `json:"at"`
	EditedAt    string                         `json:"edited_at,omitempty"`
	DeletedAt   string                         `json:"deleted_at,omitempty"`
	Attachments []core.TaskboardAttachmentView `json:"attachments,omitempty"`
	// Question is a question entry's question, with its state and answer
	// (Body is its context); Answers is the number of the question an
	// answer entry answers (tk_8b2c86f7).
	Question *core.TaskboardQuestionView `json:"question,omitempty"`
	Answers  int                         `json:"answers,omitempty"`
}

// taskboardResourceActions are the change kinds that are an action on a
// resource rather than a field change; an entry names it as its action.
var taskboardResourceActions = map[string]bool{
	db.GroupTaskEventAttached: true, db.GroupTaskEventDetached: true, db.GroupTaskEventRegrouped: true,
	db.GroupTaskEventCloned: true, db.GroupTaskEventAssigned: true, db.GroupTaskEventTaken: true,
	db.GroupTaskEventUnassigned: true, db.GroupTaskEventReleased: true, db.GroupTaskEventReported: true,
	db.GroupTaskEventImported: true, db.GroupTaskEventArchived: true,
}

func commentView(e *db.GroupTaskEvent, files []db.GroupTaskAttachment, labels *taskboardLabeler) *taskboardCommentView {
	v := &taskboardCommentView{ID: e.ID, Kind: e.CommentKind, Body: e.Body, Key: e.ClientKey, Author: e.Actor,
		At: core.Rfc3339(e.At), EditedAt: core.Rfc3339(e.EditedAt), DeletedAt: core.Rfc3339(e.DeletedAt)}
	if name := peerPrincipalName(e.Actor); name != "" {
		v.AuthorName = name
	} else if labels != nil {
		if name := labels.actor(e.Actor); name != e.Actor {
			v.AuthorName = name
		}
	}
	if len(files) > 0 {
		v.Attachments = taskboardAttachmentViews(files)
	}
	return v
}

// taskboardActivityEntries are the task's stream as the wire shows it.
func taskboardActivityEntries(t *db.GroupTask, g *db.AgentGroup) ([]taskboardEventView, error) {
	events, err := db.ListGroupTaskEvents(t.ID)
	if err != nil {
		return nil, err
	}
	files, err := db.ListGroupTaskCommentAttachments(t.ID)
	if err != nil {
		return nil, err
	}
	questions, err := db.ListGroupTaskQuestions([]string{t.ID})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	asked, answers := map[int64]*db.GroupTaskQuestion{}, map[int64]int{}
	for _, q := range questions[t.ID] {
		asked[q.EventID] = q
		if q.AnswerEventID != 0 {
			answers[q.AnswerEventID] = q.N
		}
	}
	labels := newTaskboardLabeler(g)
	for _, e := range events {
		labels.learnEvent(e.Actor, e.Kind, e.Detail)
	}
	out := make([]taskboardEventView, 0, len(events))
	for _, e := range events {
		v := taskboardEventView{ID: e.ID, At: core.Rfc3339(e.At), Actor: e.Actor, Kind: e.Kind, Detail: e.Detail,
			ActorName: labels.actor(e.Actor)}
		if name := peerPrincipalName(e.Actor); name != "" {
			v.ActorName = name
		}
		if text := labels.detail(e.Kind, e.Detail); text != e.Detail {
			v.DetailText = text
		}
		for _, c := range e.Changes {
			v.Changes = append(v.Changes, taskboardChangeView(c))
		}
		if taskboardResourceActions[e.Kind] {
			v.Action = e.Kind
		}
		switch e.Kind {
		case db.GroupTaskEventComment:
			v.Comment = commentView(e, files[e.ID], labels)
			if q := asked[e.ID]; q != nil {
				v.Comment.Question = taskboardQuestionViewOf(t.ID, q, now)
				// The question's title is its entry's detail; the wire
				// carries it on the question.
				v.Detail, v.DetailText = "", ""
			}
			v.Comment.Answers = answers[e.ID]
		case db.GroupTaskEventCommentEdited:
			v.CommentID, v.PreviousBody = e.CommentID, e.Body
		}
		out = append(out, v)
	}
	return out, nil
}

func handleTaskboardActivity(w http.ResponseWriter, _ *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	entries, err := taskboardActivityEntries(t, g)
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	out := map[string]any{"id": t.ID, "group": g.Name, "title": t.Title, "entries": entries, "events": entries}
	// A question task made for a mirrored question: its title is the
	// original's (taskboard_mirror_peer.go redacts it for a linked node).
	if mirrored, _ := db.IsMirroredQuestionTask(t); mirrored {
		out["mirrored"] = true
	}
	core.WriteJSON(w, http.StatusOK, out)
}

func registerTaskboardCommentRoutes(mux *http.ServeMux) {
	for _, route := range taskboardCommentRoutes {
		mux.HandleFunc(route.pattern, route.handler)
	}
}

// taskboardCommentRoutes serve the socket and the dashboard alike.
var taskboardCommentRoutes = []struct {
	pattern string
	handler http.HandlerFunc
}{
	{"GET /v1/taskboard/tasks/{id}/activity", handleTaskboardTask(taskboardReadAccess, handleTaskboardActivity)},
	{"GET /v1/taskboard/tasks/{id}/comments", handleTaskboardTask(taskboardReadAccess, handleTaskboardComments)},
	{"POST /v1/taskboard/tasks/{id}/comments", handleTaskboardTask(taskboardOwnGate, handleTaskboardCommentAdd)},
	{"PATCH /v1/taskboard/tasks/{id}/comments/{cid}", handleTaskboardTask(taskboardOwnGate, handleTaskboardCommentEdit)},
	{"DELETE /v1/taskboard/tasks/{id}/comments/{cid}", handleTaskboardTask(taskboardOwnGate, handleTaskboardCommentDelete)},
}

// requireTaskboardCommenter gates commenting on any task of g's board: the
// operator, a taskboard.write holder, or an active member of g under
// taskboard.own (commenting is not claiming, so any task of its own group's
// board). An explicit deny of own (or its alias) refuses the member; a
// linked node needs write. Both are narrowed by the writer lock.
func requireTaskboardCommenter(w http.ResponseWriter, r *http.Request, g *db.AgentGroup) bool {
	if taskboardOwnOnly(r, g) {
		return requireTaskboardOwn(w, r, g, true)
	}
	return requireTaskboard(w, r, g, true)
}

// validateTaskComment bounds a comment's Markdown: 1..16 KiB of valid UTF-8,
// no control characters but newline and tab.
func validateTaskComment(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", errors.New("a comment needs a body")
	}
	if !utf8.ValidString(body) {
		return "", errors.New("a comment must be valid UTF-8")
	}
	return validateTaskText("a comment", body, db.GroupTaskCommentMaxBytes)
}

func validateTaskCommentKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if len(key) > db.GroupTaskCommentKeyMax {
		return "", fmt.Errorf("a key is at most %d bytes", db.GroupTaskCommentKeyMax)
	}
	for _, r := range key {
		if r <= ' ' || r == 0x7f {
			return "", errors.New("a key has no spaces or control characters")
		}
	}
	return key, nil
}

// writeTaskboardCommentError maps a comment's store error onto the wire.
func writeTaskboardCommentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrGroupTaskCommentNotFound):
		core.WriteError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, db.ErrGroupTaskNotCommentAuthor):
		core.WriteError(w, http.StatusForbidden, "not_author", err.Error())
	default:
		writeTaskboardError(w, err)
	}
}

// writeTaskboardComment answers with the comment. sentTo are those who got it as a message.
func writeTaskboardComment(w http.ResponseWriter, status int, t *db.GroupTask, g *db.AgentGroup, c *db.GroupTaskEvent, sentTo ...string) {
	files, err := db.ListGroupTaskCommentAttachments(t.ID)
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	out := map[string]any{"id": t.ID, "group": g.Name, "comment": commentView(c, files[c.ID], newTaskboardLabeler(g))}
	if len(sentTo) > 0 {
		out["sent_to"] = sentTo
	}
	core.WriteJSON(w, status, out)
}

// GET /v1/taskboard/tasks/{id}/comments
func handleTaskboardComments(w http.ResponseWriter, _ *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	comments, err := db.ListGroupTaskComments(t.ID)
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	files, err := db.ListGroupTaskCommentAttachments(t.ID)
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	labels := newTaskboardLabeler(g)
	for _, c := range comments {
		labels.learnEvent(c.Actor, c.Kind, "")
	}
	questions, err := db.ListGroupTaskQuestions([]string{t.ID})
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	now := time.Now()
	out := make([]*taskboardCommentView, 0, len(comments))
	for _, c := range comments {
		v := commentView(c, files[c.ID], labels)
		for _, q := range questions[t.ID] {
			switch c.ID {
			case q.EventID:
				v.Question = taskboardQuestionViewOf(t.ID, q, now)
			case q.AnswerEventID:
				v.Answers = q.N
			}
		}
		out = append(out, v)
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{"id": t.ID, "group": g.Name, "comments": out})
}

// POST /v1/taskboard/tasks/{id}/comments
func handleTaskboardCommentAdd(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	if !requireTaskboardCommenter(w, r, g) {
		return
	}
	var body struct {
		Body string `json:"body"`
		Key  string `json:"key"`
	}
	files, ok := decodeTaskboardRequest(w, r, &body)
	if !ok {
		return
	}
	text, err := validateTaskComment(body.Body)
	var key string
	if err == nil {
		key, err = validateTaskCommentKey(body.Key)
	}
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	actor := taskboardCommentAuthor(r)
	atts, ok := storeTaskUploadsOrFail(w, files, actor)
	if !ok {
		return
	}
	c, created, err := db.AddGroupTaskComment(db.NewGroupTaskComment{TaskID: t.ID, Actor: actor, Body: text, Key: key, Attachments: atts})
	if err != nil {
		writeTaskboardCommentError(w, err)
		return
	}
	status := http.StatusOK
	var sentTo []string
	if created {
		status = http.StatusCreated
		need.Audit.Detail(r, fmt.Sprintf("commented on %s (#%d)", t.ID, c.ID))
		sentTo = mailTaskboardComment(r, g, t, c)
	}
	if taskboardPeerAuthor(r) != "" {
		sentTo = nil // who owns a group isn't a linked machine's to know
	}
	writeTaskboardComment(w, status, t, g, c, sentTo...)
}

// taskboardCommentOf resolves {cid}, writing the 404 itself.
func taskboardCommentOf(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("cid")
	cid, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || cid <= 0 {
		core.WriteError(w, http.StatusNotFound, "not_found", "no such comment "+core.GuideText(raw, 20))
		return 0, false
	}
	return cid, true
}

// PATCH /v1/taskboard/tasks/{id}/comments/{cid} {body}
func handleTaskboardCommentEdit(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	cid, ok := taskboardCommentOf(w, r)
	if !ok || !requireTaskboardCommenter(w, r, g) {
		return
	}
	var body struct {
		Body string `json:"body"`
	}
	if !decodeTaskboardBody(w, r, &body) {
		return
	}
	text, err := validateTaskComment(body.Body)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	c, err := db.EditGroupTaskComment(t.ID, cid, taskboardCommentAuthor(r), text)
	if err != nil {
		writeTaskboardCommentError(w, err)
		return
	}
	need.Audit.Detail(r, fmt.Sprintf("edited comment #%d on %s", cid, t.ID))
	writeTaskboardComment(w, http.StatusOK, t, g, c)
}

// DELETE /v1/taskboard/tasks/{id}/comments/{cid}
func handleTaskboardCommentDelete(w http.ResponseWriter, r *http.Request, t *db.GroupTask, g *db.AgentGroup) {
	cid, ok := taskboardCommentOf(w, r)
	if !ok || !requireTaskboardCommenter(w, r, g) {
		return
	}
	c, err := db.DeleteGroupTaskComment(t.ID, cid, taskboardCommentAuthor(r))
	if err != nil {
		writeTaskboardCommentError(w, err)
		return
	}
	need.Audit.Detail(r, fmt.Sprintf("deleted comment #%d on %s", cid, t.ID))
	writeTaskboardComment(w, http.StatusOK, t, g, c)
}

// mailTaskboardComment tells the task's assignee of someone else's comment,
// and its creator too when that is an agent other than the commenter and
// the assignee, as the board sends comment messages (by default to both).
// On a task the operator holds, the assignee's copy goes to the agent that
// asked the operator (its assigner). It returns the names of those who got it.
func mailTaskboardComment(r *http.Request, g *db.AgentGroup, t *db.GroupTask, c *db.GroupTaskEvent) []string {
	n := newTaskboardNotice(r, g, t, boardopts.EventComment)
	if !n.event.Enabled.Value {
		return nil
	}
	by := taskboardCallerName(r)
	var b strings.Builder
	if author := taskboardPeerAuthor(r); author != "" {
		b.WriteString(core.PeerFollowUpBanner(author))
	}
	fmt.Fprintf(&b, "%s commented on task %s %q in %s:\n\n%s\n\n", by, t.ID, t.Title, g.Name, c.Body)
	if files, err := db.ListGroupTaskCommentAttachments(t.ID); err == nil && len(files[c.ID]) > 0 {
		names := make([]string, 0, len(files[c.ID]))
		for _, f := range files[c.ID] {
			names = append(names, f.Name)
		}
		fmt.Fprintf(&b, "Files: %s (tclaude agent taskboard comment ls %s --save <dir>)\n", strings.Join(names, ", "), t.ID)
	}
	fmt.Fprintf(&b, "Reply: tclaude agent taskboard comment add %s \"…\"\nThe whole stream: tclaude agent taskboard activity %s\n", t.ID, t.ID)
	subject, body := taskboardSubject(g, t, "comment by "+by), taskboardLinked(g, t, b.String())
	mail := func(recipient, id string) {
		if conv := activeTaskboardAgentConv(id); conv != "" { // a retired one reads no mail
			n.mail(recipient, id, conv, subject, body)
		}
	}
	if t.AssigneeID != "" && t.AssigneeID != db.OperatorAssignee {
		mail(boardopts.RecipientAssignee, t.AssigneeID)
	}
	if creator, ok := strings.CutPrefix(t.CreatedBy, "agent:"); ok {
		mail(boardopts.RecipientCreator, creator)
	}
	// An operator task's comments (the operator's answer, say) reach the
	// agent that asked.
	if asker, ok := strings.CutPrefix(t.AssignedBy, "agent:"); ok && t.AssigneeID == db.OperatorAssignee {
		mail(boardopts.RecipientAssignee, asker)
	}
	n.others("comment by "+by, body, boardopts.RecipientAssignee, boardopts.RecipientCreator)
	return n.sent
}
