package processes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/executor"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/store"
	"github.com/tofutools/tclaude/pkg/claude/process/strictjson"
)

// Amending a run (tk_e2fa2bd0 3c). A run gets its own copy of its template,
// changed only where the run has not been yet (engine.Amend). Someone with
// process.runs.manage or process.templates.manage applies an amendment at
// once; the run's overseer proposes one, and the operator applies or
// rejects it from a card that carries the diff. An amendment formed against
// a run that has moved on since is refused: it was checked against a
// frontier the run has left.

const (
	processChoiceApplyAmendment  = "Apply amendment"
	processChoiceRejectAmendment = "Reject"
)

type processRunAmendRequest struct {
	// Template is the amended template as JSON, or YAML the run's copy as
	// printed (one of the two).
	Template json.RawMessage `json:"template,omitempty"`
	YAML     string          `json:"yaml,omitempty"`
	// Edit is the graph editor's model of the copy (template without next,
	// edges, layout), as GET …/template's editView gives it.
	Edit *processTemplateEditView `json:"edit,omitempty"`
	Note string                   `json:"note,omitempty"`
	// DryRun checks the amendment and says what it changes, storing nothing.
	DryRun bool `json:"dryRun,omitempty"`
	// BaseStateVersion, when set, is the run state the amender read the
	// copy at (GET …/template's stateVersion): a run that moved on since
	// refuses it, so an edit begun before another amendment cannot undo it.
	BaseStateVersion int64 `json:"baseStateVersion,omitempty"`
}

// MaxProcessAmendYAMLBytes bounds an amendment sent as YAML.
const MaxProcessAmendYAMLBytes = 1 << 20

func (request processRunAmendRequest) template() (*model.Template, error) {
	given := 0
	for _, set := range []bool{len(request.Template) > 0, request.YAML != "", request.Edit != nil} {
		if set {
			given++
		}
	}
	if given != 1 {
		return nil, errors.New("send the amended template as template (JSON), yaml or edit, one of them")
	}
	if request.Edit != nil {
		if request.Edit.Template == nil || request.Edit.Edges == nil {
			return nil, errors.New("edit needs its template and edges")
		}
		request.Edit.layoutPresent = request.Edit.Layout != nil
		parsed, err := parseProcessEditView(request.Edit)
		if err != nil {
			return nil, err
		}
		if errs := parsed.Diagnostics.Errors(); len(errs) > 0 {
			return nil, fmt.Errorf("the amended template does not validate: %s", errs[0].Message)
		}
		return parsed.Template, nil
	}
	if request.YAML != "" {
		if len(request.YAML) > MaxProcessAmendYAMLBytes {
			return nil, errors.New("yaml is too large")
		}
		parsed, err := model.ParseAuthoring([]byte(request.YAML))
		if err != nil {
			return nil, err
		}
		if errs := parsed.Diagnostics.Errors(); len(errs) > 0 {
			return nil, fmt.Errorf("the amended template does not validate: %s", errs[0].Message)
		}
		return parsed.Template, nil
	}
	var amended model.Template
	if err := strictjson.Decode(request.Template, &amended); err != nil {
		return nil, err
	}
	return &amended, nil
}

// processRunAmendmentView is one amendment as the run view and API show it.
type processRunAmendmentView struct {
	ID               int64               `json:"id"`
	State            string              `json:"state"`
	ProposedBy       string              `json:"proposedBy"`
	ProposedName     string              `json:"proposedName,omitempty"`
	Note             string              `json:"note,omitempty"`
	Summary          engine.AmendSummary `json:"summary"`
	MessageID        int64               `json:"messageId,omitempty"`
	DecidedBy        string              `json:"decidedBy,omitempty"`
	DecidedName      string              `json:"decidedName,omitempty"`
	DecisionNote     string              `json:"decisionNote,omitempty"`
	SavedTemplateRef string              `json:"savedTemplateRef,omitempty"`
	CreatedAt        string              `json:"createdAt"`
	DecidedAt        string              `json:"decidedAt,omitempty"`
	// Outdated marks a proposal the run has moved on from since: applying it
	// would be refused, so it has to be proposed again.
	Outdated bool `json:"outdated,omitempty"`
	// Saveable marks the run's latest applied amendment while it is not yet
	// saved back to its template (process.templates.manage).
	Saveable bool `json:"saveable,omitempty"`
}

func processRunAmendmentViewOf(a db.ProcessRunAmendment) processRunAmendmentView {
	v := processRunAmendmentView{
		ID: a.ID, State: a.State, ProposedBy: a.ProposedBy, ProposedName: processActorName(a.ProposedBy),
		Note: a.Note, MessageID: a.HumanMessageID, DecidedBy: a.DecidedBy, DecisionNote: a.DecisionNote,
		SavedTemplateRef: a.SavedTemplateRef, CreatedAt: a.CreatedAt.UTC().Format(timeRFC3339),
	}
	_ = json.Unmarshal(a.SummaryJSON, &v.Summary)
	if a.DecidedBy != "" {
		v.DecidedName = processActorName(a.DecidedBy)
	}
	if !a.DecidedAt.IsZero() {
		v.DecidedAt = a.DecidedAt.UTC().Format(timeRFC3339)
	}
	return v
}

const timeRFC3339 = "2006-01-02T15:04:05Z07:00"

// processRunAmendmentViews are a run's amendments for its view, newest first;
// stateVersion is the run's, to tell which proposals it has moved on from.
func processRunAmendmentViews(runID string, stateVersion int64) []processRunAmendmentView {
	rows, err := db.ListProcessRunAmendments(runID)
	if err != nil {
		return nil
	}
	out := make([]processRunAmendmentView, 0, len(rows))
	latestSeen := false
	for _, a := range rows {
		v := processRunAmendmentViewOf(a)
		v.Outdated = a.State == db.ProcessAmendmentProposed && a.BaseStateVersion != stateVersion
		if a.State == db.ProcessAmendmentApplied && !latestSeen {
			latestSeen = true
			v.Saveable = a.SavedTemplateRef == ""
		}
		out = append(out, v)
	}
	return out
}

// processAmendSummaryText says an amendment's change in one line.
func processAmendSummaryText(s engine.AmendSummary) string {
	var parts []string
	add := func(label string, ids []string) {
		if len(ids) > 0 {
			parts = append(parts, label+" "+strings.Join(ids, ", "))
		}
	}
	add("adds", s.Added)
	add("removes", s.Removed)
	add("changes", s.Changed)
	add("reroutes", s.Rerouted)
	if s.Settings {
		parts = append(parts, "changes template settings")
	}
	if len(parts) == 0 {
		return "changes nothing"
	}
	return strings.Join(parts, "; ")
}

// processAmendDirect reports whether the caller applies an amendment at once:
// the operator, or an agent holding process.runs.manage or
// process.templates.manage. An overseer without them proposes.
func processAmendDirect(r *http.Request) bool {
	conv := need.Who.AgentConv(r)
	if conv == "" {
		return false
	}
	return need.Rights.Stands(conv, core.PermProcessRunsManage) ||
		need.Rights.Stands(conv, core.PermProcessTemplatesManage)
}

func handleProcessRunAmend(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	var caller string
	direct := processAmendDirect(r)
	if conv := need.Who.AgentConv(r); direct && conv != "" && !need.Who.ForMachine(r) {
		// process.runs.manage or process.templates.manage: applies at once.
		caller = conv
	} else if !direct && conv != "" && !need.Who.ForMachine(r) && processRunIsOverseer(runID, core.PeerAgentID(conv)) {
		caller = conv
	} else {
		var ok bool
		if caller, ok = need.Rights.Require(w, r, core.PermProcessRunsManage, processseam.About{}); !ok {
			return
		}
		direct = true
	}
	var request processRunAmendRequest
	// A whole template rides along: the editor's body limit, not a run
	// request's.
	if err := decodeProcessAmendRequest(w, r, &request); err != nil {
		core.WriteError(w, http.StatusBadRequest, "process_run_request", err.Error())
		return
	}
	if err := executor.ValidateAgentReportNote(request.Note); err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return
	}
	amended, err := request.template()
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "template: "+err.Error())
		return
	}
	actor, err := processOversightActorOf(r, caller)
	if err != nil {
		core.WriteError(w, http.StatusForbidden, "process_run_actor", err.Error())
		return
	}
	need.Audit.Detail(r, "run: "+runID+", amend")
	run, err := executor.LoadRun(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	if request.BaseStateVersion != 0 && request.BaseStateVersion != run.StateVersion() {
		core.WriteError(w, http.StatusConflict, "process_amendment_stale",
			"the run moved on since you opened its copy; open it again and redo the change")
		return
	}
	_, definition, summary, err := executor.PlanAmendment(run, amended)
	if err != nil {
		writeProcessAmendError(w, err)
		return
	}
	if request.DryRun {
		need.Audit.NothingDone(r)
		writeProcessJSON(w, http.StatusOK, map[string]any{"summary": summary, "direct": direct})
		return
	}
	appliedBy := actor
	if direct {
		approved, ok := need.Rights.MayAmend(w, r, caller, runID, definition, summary)
		if !ok {
			return
		}
		if approved {
			// As when the operator applies a proposal.
			appliedBy = core.ProcessOwnerOperator
		}
	}
	snapshot, _ := json.Marshal(amended)
	summaryJSON, _ := json.Marshal(summary)
	id, err := db.InsertProcessRunAmendment(db.ProcessRunAmendment{
		RunID: runID, ProposedBy: actor, Note: strings.TrimSpace(request.Note),
		BaseStateVersion: run.StateVersion(), TemplateJSON: snapshot, SummaryJSON: summaryJSON,
	})
	if errors.Is(err, db.ErrProcessAmendmentLimit) {
		core.WriteError(w, http.StatusConflict, "process_amendment_limit", err.Error())
		return
	} else if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if direct {
		if err := applyProcessRunAmendment(runID, id, appliedBy); err != nil {
			// Nothing will decide it later: it has no card.
			_ = db.DecideProcessRunAmendment(runID, id, db.ProcessAmendmentStale, actor, err.Error())
			writeProcessAmendError(w, err)
			return
		}
		if err := db.MarkProcessRunChanged(runID, need.Who.ChangeBy(r)); err != nil {
			slog.Warn("process amend: keep who changed the run", "run", runID, "error", err)
		}
	} else if err := postProcessAmendmentCard(runID, id); err != nil {
		slog.Warn("process amend: card failed", "run", runID, "amendment", id, "error", err)
	}
	a, _ := db.GetProcessRunAmendment(runID, id)
	view, err := loadProcessRunView(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	status := http.StatusAccepted
	if !direct {
		status = http.StatusCreated
	}
	writeProcessJSON(w, status, map[string]any{"amendment": processRunAmendmentViewOf(a), "run": view})
}

// applyProcessRunAmendment applies a stored proposal through the run's owner.
// A run that moved on since leaves the proposal stale.
func applyProcessRunAmendment(runID string, id int64, actor string) error {
	a, err := db.GetProcessRunAmendment(runID, id)
	if err != nil {
		return err
	}
	if a.State != db.ProcessAmendmentProposed {
		return fmt.Errorf("%w: it is %s", db.ErrProcessAmendmentDecided, a.State)
	}
	var amended model.Template
	if err := strictjson.Decode(a.TemplateJSON, &amended); err != nil {
		return err
	}
	_, err = processRuns.submit(runID, actor, processRunInput{amend: &executor.AmendInput{
		AmendmentID: id, BaseStateVersion: a.BaseStateVersion, Template: &amended, Note: a.Note,
	}})
	if err != nil {
		if errors.Is(err, executor.ErrAmendmentStale) || errors.Is(err, engine.ErrAmendmentRefused) {
			if derr := db.DecideProcessRunAmendment(runID, id, db.ProcessAmendmentStale, actor, err.Error()); derr != nil {
				slog.Warn("process amend: mark stale", "run", runID, "amendment", id, "error", derr)
			}
		}
		return err
	}
	processTemplateOversightCache.Delete(runID)
	kickProcessAgentDispatch(runID)
	return nil
}

func writeProcessAmendError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, executor.ErrAmendmentStale):
		core.WriteError(w, http.StatusConflict, "process_amendment_stale", err.Error())
	case errors.Is(err, engine.ErrAmendmentRefused):
		core.WriteError(w, http.StatusUnprocessableEntity, "process_amendment_refused", err.Error())
	case errors.Is(err, db.ErrProcessAmendmentDecided):
		core.WriteError(w, http.StatusConflict, "process_amendment_decided", err.Error())
	default:
		writeProcessRuntimeError(w, err)
	}
}

// postProcessAmendmentCard puts a proposal to the operator, with what it
// changes, so it can be decided without opening the editor.
func postProcessAmendmentCard(runID string, id int64) error {
	a, err := db.GetProcessRunAmendment(runID, id)
	if err != nil {
		return err
	}
	view, err := loadProcessRunView(runID)
	if err != nil {
		return err
	}
	var summary engine.AmendSummary
	_ = json.Unmarshal(a.SummaryJSON, &summary)
	var b strings.Builder
	fmt.Fprintf(&b, "%s proposes amending run %s", processActorName(a.ProposedBy), runID)
	if view.TemplateRef != "" {
		fmt.Fprintf(&b, " (%s)", core.ProcessRunTemplateID(view.TemplateRef))
	}
	b.WriteString(". Only this run changes; the template stays as it is.\n\n")
	line := func(label string, ids []string) {
		if len(ids) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", label, strings.Join(ids, ", "))
		}
	}
	line("Steps added", summary.Added)
	line("Steps removed", summary.Removed)
	line("Steps changed", summary.Changed)
	line("Steps rerouted", summary.Rerouted)
	if summary.Settings {
		b.WriteString("Template settings changed\n")
	}
	if says := need.Rights.SayWorkers(a, summary); says != "" {
		fmt.Fprintf(&b, "\n%s\n", says)
	}
	if a.Note != "" {
		fmt.Fprintf(&b, "\nWhy: %s\n", sanitizeProcessText(a.Note))
	}
	b.WriteString("\nIf the run moves on before you decide, applying it is refused and it has to be proposed again.")
	m := &db.HumanMessage{
		FromTitle: "Process oversight", GroupName: view.Scope.Group,
		Subject:      fmt.Sprintf("Amendment to %s: %s", runID, processAmendSummaryText(summary)),
		Body:         b.String(),
		ProcessRunID: runID,
		Options:      []string{processChoiceApplyAmendment, processChoiceRejectAmendment},
		Recommended:  1,
	}
	msgID, err := db.InsertHumanMessage(m)
	if err != nil {
		return err
	}
	if err := db.SetProcessRunAmendmentMessage(id, msgID); err != nil {
		return err
	}
	need.Mail.Offer(m, view.Scope.Group)
	need.Mail.Mirror(msgID)
	return nil
}

// answerProcessAmendmentCard carries out the operator's pick on a proposal.
func answerProcessAmendmentCard(orig *db.HumanMessage, a db.ProcessRunAmendment, decision string, body core.HumanMessageReply) (map[string]any, *core.HumanReplyFailure) {
	if decision != processChoiceApplyAmendment && decision != processChoiceRejectAmendment {
		return nil, core.ReplyFail(http.StatusBadRequest, "invalid_arg", "pick Apply amendment or Reject")
	}
	if a.State != db.ProcessAmendmentProposed {
		return nil, core.ReplyFail(http.StatusConflict, "decided", "this amendment is already "+a.State)
	}
	claimed, err := db.DecideHumanMessage(orig.ID, decision)
	if err != nil {
		return nil, core.ReplyFail(http.StatusInternalServerError, "io", "record decision: "+err.Error())
	}
	if !claimed {
		return nil, core.ReplyFail(http.StatusConflict, "decided", "this decision has already been answered or dismissed")
	}
	settled := func() {
		if _, err := db.MarkHumanMessageRead(orig.ID); err != nil {
			slog.Warn("process amend: mark card read", "id", orig.ID, "error", err)
		}
		need.Mail.Answered(orig, body.Choice, body.Body)
	}
	outcome := "rejected"
	if decision == processChoiceRejectAmendment {
		if err := db.DecideProcessRunAmendment(a.RunID, a.ID, db.ProcessAmendmentRejected, core.ProcessOwnerOperator, body.Body); err != nil {
			return nil, core.ReplyFail(http.StatusConflict, "decided", err.Error())
		}
	} else {
		if err := applyProcessRunAmendment(a.RunID, a.ID, core.ProcessOwnerOperator); err != nil {
			if !errors.Is(err, executor.ErrAmendmentStale) && !errors.Is(err, engine.ErrAmendmentRefused) {
				// A passing failure: the proposal stays, so give its card back.
				if uerr := db.UndecideHumanMessage(orig.ID); uerr != nil {
					slog.Warn("process amend: release a failed pick", "id", orig.ID, "error", uerr)
				}
				return nil, core.ReplyFail(http.StatusConflict, "process_amendment", err.Error())
			}
			settled()
			tellProcessAmendmentProposer(a, "could not be applied: "+err.Error())
			if errors.Is(err, executor.ErrAmendmentStale) {
				return nil, core.ReplyFail(http.StatusConflict, "process_amendment_stale",
					"the run moved on since this amendment was proposed; it was not applied and has to be proposed again")
			}
			return nil, core.ReplyFail(http.StatusConflict, "process_amendment", err.Error())
		}
		if err := db.MarkProcessRunChanged(a.RunID, db.ChangeBy{Operator: true}); err != nil {
			slog.Warn("process amend: keep who changed the run", "run", a.RunID, "error", err)
		}
		outcome = "applied"
	}
	settled()
	tellProcessAmendmentProposer(a, outcome+" by the operator")
	return map[string]any{"resolved": true, "run_id": a.RunID, "amendment": a.ID, "decision": decision}, nil
}

// tellProcessAmendmentProposer mails an agent that proposed an amendment
// what became of it.
func tellProcessAmendmentProposer(a db.ProcessRunAmendment, what string) {
	agentID, ok := strings.CutPrefix(a.ProposedBy, "agent:")
	if !ok {
		return
	}
	conv, _ := db.CurrentConvForAgent(agentID)
	if conv == "" {
		return
	}
	if _, err := need.Mail.Queue(&db.AgentMessage{
		ToConv: conv, ToRecipients: []string{conv},
		Subject: fmt.Sprintf("[process] amendment #%d to %s %s", a.ID, a.RunID, strings.SplitN(what, ":", 2)[0]),
		Body:    fmt.Sprintf("Your amendment #%d to run %s was %s.\n", a.ID, a.RunID, sanitizeProcessText(what)),
	}); err != nil {
		slog.Warn("process amend: proposer mail failed", "run", a.RunID, "amendment", a.ID, "error", err)
	}
}

// handleProcessRunAmendments lists a run's amendments, newest first.
func handleProcessRunAmendments(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	if _, ok := need.Rights.RequireRunRead(w, r, runID); !ok {
		return
	}
	record, err := db.GetProcessRun(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"amendments": processRunAmendmentViews(runID, record.StateVersion)})
}

// handleProcessRunAmendmentTemplate returns the template an amendment
// proposed (or applied), for review and for saving it back.
func handleProcessRunAmendmentTemplate(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	if _, ok := need.Rights.RequireRunRead(w, r, runID); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("amendment"), 10, 64)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "amendment id must be a number")
		return
	}
	a, err := db.GetProcessRunAmendment(runID, id)
	if errors.Is(err, db.ErrProcessAmendmentNotFound) {
		core.WriteError(w, http.StatusNotFound, "not_found", err.Error())
		return
	} else if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"amendment": processRunAmendmentViewOf(a), "template": a.TemplateJSON})
}

// handleProcessRunTemplate returns the run's own template as it stands: the
// starting point for an amendment.
func handleProcessRunTemplate(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	if _, ok := need.Rights.RequireRunRead(w, r, runID); !ok {
		return
	}
	record, err := db.GetProcessRun(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	var tmpl model.Template
	if err := strictjson.Decode(record.TemplateSnapshotJSON, &tmpl); err != nil {
		writeProcessRuntimeError(w, fmt.Errorf("%w: decode template snapshot: %v", executor.ErrInvalidRun, err))
		return
	}
	source, err := yaml.Marshal(&tmpl)
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	// The graph editor's model of the copy: the steps the run has reached
	// are locked, and of those the ones it may still reroute say so.
	edit := &processTemplateEditView{}
	if canonical, err := model.CanonicalYAML(&tmpl); err == nil {
		if parsed, err := model.Parse(canonical); err == nil && parsed.Template != nil {
			semantic := *parsed.Template
			semantic.Layout = nil
			edit = &processTemplateEditView{Template: &semantic, Edges: parsed.Edges, Layout: parsed.Template.Layout}
		}
	}
	// Draw the copy where its template draws its steps, under any layout the
	// copy has of its own.
	if fs, err := store.NewFS(core.ProcessStoreRoot()); err == nil && edit.Template != nil {
		if stored, err := fs.GetTemplate(r.Context(), record.TemplateRef); err == nil {
			edit.Layout = mergeProcessLayout(stored.Layout, edit.Layout, edit.Template.Nodes)
		}
	}
	var reached, reroutable map[string]bool
	if run, err := executor.LoadRun(runID); err == nil {
		reached, reroutable = run.AmendableSteps()
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{
		"template": record.TemplateSnapshotJSON, "yaml": string(source), "stateVersion": record.StateVersion,
		"canAmendDirectly": processAmendDirect(r) || need.Who.AgentConv(r) == "",
		"editView":         edit,
		"reached":          sortedKeys(reached),
		"reroutable":       sortedKeys(reroutable),
	})
}

// handleProcessRunAmendmentSaveBack saves an applied amendment's copy as its
// template's next version (process.templates.manage), so later runs start
// from it. Only the run's latest applied amendment is saved, and only while
// the template is still at the version the run started from: a template
// edited since would otherwise lose those edits.
func handleProcessRunAmendmentSaveBack(w http.ResponseWriter, r *http.Request) {
	caller, ok := need.Rights.Require(w, r, core.PermProcessTemplatesManage, processseam.About{})
	if !ok {
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	id, err := strconv.ParseInt(r.PathValue("amendment"), 10, 64)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "amendment id must be a number")
		return
	}
	actor, err := processRequestActor(r, caller)
	if err != nil {
		core.WriteError(w, http.StatusForbidden, "auth", err.Error())
		return
	}
	need.Audit.Detail(r, fmt.Sprintf("run: %s, save amendment #%d back to its template", runID, id))
	record, err := db.GetProcessRun(runID)
	if err != nil {
		writeProcessRuntimeError(w, err)
		return
	}
	amendments, err := db.ListProcessRunAmendments(runID)
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	var latest *db.ProcessRunAmendment
	for i := range amendments {
		if amendments[i].State == db.ProcessAmendmentApplied {
			latest = &amendments[i]
			break
		}
	}
	switch {
	case latest == nil:
		core.WriteError(w, http.StatusConflict, "process_amendment_not_applied", "this run has no applied amendment to save back")
		return
	case latest.ID != id:
		core.WriteError(w, http.StatusConflict, "process_amendment_superseded",
			fmt.Sprintf("amendment #%d is not this run's latest; save back #%d, which includes it", id, latest.ID))
		return
	case latest.SavedTemplateRef != "":
		core.WriteError(w, http.StatusConflict, "process_amendment_saved", "already saved back as "+latest.SavedTemplateRef)
		return
	}
	var tmpl model.Template
	if err := strictjson.Decode(latest.TemplateJSON, &tmpl); err != nil {
		writeProcessRuntimeError(w, fmt.Errorf("%w: decode amendment template: %v", executor.ErrInvalidRun, err))
		return
	}
	// The operator's lock on the template holds here as on any template save.
	if need.Rights.RefuseLocked(w, r, core.ResourceKindProcess, tmpl.ID, "process template "+tmpl.ID) {
		return
	}
	fs, err := store.NewFS(core.ProcessStoreRoot())
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_store", err.Error())
		return
	}
	head, err := fs.GetTemplateHeadGeneration(r.Context(), tmpl.ID)
	if errors.Is(err, store.ErrNotFound) {
		core.WriteError(w, http.StatusNotFound, "not_found", "the run's template is no longer saved")
		return
	} else if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_store", err.Error())
		return
	}
	if head.Ref != record.TemplateRef {
		core.WriteError(w, http.StatusConflict, "process_template_moved",
			"the template was changed since this run started; open it in the editor and carry the amendment over by hand")
		return
	}
	// A run's snapshot carries no layout of its own: keep where the template
	// drew its steps, unless the amendment placed them.
	if current, err := fs.GetTemplate(r.Context(), head.Ref); err == nil {
		tmpl.Layout = mergeProcessLayout(current.Layout, tmpl.Layout, tmpl.Nodes)
	}
	commit, err := fs.PutTemplateEditorSourceAttributed(r.Context(), &tmpl, head.SourceHash, actor)
	var conflict *store.TemplateSourceConflictError
	if errors.As(err, &conflict) {
		core.WriteError(w, http.StatusConflict, "process_template_moved", "the template was changed while saving; try again")
		return
	} else if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_template_store", err.Error())
		return
	}
	if err := db.SetProcessRunAmendmentSaved(runID, id, commit.Ref); err != nil {
		slog.Warn("process amend: record save-back", "run", runID, "amendment", id, "error", err)
	}
	a, _ := db.GetProcessRunAmendment(runID, id)
	writeProcessJSON(w, http.StatusOK, map[string]any{"amendment": processRunAmendmentViewOf(a), "ref": commit.Ref})
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func decodeProcessAmendRequest(w http.ResponseWriter, r *http.Request, dst *processRunAmendRequest) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxProcessEditBody+64<<10))
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return strictjson.Decode(data, dst)
}

// mergeProcessLayout lays own over base: own's positions, direction and edge
// metadata win, and base fills in for the steps own does not place, as long
// as the step is still there.
func mergeProcessLayout(base, own *model.Layout, nodes map[string]model.Node) *model.Layout {
	if base == nil {
		return own
	}
	out := &model.Layout{}
	if own != nil {
		out.Direction = own.Direction
		out.Nodes = maps.Clone(own.Nodes)
		out.Edges = maps.Clone(own.Edges)
	}
	if out.Direction == "" {
		out.Direction = base.Direction
	}
	present := func(key string) bool {
		_, ok := nodes[strings.SplitN(key, "/", 2)[0]]
		return ok
	}
	for key, pos := range base.Nodes {
		if _, set := out.Nodes[key]; !set && present(key) {
			if out.Nodes == nil {
				out.Nodes = map[string]model.LayoutNode{}
			}
			out.Nodes[key] = pos
		}
	}
	for from, edges := range base.Edges {
		if _, set := out.Edges[from]; !set && present(from) {
			if out.Edges == nil {
				out.Edges = map[string]map[string]model.LayoutEdge{}
			}
			out.Edges[from] = edges
		}
	}
	if out.Direction == "" && len(out.Nodes) == 0 && len(out.Edges) == 0 {
		return nil
	}
	return out
}
