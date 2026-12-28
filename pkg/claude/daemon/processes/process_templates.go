package processes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/store"
)

const maxProcessEditBody = model.MaxProcessTemplateSourceBytes

type processTemplateVersionView struct {
	Ref          string         `json:"ref"`
	SemanticHash string         `json:"semanticHash"`
	SourceHash   string         `json:"sourceHash"`
	StoredAt     time.Time      `json:"storedAt"`
	Actor        store.ActorRef `json:"actor,omitempty"`
	AuthoredAt   *time.Time     `json:"authoredAt,omitempty"`
}

type processTemplateListView struct {
	ID            string                       `json:"id"`
	Name          string                       `json:"name,omitempty"`
	Description   string                       `json:"description,omitempty"`
	LatestVersion processTemplateVersionView   `json:"latestVersion"`
	VersionCount  int                          `json:"versionCount"`
	Versions      []processTemplateVersionView `json:"versions"`
	// Listed is library metadata: whether the template lists in the library
	// (tcl-8o4rjj). It is never part of the template.
	Listed bool `json:"listed"`
	// Summary says what the current version asks for, so a library listing
	// can describe a template without loading it.
	Summary processTemplateSummaryView `json:"summary"`
	// PinnedGroups names the groups the template is pinned to. Only the human
	// sees it: group names are not every agent's to read.
	PinnedGroups []string `json:"pinnedGroups,omitempty"`
}

// processTemplateSummaryView counts a template's top-level steps: steps is
// every node but start and end, roles the agent roles (or profiles) its
// agent steps ask for, commands its program steps, asks the steps a person
// performs.
type processTemplateSummaryView struct {
	Steps    int      `json:"steps"`
	Roles    []string `json:"roles,omitempty"`
	Commands int      `json:"commands"`
	Asks     int      `json:"asks"`
}

func processTemplateSummary(tmpl *model.Template) processTemplateSummaryView {
	var summary processTemplateSummaryView
	if tmpl == nil {
		return summary
	}
	roles := map[string]bool{}
	for _, node := range tmpl.Nodes {
		if node.Type == model.NodeTypeStart || node.Type == model.NodeTypeEnd {
			continue
		}
		summary.Steps++
		if node.Performer == nil {
			continue
		}
		switch node.Performer.Kind {
		case model.PerformerProgram:
			summary.Commands++
		case model.PerformerHuman:
			summary.Asks++
		case model.PerformerAgent:
			if role := node.Performer.Role; role != "" {
				roles[role] = true
			} else if node.Performer.Profile != "" {
				roles[node.Performer.Profile] = true
			}
		}
	}
	for role := range roles {
		summary.Roles = append(summary.Roles, role)
	}
	slices.Sort(summary.Roles)
	return summary
}

// processTemplateHeadView is the bounded polling shape plus provenance for
// that exact committed generation. Attribution stays optional: legacy or
// hand-written versions may have none, and callers must not infer an identity.
// Ref + SourceHash remain the generation authority.
type processTemplateHeadView struct {
	ID         string         `json:"id"`
	Ref        string         `json:"ref"`
	SourceHash string         `json:"sourceHash"`
	Actor      store.ActorRef `json:"actor,omitempty"`
	AuthoredAt *time.Time     `json:"authoredAt,omitempty"`
}

// processTemplateEditView is the editor's lossless wire model. Template holds
// semantic fields only; layout stays separate because it is authoring metadata
// and deliberately does not contribute to SemanticHash. Edges are normalized
// out of nodes[*].next so a graph editor need not reverse-engineer that shape.
type processTemplateEditView struct {
	Template     *model.Template            `json:"template"`
	Edges        []model.Edge               `json:"edges,omitempty"`
	Layout       *model.Layout              `json:"layout,omitempty"`
	SourceHash   string                     `json:"sourceHash,omitempty"`
	SemanticHash string                     `json:"semanticHash,omitempty"`
	CurrentRef   string                     `json:"currentRef,omitempty"`
	Source       string                     `json:"source,omitempty"`
	Actor        store.ActorRef             `json:"actor,omitempty"`
	AuthoredAt   *time.Time                 `json:"authoredAt,omitempty"`
	Diagnostics  []processEditDiag          `json:"diagnostics,omitempty"`
	Authorship   []store.TemplateAuthorship `json:"authorship,omitempty"`
	// Listed and PinGroup are library and group metadata, never template
	// content (tcl-8o4rjj). On a save, Listed (when present) sets whether the
	// template lists in the library, and PinGroup pins it to that group's
	// saved processes. A read reports Listed.
	Listed   *bool  `json:"listed,omitempty"`
	PinGroup string `json:"pinGroup,omitempty"`
	// AgentsLocked is, on a read, the operator's lock on the template
	// (group_resource_locks.go); a save ignores it.
	AgentsLocked  bool `json:"agentsLocked,omitempty"`
	layoutPresent bool
}

type processEditDiag struct {
	Scope    string         `json:"scope"`
	TargetID string         `json:"targetId,omitempty"`
	Severity model.Severity `json:"severity"`
	Code     string         `json:"code"`
	Message  string         `json:"message"`
	// TemplateRef names the stored template a subprocess-reference
	// diagnostic comes from; the editor offers to open it.
	TemplateRef string `json:"templateRef,omitempty"`
}

type processEditModelError struct{ err error }

func (e *processEditModelError) Error() string { return e.err.Error() }
func (e *processEditModelError) Unwrap() error { return e.err }

type processTemplateStoredValidationError struct {
	diagnostics model.Diagnostics
}

func (e *processTemplateStoredValidationError) Error() string {
	return "stored process template is incompatible with current validation limits"
}

func handleProcessTemplates(w http.ResponseWriter, r *http.Request) {
	// A member without process.templates.read lists the templates pinned to
	// its groups (groups.resources.read), and a scoped resources.read grant
	// the templates its scope reaches.
	reads, limited := need.Rights.Listed(r)
	// An --ask-human caller asks for the whole library, so it gets the popup.
	if !limited || reads == nil || need.Who.AsksOperator(r) {
		limited = false
		if _, ok := need.Rights.Require(w, r, core.PermProcessTemplatesRead, processseam.About{}); !ok {
			return
		}
	}
	fs, err := store.NewFS(core.ProcessStoreRoot())
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_store", err.Error())
		return
	}
	// This endpoint is loaded on an explicit dashboard tab visit, not polled.
	// Its per-template version scans favor a simple durable store layout; add an
	// index if template counts make this observable in real workloads.
	records, err := fs.ListTemplates(r.Context())
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_templates", err.Error())
		return
	}
	// The library lists only listed templates; ?all=1 includes the ones saved
	// to a group without being published.
	unlisted, err := db.ProcessTemplateUnlisted()
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_templates", err.Error())
		return
	}
	includeUnlisted := r.URL.Query().Get("all") == "1"
	var pinned map[string][]string
	if need.Who.Of(r).Kind == processseam.Operator {
		if pinned, err = db.ProcessTemplatePinnedGroups(); err != nil {
			core.WriteError(w, http.StatusInternalServerError, "process_templates", err.Error())
			return
		}
	}
	grouped := make(map[string][]store.TemplateRecord)
	for _, record := range records {
		if unlisted[record.ID] && !includeUnlisted {
			continue
		}
		if limited && !reads(record.ID) {
			continue
		}
		grouped[record.ID] = append(grouped[record.ID], record)
	}
	ids := make([]string, 0, len(grouped))
	for id := range grouped {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	views := make([]processTemplateListView, 0, len(ids))
	for _, id := range ids {
		versions := grouped[id]
		head, headErr := fs.GetTemplateHead(r.Context(), id)
		if headErr != nil {
			core.WriteError(w, http.StatusInternalServerError, "process_template_head", headErr.Error())
			return
		}
		// A writer publishes immutable version content before atomically moving
		// the head pointer. If that happens between the collection snapshot above
		// and this head read, include the newly selected head so latestVersion,
		// versions, and description still describe one internally consistent view.
		headListed := false
		for _, version := range versions {
			if version.Ref == head.Ref {
				headListed = true
				break
			}
		}
		if !headListed {
			versions = append(versions, head)
		}
		slices.SortFunc(versions, compareTemplateRecordsNewest)
		view := processTemplateListView{
			ID:           id,
			Listed:       !unlisted[id],
			VersionCount: len(versions),
			Versions:     make([]processTemplateVersionView, 0, len(versions)),
		}
		for _, record := range versions {
			version, versionErr := processVersionView(r, fs, record)
			if versionErr != nil {
				core.WriteError(w, http.StatusInternalServerError, "process_template", versionErr.Error())
				return
			}
			view.Versions = append(view.Versions, version)
		}
		for _, version := range view.Versions {
			if version.Ref == head.Ref {
				view.LatestVersion = version
				break
			}
		}
		latest, loadErr := fs.GetTemplate(r.Context(), head.Ref)
		if loadErr != nil {
			core.WriteError(w, http.StatusInternalServerError, "process_template", loadErr.Error())
			return
		}
		view.Name = latest.Name
		view.Description = latest.Description
		view.Summary = processTemplateSummary(latest)
		view.PinnedGroups = pinned[id]
		views = append(views, view)
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"templates": views})
}

func handleProcessTemplateHeads(w http.ResponseWriter, r *http.Request) {
	if _, ok := need.Rights.Require(w, r, core.PermProcessTemplatesRead, processseam.About{}); !ok {
		return
	}
	fs, err := store.NewFS(core.ProcessStoreRoot())
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_store", err.Error())
		return
	}
	heads, err := fs.ListTemplateHeads(r.Context())
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_template_heads", err.Error())
		return
	}
	views := make([]processTemplateHeadView, 0, len(heads))
	for _, head := range heads {
		views = append(views, processTemplateHeadView{
			ID: head.ID, Ref: head.Ref, SourceHash: head.SourceHash,
			Actor: head.Actor, AuthoredAt: head.AuthoredAt,
		})
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"heads": views})
}

func handleProcessTemplate(w http.ResponseWriter, r *http.Request) {
	fs, err := store.NewFS(core.ProcessStoreRoot())
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_store", err.Error())
		return
	}
	switch r.Method {
	case http.MethodGet:
		handleProcessTemplateGet(w, r, fs)
	case http.MethodPost:
		handleProcessTemplateSave(w, r, fs)
	case http.MethodDelete:
		handleProcessTemplateDelete(w, r, fs)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		core.WriteError(w, http.StatusMethodNotAllowed, "method", "method not allowed")
	}
}

// handleProcessTemplateDelete removes a template and its whole authoring
// history. The retired runtime has no live references that can block deletion.
func handleProcessTemplateDelete(w http.ResponseWriter, r *http.Request, fs *store.FS) {
	if _, ok := need.Rights.Require(w, r, core.PermProcessTemplatesManage, processseam.About{}); !ok {
		return
	}
	id := r.PathValue("id")
	// Classify a malformed id as client error before it reaches the filesystem,
	// where it would otherwise surface as an apparent store fault.
	if err := store.ValidateTemplateID(id); err != nil {
		core.WriteError(w, http.StatusBadRequest, "process_template_id", err.Error())
		return
	}
	if need.Rights.RefuseLocked(w, r, core.ResourceKindProcess, id, "process template "+id) {
		return
	}
	// ifSourceHash deletes only the version the caller last saw: a draft the
	// dashboard drops when left must not take with it steps an agent saved
	// since (process-draft hygiene). Absent, the delete is unconditional.
	if want := strings.TrimSpace(r.URL.Query().Get("ifSourceHash")); want != "" {
		head, headErr := fs.GetTemplateHeadGeneration(r.Context(), id)
		if errors.Is(headErr, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if headErr != nil {
			core.WriteError(w, http.StatusInternalServerError, "process_template_store", headErr.Error())
			return
		}
		if head.SourceHash != want {
			writeProcessJSON(w, http.StatusConflict, map[string]any{
				"error":             "template head changed since it was opened; not deleted",
				"code":              "process_template_conflict",
				"currentSourceHash": head.SourceHash,
				"currentRef":        head.Ref,
			})
			return
		}
	}
	err := fs.DeleteTemplate(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_template_delete", err.Error())
		return
	}
	if err := db.ForgetProcessTemplate(id); err != nil {
		slog.Warn("process templates: deleted template's pins and listing not removed", "template", id, "error", err)
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func handleProcessTemplateGet(w http.ResponseWriter, r *http.Request, fs *store.FS) {
	if _, ok := need.Rights.RequireTemplate(w, r, r.PathValue("id"), false); !ok {
		return
	}
	version := r.URL.Query().Get("version")
	includeAuthorship := r.URL.Query().Get("authorship") != "omit"
	var exactHead *store.TemplateHead
	var record store.TemplateRecord
	var err error
	if !includeAuthorship && version == "" {
		head, headErr := fs.GetTemplateHeadGeneration(r.Context(), r.PathValue("id"))
		if headErr == nil {
			exactHead = &head
			record = store.TemplateRecord{ID: head.ID, Ref: head.Ref}
		}
		err = headErr
	} else {
		record, err = resolveProcessTemplateVersion(r, fs, r.PathValue("id"), version)
	}
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "process_template_version", err.Error())
		return
	}
	view, err := loadProcessTemplateEditView(r, fs, record.Ref, includeAuthorship)
	var storedValidationErr *processTemplateStoredValidationError
	if errors.As(err, &storedValidationErr) {
		writeProcessJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":       storedValidationErr.Error(),
			"code":        "process_template_invalid",
			"diagnostics": diagnosticsForEditor(storedValidationErr.diagnostics, nil),
		})
		return
	}
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_template", err.Error())
		return
	}
	// The source read and head observation use separate short locks so writers
	// are not blocked while YAML is parsed. Publish attribution only when the
	// returned source still matches the exact observed ref+sourceHash pair.
	if exactHead != nil && view.CurrentRef == exactHead.Ref && view.SourceHash == exactHead.SourceHash {
		view.Actor = exactHead.Actor
		view.AuthoredAt = exactHead.AuthoredAt
	}
	view.AgentsLocked = db.GroupResourceLocked(core.ResourceKindProcess, r.PathValue("id"))
	writeProcessJSON(w, http.StatusOK, view)
}

// handleProcessTemplateCreate mints the id for a brand-new template. Ids are a
// permanent store key embedded in every id@sha256:<hash> ref, so they are
// generated here rather than typed by an operator: a hand-picked id is a
// naming decision that cannot be taken back, and the display name -- which is
// renameable -- is the thing a human should be choosing. A compact lowercase
// hex UUID satisfies the existing id grammar with no validation change.
//
// The authored YAML/CLI path deliberately keeps supplying its own ids: refs are
// content-addressed against them and docs/examples rely on stable names. This
// endpoint is creation-from-the-dashboard only.
func handleProcessTemplateCreate(w http.ResponseWriter, r *http.Request) {
	caller, ok := need.Rights.Require(w, r, core.PermProcessTemplatesManage, processseam.About{})
	if !ok {
		return
	}
	fs, err := store.NewFS(core.ProcessStoreRoot())
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_store", err.Error())
		return
	}
	body, err := decodeProcessEditView(w, r)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "json", err.Error())
		return
	}
	if body.Template == nil {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "template is required")
		return
	}
	if strings.TrimSpace(body.Template.ID) != "" {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg",
			"template ids are generated; omit template.id when creating and POST to /v1/process/templates/{id} to update an existing template")
		return
	}
	if body.SourceHash != "" {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "a new template has no prior version to save against")
		return
	}
	pin, ok := resolveProcessTemplatePin(w, r, body.PinGroup)
	if !ok {
		return
	}
	body.Template.ID = newProcessTemplateID()
	parsed, err := parseProcessEditView(body)
	if err != nil {
		writeProcessEditParseError(w, err)
		return
	}
	if model.PreflightNormalizedGraphCardinality(parsed.Template).HasErrors() ||
		parsed.Diagnostics.HasNormalizedGraphBudgetError() {
		writeProcessJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":       "process template has validation errors; run process-templates validate and fix them before saving",
			"code":        "process_template_invalid",
			"diagnostics": diagnosticsForEditor(parsed.Diagnostics, parsed.Template),
		})
		return
	}
	if err := store.ValidateTemplateID(parsed.Template.ID); err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_template_invalid_id", err.Error())
		return
	}
	actor, err := processRequestActor(r, caller)
	if err != nil {
		core.WriteError(w, http.StatusForbidden, "auth", err.Error())
		return
	}
	// An empty expectation means "must not exist", so a generated id that
	// somehow collided surfaces as a conflict rather than stacking a version
	// onto an unrelated template.
	commit, err := fs.PutTemplateEditorSourceAttributed(r.Context(), parsed.Template, "", actor)
	var conflict *store.TemplateSourceConflictError
	if errors.As(err, &conflict) {
		core.WriteError(w, http.StatusConflict, "process_template_conflict", "generated template id already exists; retry")
		return
	}
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_template_store", err.Error())
		return
	}
	if !applyProcessTemplateMeta(w, parsed.Template.ID, commit.Ref, body.Listed, pin) {
		return
	}
	writeProcessJSON(w, http.StatusCreated, map[string]any{
		"id":           parsed.Template.ID,
		"ref":          commit.Ref,
		"semanticHash": commit.SemanticHash,
		"sourceHash":   commit.SourceHash,
		"actor":        commit.Actor,
		"authoredAt":   commit.AuthoredAt,
		"diagnostics":  diagnosticsForEditor(parsed.Diagnostics, parsed.Template),
	})
}

// newProcessTemplateID returns a compact (dashless) lowercase hex UUID, which
// is already a valid template id under ^[a-z0-9][a-z0-9._-]*$.
func newProcessTemplateID() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}

func handleProcessTemplateSave(w http.ResponseWriter, r *http.Request, fs *store.FS) {
	// A member saves a template pinned to its groups (groups.resources.write
	// in each); a new template, or one pinned nowhere, needs the global slug.
	caller, ok := need.Rights.RequireTemplate(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	body, err := decodeProcessEditView(w, r)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "json", err.Error())
		return
	}
	if body.Template == nil && strings.TrimSpace(body.Source) == "" {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "template or source is required")
		return
	}
	// Membership saves the template's content only: its library listing and
	// its pins stay process.templates.manage's.
	if caller != "" && (body.Listed != nil || strings.TrimSpace(body.PinGroup) != "") &&
		need.Rights.PassedBy(r) != core.PermProcessTemplatesManage {
		if !need.Rights.Allows(r, caller, core.PermProcessTemplatesManage) {
			if _, ok := need.Rights.Require(w, r, core.PermProcessTemplatesManage, processseam.About{}); !ok {
				return
			}
		}
	}
	pin, ok := resolveProcessTemplatePin(w, r, body.PinGroup)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if need.Rights.RefuseLocked(w, r, core.ResourceKindProcess, id, "process template "+id) {
		return
	}
	if body.Template != nil && body.Template.ID == "" {
		// Preserve the dashboard edit-wire convenience: the path supplies an
		// omitted id before canonicalization/validation. Raw YAML is a complete
		// document and must carry its own id.
		body.Template.ID = id
	}
	rawSource := body.Template == nil
	parsed, err := parseProcessEditView(body)
	if err != nil {
		writeProcessEditParseError(w, err)
		return
	}
	cardinalityErrors := model.PreflightNormalizedGraphCardinality(parsed.Template).HasErrors()
	resourceErrors := parsed.Diagnostics.HasNormalizedGraphBudgetError()
	sourceLoss := rawSource && (parsed.Template == nil || parsed.Diagnostics.HasSourceFidelityError())
	if sourceLoss || cardinalityErrors || resourceErrors {
		writeProcessJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":       "process template has validation errors; run process-templates validate and fix them before saving",
			"code":        "process_template_invalid",
			"diagnostics": diagnosticsForEditor(parsed.Diagnostics, parsed.Template),
		})
		return
	}
	body.Template = parsed.Template
	if body.Template.ID != id {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "template.id must match the path id")
		return
	}
	if err := store.ValidateTemplateID(id); err != nil {
		core.WriteError(w, http.StatusUnprocessableEntity, "process_template_invalid_id", err.Error())
		return
	}
	// Validation findings are deliberately advisory for editor and scribe
	// saves. The draft remains serializable and content-addressed, so
	// persisting it lets a human (or a scribe working alongside them) save
	// unfinished multi-step graph edits without the server discarding the work;
	// run eligibility still refuses an invalid template. Only malformed input,
	// raw YAML whose content canonicalization would silently drop, a model
	// CanonicalYAML cannot represent, or a template identity the
	// content-addressed store cannot safely key is blocked.
	actor, err := processRequestActor(r, caller)
	if err != nil {
		core.WriteError(w, http.StatusForbidden, "auth", err.Error())
		return
	}
	commit, err := fs.PutTemplateEditorSourceAttributed(r.Context(), parsed.Template, body.SourceHash, actor)
	var conflict *store.TemplateSourceConflictError
	if errors.As(err, &conflict) {
		writeProcessJSON(w, http.StatusConflict, map[string]any{
			"error":             "template head changed since it was opened",
			"code":              "process_template_conflict",
			"currentSourceHash": conflict.CurrentSourceHash,
			"currentRef":        conflict.CurrentRef,
		})
		return
	}
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "process_template_store", err.Error())
		return
	}
	if !applyProcessTemplateMeta(w, id, commit.Ref, body.Listed, pin) {
		return
	}
	writeProcessJSON(w, http.StatusCreated, map[string]any{
		"ref":          commit.Ref,
		"semanticHash": commit.SemanticHash,
		"sourceHash":   commit.SourceHash,
		"actor":        commit.Actor,
		"authoredAt":   commit.AuthoredAt,
		"diagnostics":  diagnosticsForEditor(parsed.Diagnostics, parsed.Template),
	})
}

func handleProcessValidate(w http.ResponseWriter, r *http.Request) {
	if _, ok := need.Rights.Require(w, r, core.PermProcessTemplatesRead, processseam.About{}); !ok {
		return
	}
	body, err := decodeProcessEditView(w, r)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "json", err.Error())
		return
	}
	if body.Template == nil && strings.TrimSpace(body.Source) == "" {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "template or source is required")
		return
	}
	parsed, err := parseProcessEditView(body)
	if err != nil {
		writeProcessEditParseError(w, err)
		return
	}
	diagnostics := diagnosticsForEditor(parsed.Diagnostics, parsed.Template)
	if !parsed.Diagnostics.HasErrors() {
		if fs, err := store.NewFS(core.ProcessStoreRoot()); err == nil {
			diagnostics = append(diagnostics, templateRefDiagnostics(parsed.Template, processSubprocessResolver(r.Context(), fs))...)
		}
		diagnostics = append(diagnostics, spawnProfileDiagnostics(parsed.Template)...)
		diagnostics = append(diagnostics, sameAsRetiredDiagnostics(parsed.Template)...)
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{
		"sourceHash": parsed.SourceHash, "semanticHash": parsed.SemanticHash,
		"diagnostics": diagnostics,
	})
}

func parseProcessEditView(body *processTemplateEditView) (*model.ParsedTemplate, error) {
	if body == nil {
		return nil, fmt.Errorf("template is required")
	}
	if body.Template == nil {
		if strings.TrimSpace(body.Source) == "" {
			return nil, fmt.Errorf("template or source is required")
		}
		return model.Parse([]byte(body.Source))
	}
	if err := assembleProcessEditModel(body); err != nil {
		return nil, &processEditModelError{err: err}
	}
	edges, cardinalityDiagnostics := model.NormalizeEdgesWithinBudget(body.Template)
	if cardinalityDiagnostics.HasErrors() {
		return &model.ParsedTemplate{
			Template: body.Template, Edges: edges, Diagnostics: cardinalityDiagnostics,
		}, nil
	}
	canonical, err := model.CanonicalYAML(body.Template)
	if err != nil {
		return nil, err
	}
	return model.Parse(canonical)
}

func writeProcessEditParseError(w http.ResponseWriter, err error) {
	var editErr *processEditModelError
	if errors.As(err, &editErr) {
		core.WriteError(w, http.StatusUnprocessableEntity, "process_template_edit_model", editErr.Error())
		return
	}
	core.WriteError(w, http.StatusUnprocessableEntity, "process_template_unserializable", err.Error())
}

func processTemplateAuthor(callerConv string) (store.ActorRef, error) {
	if callerConv == "" {
		return store.ActorRef("human:operator"), nil
	}
	agentID := core.PeerAgentID(callerConv)
	if agentID == "" {
		return "", fmt.Errorf("caller has no stable agent identity")
	}
	return store.ActorRef("agent:" + agentID), nil
}

func decodeProcessEditView(w http.ResponseWriter, r *http.Request) (*processTemplateEditView, error) {
	var body processTemplateEditView
	present, err := decodeProcessEditBody(w, r, &body)
	if err != nil {
		return nil, err
	}
	body.layoutPresent = present
	return &body, nil
}

// decodeProcessEditBody strictly decodes one edit-view-shaped request body
// into target and reports whether it carried a layout.
func decodeProcessEditBody(w http.ResponseWriter, r *http.Request, target any) (bool, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxProcessEditBody)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return false, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return false, err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return false, fmt.Errorf("request must contain one JSON value")
		}
		return false, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return false, err
	}
	_, present := fields["layout"]
	return present, nil
}

func assembleProcessEditModel(body *processTemplateEditView) error {
	// A top-level layout is the editor wire model's authoritative value when
	// present. For API clients that send a complete Template directly, retain
	// template.layout when the top-level field is omitted instead of clearing it.
	if body.layoutPresent {
		body.Template.Layout = body.Layout
	} else {
		body.Layout = body.Template.Layout
	}
	if body.Edges == nil {
		return nil
	}
	for id, node := range body.Template.Nodes {
		node.Next = nil
		body.Template.Nodes[id] = node
	}
	body.Template.Start = ""
	seen := make(map[string]struct{}, len(body.Edges))
	for _, edge := range body.Edges {
		key := edge.From + "\x00" + edge.Outcome
		if _, exists := seen[key]; exists {
			return fmt.Errorf("duplicate edge for from %q and outcome %q", edge.From, edge.Outcome)
		}
		seen[key] = struct{}{}
		if edge.From == "" {
			if edge.Outcome == "start" {
				body.Template.Start = edge.To
			}
			continue
		}
		node, ok := body.Template.Nodes[edge.From]
		if !ok {
			continue
		}
		if node.Next == nil {
			node.Next = model.Next{}
		}
		node.Next[edge.Outcome] = edge.To
		body.Template.Nodes[edge.From] = node
	}
	return nil
}

func loadProcessTemplateEditView(r *http.Request, fs *store.FS, ref string, includeAuthorship bool) (*processTemplateEditView, error) {
	var source []byte
	var authorship []store.TemplateAuthorship
	if includeAuthorship {
		snapshot, err := fs.GetTemplateAuthoringSnapshot(r.Context(), ref)
		if err != nil {
			return nil, err
		}
		source, authorship = snapshot.Source, snapshot.Authorship
	} else {
		var err error
		source, err = fs.GetTemplateSource(r.Context(), ref)
		if err != nil {
			return nil, err
		}
	}
	parsed, err := model.Parse(source)
	if err != nil {
		return nil, err
	}
	if parsed.Template == nil || parsed.Diagnostics.HasNormalizedGraphBudgetError() {
		return nil, &processTemplateStoredValidationError{diagnostics: parsed.Diagnostics}
	}
	semantic := *parsed.Template
	semantic.Layout = nil
	listed, err := db.ProcessTemplateListed(semantic.ID)
	if err != nil {
		return nil, err
	}
	return &processTemplateEditView{
		Listed:       &listed,
		Template:     &semantic,
		Edges:        parsed.Edges,
		Layout:       parsed.Template.Layout,
		SourceHash:   parsed.SourceHash,
		SemanticHash: parsed.SemanticHash,
		CurrentRef:   ref,
		Source:       string(source),
		Diagnostics:  diagnosticsForEditor(parsed.Diagnostics, parsed.Template),
		Authorship:   authorship,
	}, nil
}

func processTemplateRecords(r *http.Request, fs *store.FS, id string) ([]store.TemplateRecord, error) {
	all, err := fs.ListTemplates(r.Context())
	if err != nil {
		return nil, err
	}
	records := make([]store.TemplateRecord, 0)
	for _, record := range all {
		if record.ID == id {
			records = append(records, record)
		}
	}
	slices.SortFunc(records, compareTemplateRecordsNewest)
	return records, nil
}

func resolveProcessTemplateVersion(r *http.Request, fs *store.FS, id, version string) (store.TemplateRecord, error) {
	records, err := processTemplateRecords(r, fs, id)
	if err != nil {
		return store.TemplateRecord{}, err
	}
	if len(records) == 0 {
		return store.TemplateRecord{}, store.ErrNotFound
	}
	version = strings.TrimSpace(version)
	if version == "" {
		return fs.GetTemplateHead(r.Context(), id)
	}
	wantHash := version
	if refID, refHash, ok := strings.Cut(version, "@sha256:"); ok {
		if refID != id {
			return store.TemplateRecord{}, fmt.Errorf("version ref belongs to template %q", refID)
		}
		wantHash = refHash
	} else {
		wantHash = strings.TrimPrefix(wantHash, "sha256:")
	}
	for _, record := range records {
		if record.SemanticHash == wantHash {
			return record, nil
		}
	}
	return store.TemplateRecord{}, store.ErrNotFound
}

func compareTemplateRecordsNewest(a, b store.TemplateRecord) int {
	if !a.StoredAt.Equal(b.StoredAt) {
		if a.StoredAt.After(b.StoredAt) {
			return -1
		}
		return 1
	}
	return strings.Compare(b.SemanticHash, a.SemanticHash)
}

func processVersionView(r *http.Request, fs *store.FS, record store.TemplateRecord) (processTemplateVersionView, error) {
	snapshot, err := fs.GetTemplateAuthoringSnapshot(r.Context(), record.Ref)
	if err != nil {
		return processTemplateVersionView{}, err
	}
	view := processTemplateVersionView{
		Ref: record.Ref, SemanticHash: record.SemanticHash,
		SourceHash: core.ProcessSourceHash(snapshot.Source), StoredAt: record.StoredAt,
	}
	if len(snapshot.Authorship) > 0 {
		latest := snapshot.Authorship[len(snapshot.Authorship)-1]
		view.Actor = latest.Actor
		view.AuthoredAt = &latest.AuthoredAt
	}
	return view, nil
}

func diagnosticsForEditor(diagnostics model.Diagnostics, tmpl *model.Template) []processEditDiag {
	out := make([]processEditDiag, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		scope, target := diagnosticEditorTarget(diagnostic.Path, tmpl)
		out = append(out, processEditDiag{
			Scope: scope, TargetID: target, Severity: diagnostic.Severity,
			Code: diagnostic.Code, Message: diagnostic.Message,
		})
	}
	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > model.MaxTemplateDiagnosticWireBytes {
		sentinel := model.TemplateDiagnosticBudgetDiagnostic()
		return []processEditDiag{{
			Scope: "template", Severity: sentinel.Severity,
			Code: sentinel.Code, Message: sentinel.Message,
		}}
	}
	return out
}

func diagnosticEditorTarget(path string, tmpl *model.Template) (string, string) {
	if rest, ok := strings.CutPrefix(path, "layout.nodes."); ok && rest != "" {
		return "node", rest
	}
	rest, ok := strings.CutPrefix(path, "nodes.")
	if !ok || rest == "" {
		return "template", ""
	}
	nodeID, field := splitDiagnosticNodePath(rest, tmpl)
	// A diagnostic inside an inline subprocess body targets the inner node by
	// its namespaced id ("qa/unit"), the same key the editor's body layout
	// uses, so a drilled-in canvas can badge it (and the root can roll it up
	// onto the ▣ node).
	if inner, ok := strings.CutPrefix(field, "subprocess."); ok && tmpl != nil {
		if node, found := tmpl.Nodes[nodeID]; found && node.Subprocess != nil && node.Subprocess.IsInline() {
			if scope, target := diagnosticEditorTarget(inner, &model.Template{Nodes: node.Subprocess.Nodes}); scope != "template" {
				return scope, nodeID + model.SubprocessNodeIDSeparator + target
			}
		}
	}
	if outcome, isEdge := strings.CutPrefix(field, "next."); isEdge {
		return "edge", nodeID + ":" + outcome
	}
	return "node", nodeID
}

// splitDiagnosticNodePath separates a diagnostic path's node id from its field
// path. Node ids may themselves contain dots ("a.test"), so a naive split on
// the first dot misanchors badges; the declared node set disambiguates — the
// longest declared id that prefixes the path wins. Undeclared ids (e.g. a
// derived child-stage id in an expansion-collision diagnostic) fall back to
// treating everything before a known field-ish suffix as unavailable and use
// the first segment.
func splitDiagnosticNodePath(rest string, tmpl *model.Template) (string, string) {
	best := ""
	if tmpl != nil {
		for id := range tmpl.Nodes {
			if len(id) <= len(best) {
				continue
			}
			if rest == id || (strings.HasPrefix(rest, id) && rest[len(id)] == '.') {
				best = id
			}
		}
	}
	if best == "" {
		best, _, _ = strings.Cut(rest, ".")
	}
	return best, strings.TrimPrefix(strings.TrimPrefix(rest, best), ".")
}
