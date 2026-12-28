package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/wheel"
)

// Wheels of context (tk_823d8671). A wheel is a named list of entries a draw
// picks one from: a cron job or trigger draws one per recipient into its
// message, and an agent keeps wheels of its own as a memory it draws from.
//
// A wheel is a group resource, a kind next to drawing boards, under the
// existing resource system (group_resource_access.go):
//
//   - the operator reaches every wheel;
//   - the agent that owns a wheel reads and changes it without a grant;
//   - anyone else needs the global wheels.read / wheels.write, a resources
//     umbrella grant that reaches it, or, for a wheel linked to a group,
//     groups.resources.read / write there (implied by membership);
//   - an operator lock (kind "wheel") refuses every agent change, the
//     owner's included. Draws stay open: a draw reads the wheel.
//
// Drawing for another agent (moving its bag on) is a change, so it needs
// write; drawing for oneself needs read.

const (
	PermWheelsRead  = "wheels.read"
	PermWheelsWrite = "wheels.write"
)

func wheelGlobalSlug(write bool) string {
	if write {
		return PermWheelsWrite
	}
	return PermWheelsRead
}

// wheelRandSource is the draws' randomness; tests swap it for a scripted one.
var wheelRandSource atomic.Pointer[wheel.Rand]

type globalWheelRand struct{}

func (globalWheelRand) IntN(n int) int { return rand.IntN(n) }

func wheelRand() wheel.Rand {
	if r := wheelRandSource.Load(); r != nil {
		return *r
	}
	return globalWheelRand{}
}

// SetWheelRandForTest makes draws use r until the test ends.
func SetWheelRandForTest(t interface{ Cleanup(func()) }, r wheel.Rand) {
	wheelRandSource.Store(&r)
	t.Cleanup(func() { wheelRandSource.Store(nil) })
}

// WheelDrawSource says what a draw is for, for the draw log.
type WheelDrawSource struct {
	Kind string // db.WheelSourceCron, db.WheelSourceTrigger or db.WheelSourceManual
	ID   string // the cron job or trigger rule id; "" for a manual draw
}

// DrawWheel draws one entry for recipient (an agent id; "" for no
// recipient) and logs the draw; record the message it went out in with
// db.SetWheelDrawMessage. It is the Go entry point for the cron and trigger
// integrations, and does no access check: the caller decided the draw.
// Errors: db.ErrWheelNotFound, db.ErrWheelDisabled, db.ErrWheelEmpty.
func DrawWheel(_ context.Context, wheelID, recipient string, src WheelDrawSource) (db.WheelEntry, int64, error) {
	if src.Kind == "" {
		src.Kind = db.WheelSourceManual
	}
	return db.DrawWheel(wheelID, recipient, src.Kind, src.ID, wheelRand())
}

// CanAgentReadWheel reports whether an agent may read (and so draw from)
// wh, from its standing permissions alone: it owns the wheel, holds
// wheels.read, reads the wheel's group as a member (groups.resources.read),
// or a scoped resources.read reaches it. It needs no request, for checks at
// fire time (a cron job's or trigger's owner, at each firing). A retired
// or unknown agent may not.
func CanAgentReadWheel(agentID string, wh *db.Wheel) bool {
	if agentID == "" || wh == nil {
		return false
	}
	conv, err := db.CurrentConvForAgent(agentID)
	if err != nil || conv == "" {
		return false
	}
	if state, err := db.AgentState(conv); err != nil || state == db.AgentStateRetired {
		return false
	}
	if wh.OwnerAgent == agentID {
		return true
	}
	r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		return false
	}
	if ok, _, err := permissionAllowsAction(r, conv, PermWheelsRead, ActionContext{}); err == nil && ok {
		return true
	}
	if agentHoldsGroupResource(r, conv, wh.GroupName, false) {
		return true
	}
	var groups []string
	if wh.GroupName != "" {
		groups = []string{wh.GroupName}
	}
	return agentReachesThroughScopedUmbrella(r, conv, PermWheelsRead, groups, resourceRef(resourceScopeKindWheel, wh.ID), false)
}

// --- JSON ---

type wheelOwnerJSON struct {
	Agent string `json:"agent"`
	Title string `json:"title,omitempty"`
}

type wheelGroupJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type wheelEntryJSON struct {
	ID       int64  `json:"id"`
	Position int    `json:"position"`
	Text     string `json:"text"`
	Subject  string `json:"subject"`
	Weight   int    `json:"weight"`
}

type wheelJSON struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Owner       *wheelOwnerJSON  `json:"owner"`
	Group       *wheelGroupJSON  `json:"group"`
	Mode        string           `json:"mode"`
	NoRepeat    bool             `json:"no_repeat"`
	Enabled     bool             `json:"enabled"`
	Revision    int64            `json:"revision"`
	Locked      bool             `json:"locked"`
	Entries     []wheelEntryJSON `json:"entries"`
	UsedBy      []db.WheelUser   `json:"used_by"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
	UpdatedBy   string           `json:"updated_by"`
}

type wheelDrawJSON struct {
	ID        int64     `json:"id"`
	WheelID   string    `json:"wheel_id"`
	WheelName string    `json:"wheel_name"`
	EntryID   int64     `json:"entry_id"`
	EntryText string    `json:"entry_text"`
	Subject   string    `json:"entry_subject"`
	Revision  int64     `json:"revision"`
	Recipient string    `json:"recipient"`
	Source    string    `json:"source"`
	SourceID  string    `json:"source_id"`
	MessageID *int64    `json:"message_id"`
	DrawnAt   time.Time `json:"drawn_at"`
}

func wheelEntryToJSON(e db.WheelEntry) wheelEntryJSON {
	return wheelEntryJSON{ID: e.ID, Position: e.Position, Text: e.Text, Subject: e.Subject, Weight: e.Weight}
}

func agentTitle(agentID string) string {
	if head, _ := db.CurrentConvForAgent(agentID); head != "" {
		return strings.TrimSpace(agentwire.FreshTitle(head))
	}
	return ""
}

func wheelToJSON(w *db.Wheel, locked bool) (wheelJSON, error) {
	out := wheelJSON{
		ID: w.ID, Name: w.Name, Description: w.Description, Mode: w.Mode, NoRepeat: w.NoRepeat,
		Enabled: w.Enabled, Revision: w.Revision, Locked: locked, Entries: []wheelEntryJSON{},
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, UpdatedBy: w.UpdatedBy,
	}
	if w.OwnerAgent != "" {
		out.Owner = &wheelOwnerJSON{Agent: w.OwnerAgent, Title: agentTitle(w.OwnerAgent)}
	}
	if w.GroupID != 0 && w.GroupName != "" {
		out.Group = &wheelGroupJSON{ID: w.GroupID, Name: w.GroupName}
	}
	for _, e := range w.Entries {
		out.Entries = append(out.Entries, wheelEntryToJSON(e))
	}
	users, err := db.WheelUsers(w.ID)
	if err != nil {
		return out, err
	}
	out.UsedBy = users
	return out, nil
}

func wheelDrawToJSON(d db.WheelDraw) wheelDrawJSON {
	out := wheelDrawJSON{ID: d.ID, WheelID: d.WheelID, WheelName: d.WheelName, EntryID: d.EntryID, EntryText: d.EntryText,
		Subject: d.Subject, Revision: d.Revision, Recipient: d.Recipient, Source: d.Source, SourceID: d.SourceID, DrawnAt: d.DrawnAt}
	if d.MessageID != 0 {
		id := d.MessageID
		out.MessageID = &id
	}
	return out
}

func writeWheel(w http.ResponseWriter, status int, wh *db.Wheel) {
	out, err := wheelToJSON(wh, db.GroupResourceLocked(resourceKindWheel, wh.ID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	writeJSON(w, status, out)
}

// writeWheelStoreError answers a store error.
func writeWheelStoreError(w http.ResponseWriter, err error) {
	var invalid *db.WheelInvalidError
	var used *db.WheelInUseError
	switch {
	case errors.Is(err, db.ErrWheelNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such wheel")
	case errors.Is(err, db.ErrWheelEntryNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, db.ErrWheelExists):
		writeError(w, http.StatusConflict, "wheel_exists", err.Error())
	case errors.As(err, &used):
		writeJSON(w, http.StatusConflict, map[string]any{"error": "wheel_in_use", "message": err.Error(), "used_by": used.Users})
	case errors.Is(err, db.ErrWheelDisabled):
		writeError(w, http.StatusConflict, "wheel_disabled", err.Error())
	case errors.Is(err, db.ErrWheelEmpty):
		writeError(w, http.StatusConflict, "wheel_empty", err.Error())
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "io", err.Error())
	}
}

// writeWheelRevisionConflict answers a stale CAS with the current wheel.
func writeWheelRevisionConflict(w http.ResponseWriter, id string) {
	wh, err := db.GetWheel(id)
	if err != nil {
		writeWheelStoreError(w, err)
		return
	}
	out, err := wheelToJSON(wh, db.GroupResourceLocked(resourceKindWheel, wh.ID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	writeJSON(w, http.StatusConflict, map[string]any{"error": "revision_conflict",
		"message": "the wheel changed since that revision; here it is now", "wheel": out})
}

// --- access ---

type wheelDashboardKey struct{}

// wheelFromDashboard reports whether the request came through the
// dashboard's /api routes, which only the operator's authenticated session
// reaches.
func wheelFromDashboard(r *http.Request) bool {
	return r.Context().Value(wheelDashboardKey{}) != nil
}

// wheelCallerAgent is the calling agent's id, "" for the operator (or any
// caller with no agent behind it).
func wheelCallerAgent(r *http.Request) string {
	if wheelFromDashboard(r) {
		return ""
	}
	conv := confirmedAgentConv(r)
	if conv == "" {
		return ""
	}
	id, _ := db.AgentIDForConv(conv)
	return id
}

// requireWheelAccess gates a read (or a write) of one wheel and returns the
// calling agent ("" for the operator).
func requireWheelAccess(w http.ResponseWriter, r *http.Request, wh *db.Wheel, write bool) (string, bool) {
	if wheelFromDashboard(r) {
		return "", true
	}
	if me := wheelCallerAgent(r); me != "" && me == wh.OwnerAgent {
		clearAuthorizedPermission(r)
		return me, true
	}
	if _, ok := requireGroupResourceAccess(w, r, wheelGlobalSlug(write), wh.GroupName, resourceRef(resourceScopeKindWheel, wh.ID), write); !ok {
		return "", false
	}
	return wheelCallerAgent(r), true
}

// wheelReadable reports, silently, whether the calling agent may read wh.
func wheelReadable(r *http.Request, conv, me string, wh *db.Wheel, globalRead bool, readable map[string]bool, umbrella permVerdict, scoped bool) bool {
	if globalRead || (me != "" && wh.OwnerAgent == me) || readable[wh.GroupName] {
		return true
	}
	if !scoped {
		return false
	}
	var groups []string
	if wh.GroupName != "" {
		groups = []string{wh.GroupName}
	}
	ok, _ := umbrellaVerdictReaches(umbrella, conv, PermWheelsRead, groups, resourceRef(resourceScopeKindWheel, wh.ID), false)
	return ok
}

// loadWheel reads the {id} wheel of the path and gates the access.
func loadWheel(w http.ResponseWriter, r *http.Request, write bool) (*db.Wheel, string, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	wh, err := db.GetWheel(id)
	if err != nil {
		writeWheelStoreError(w, err)
		return nil, "", false
	}
	me, ok := requireWheelAccess(w, r, wh, write)
	if !ok {
		return nil, "", false
	}
	setAuditTargetLabel(r, "wheel "+wh.ID)
	return wh, me, true
}

// changeWheel is loadWheel for a change: it also refuses an agent's change
// to a locked wheel. The operator's dashboard is never refused: its requests
// carry no local peer, so refuseLockedForAgent alone would take it for an
// agent.
func changeWheel(w http.ResponseWriter, r *http.Request) (*db.Wheel, string, bool) {
	wh, me, ok := loadWheel(w, r, true)
	if !ok {
		return nil, "", false
	}
	if !wheelFromDashboard(r) && refuseLockedForAgent(w, r, resourceKindWheel, wh.ID, "wheel "+wh.Name) {
		return nil, "", false
	}
	return wh, me, true
}

// wheelAuthor is who a change is recorded as.
func wheelAuthor(me string) string {
	if me == "" {
		return "operator"
	}
	return me
}

// resolveWheelGroup turns a group name into its id; "" is no group. An agent
// links a wheel only to a group it may change resources in.
func resolveWheelGroup(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, true
	}
	g, err := db.GetAgentGroupByName(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return 0, false
	}
	if g == nil || g.IsArchived() {
		writeError(w, http.StatusNotFound, "not_found", "no active group "+guideText(name, 80))
		return 0, false
	}
	if !wheelFromDashboard(r) {
		if _, ok := requireGroupResourceAccess(w, r, PermWheelsWrite, g.Name, "", true); !ok {
			return 0, false
		}
	}
	return g.ID, true
}

func decodeWheelBody(w http.ResponseWriter, r *http.Request, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "invalid body: "+err.Error())
		return false
	}
	return true
}

type wheelEntryReq struct {
	ID      int64  `json:"id,omitempty"`
	Text    string `json:"text"`
	Subject string `json:"subject,omitempty"`
	Weight  *int   `json:"weight,omitempty"`
}

func wheelEntryInputs(in []wheelEntryReq) []db.WheelEntryInput {
	out := make([]db.WheelEntryInput, len(in))
	for i, e := range in {
		out[i] = db.WheelEntryInput{ID: e.ID, Text: e.Text, Subject: e.Subject, Weight: e.Weight}
	}
	return out
}

// --- handlers (shared by /v1 and /api) ---

// GET /wheels — the wheels the caller may read: every wheel for the
// operator and wheels.read; otherwise the agent's own, its groups' and those
// a scoped resources.read reaches. ?group=<name> and ?owner=<agent id|me>
// narrow it.
func handleWheelList(w http.ResponseWriter, r *http.Request) {
	clearAuthorizedPermission(r)
	f := db.WheelFilter{}
	me := wheelCallerAgent(r)
	if g := strings.TrimSpace(r.URL.Query().Get("group")); g != "" {
		grp, err := db.GetAgentGroupByName(g)
		if err != nil || grp == nil {
			writeJSON(w, http.StatusOK, map[string]any{"wheels": []wheelJSON{}})
			return
		}
		f.GroupID = grp.ID
	}
	if o := strings.TrimSpace(r.URL.Query().Get("owner")); o != "" {
		if o == "me" {
			o = me
		}
		if o == "" {
			writeError(w, http.StatusBadRequest, "invalid_arg", "owner=me needs an agent caller")
			return
		}
		f.OwnerAgent = o
	}
	all, err := db.ListWheels(f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	conv := confirmedAgentConv(r)
	keep := func(*db.Wheel) bool { return true }
	if wheelFromDashboard(r) {
		// the operator reads every wheel
	} else if conv != "" {
		globalRead := silentAgentAllows(r, conv, PermWheelsRead, ActionContext{})
		readable := map[string]bool{}
		if !globalRead {
			groups, err := db.ListGroupsForConv(conv)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "io", err.Error())
				return
			}
			for _, g := range groups {
				if !g.IsArchived() && agentHoldsGroupResource(r, conv, g.Name, false) {
					readable[g.Name] = true
				}
			}
		}
		umbrella, scoped := scopedResourceUmbrella(r, conv, PermWheelsRead)
		keep = func(wh *db.Wheel) bool {
			return wheelReadable(r, conv, me, wh, globalRead, readable, umbrella, scoped)
		}
	} else if _, ok := requirePermission(w, r, PermWheelsRead); !ok {
		return
	}
	locks, err := db.GroupResourceLocks(resourceKindWheel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	out := []wheelJSON{}
	for i := range all {
		if !keep(&all[i]) {
			continue
		}
		j, err := wheelToJSON(&all[i], locks[all[i].ID])
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"wheels": out})
}

type wheelCreateReq struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Mode        string          `json:"mode,omitempty"`
	NoRepeat    bool            `json:"no_repeat,omitempty"`
	Enabled     *bool           `json:"enabled,omitempty"`
	Group       string          `json:"group,omitempty"`
	Owner       string          `json:"owner,omitempty"`
	Owned       *bool           `json:"owned,omitempty"`
	Entries     []wheelEntryReq `json:"entries,omitempty"`
}

// POST /wheels — an agent's wheel is its own unless it passes owned=false;
// a shared wheel needs wheels.write, or groups.resources.write in its group.
// The operator may name an owner agent.
func handleWheelCreate(w http.ResponseWriter, r *http.Request) {
	var req wheelCreateReq
	if !decodeWheelBody(w, r, &req) {
		return
	}
	me := wheelCallerAgent(r)
	owner := strings.TrimSpace(req.Owner)
	if me != "" {
		if req.Owned == nil || *req.Owned {
			if owner != "" && owner != me {
				writeError(w, http.StatusForbidden, "invalid_owner", "an agent creates wheels owned by itself, or shared ones (owned=false)")
				return
			}
			owner = me
		} else {
			if owner != "" {
				writeError(w, http.StatusBadRequest, "invalid_arg", "owner and owned=false contradict each other")
				return
			}
			group := ""
			if name := strings.TrimSpace(req.Group); name != "" {
				if g, err := db.GetAgentGroupByName(name); err == nil && g != nil && !g.IsArchived() {
					group = g.Name
				}
			}
			if _, ok := requireGroupResourceAccess(w, r, PermWheelsWrite, group, "", true); !ok {
				return
			}
		}
	} else if !wheelFromDashboard(r) {
		if _, ok := requireGroupResourceAccess(w, r, PermWheelsWrite, "", "", true); !ok {
			return
		}
	}
	if owner != "" && owner != me {
		if a, err := db.GetAgent(owner); err != nil || a == nil {
			writeError(w, http.StatusNotFound, "not_found", "no agent "+guideText(owner, 80))
			return
		}
	}
	groupID, ok := resolveWheelGroup(w, r, req.Group)
	if !ok {
		return
	}
	enabled := req.Enabled == nil || *req.Enabled
	wh, err := db.CreateWheel(db.WheelSpec{Name: req.Name, Description: req.Description, OwnerAgent: owner, GroupID: groupID,
		Mode: req.Mode, NoRepeat: req.NoRepeat, Enabled: enabled, Entries: wheelEntryInputs(req.Entries), By: wheelAuthor(me)})
	if err != nil {
		writeWheelStoreError(w, err)
		return
	}
	setAuditTargetLabel(r, "wheel "+wh.ID)
	writeWheel(w, http.StatusCreated, wh)
}

// GET /wheels/{id}
func handleWheelRead(w http.ResponseWriter, r *http.Request) {
	if wh, _, ok := loadWheel(w, r, false); ok {
		writeWheel(w, http.StatusOK, wh)
	}
}

type wheelPatchReq struct {
	Revision    *int64           `json:"revision"`
	Name        *string          `json:"name,omitempty"`
	Description *string          `json:"description,omitempty"`
	Mode        *string          `json:"mode,omitempty"`
	NoRepeat    *bool            `json:"no_repeat,omitempty"`
	Enabled     *bool            `json:"enabled,omitempty"`
	Group       *string          `json:"group,omitempty"`
	Entries     *[]wheelEntryReq `json:"entries,omitempty"`
}

// PATCH /wheels/{id} — CAS on revision. entries replaces the whole list.
func handleWheelPatch(w http.ResponseWriter, r *http.Request) {
	wh, me, ok := changeWheel(w, r)
	if !ok {
		return
	}
	var req wheelPatchReq
	if !decodeWheelBody(w, r, &req) {
		return
	}
	if req.Revision == nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", "revision is required (the wheel's current revision, for compare-and-set)")
		return
	}
	if *req.Revision != wh.Revision {
		// The gate (access, lock) judged this revision; a write to any
		// other is refused rather than judged on a stale state.
		writeWheelRevisionConflict(w, wh.ID)
		return
	}
	p := db.WheelPatch{Name: req.Name, Description: req.Description, Mode: req.Mode, NoRepeat: req.NoRepeat, Enabled: req.Enabled, By: wheelAuthor(me)}
	if req.Group != nil {
		gid, ok := resolveWheelGroup(w, r, *req.Group)
		if !ok {
			return
		}
		p.GroupID = &gid
	}
	if req.Entries != nil {
		es := wheelEntryInputs(*req.Entries)
		p.Entries = &es
	}
	updated, err := db.UpdateWheel(wh.ID, *req.Revision, p)
	if errors.Is(err, db.ErrWheelRevision) {
		writeWheelRevisionConflict(w, wh.ID)
		return
	}
	if err != nil {
		writeWheelStoreError(w, err)
		return
	}
	writeWheel(w, http.StatusOK, updated)
}

// DELETE /wheels/{id}[?revision=N] — refused while a cron job or trigger
// draws from it.
func handleWheelDelete(w http.ResponseWriter, r *http.Request) {
	wh, _, ok := changeWheel(w, r)
	if !ok {
		return
	}
	var rev int64
	if v := strings.TrimSpace(r.URL.Query().Get("revision")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_arg", "revision must be a positive integer")
			return
		}
		rev = n
	}
	if rev == 0 {
		rev = wh.Revision // the state the gate judged
	}
	if rev != wh.Revision {
		writeWheelRevisionConflict(w, wh.ID)
		return
	}
	err := db.DeleteWheel(wh.ID, rev)
	if errors.Is(err, db.ErrWheelRevision) {
		writeWheelRevisionConflict(w, wh.ID)
		return
	}
	if err != nil {
		writeWheelStoreError(w, err)
		return
	}
	_ = db.SetGroupResourceLocked(resourceKindWheel, wh.ID, false)
	w.WriteHeader(http.StatusNoContent)
}

// POST /wheels/{id}/entries — append one entry, without CAS. The bags keep
// going: the new entry is shuffled into them.
func handleWheelEntryAdd(w http.ResponseWriter, r *http.Request) {
	wh, me, ok := changeWheel(w, r)
	if !ok {
		return
	}
	var req wheelEntryReq
	if !decodeWheelBody(w, r, &req) {
		return
	}
	if req.ID != 0 {
		writeError(w, http.StatusBadRequest, "invalid_arg", "a new entry has no id")
		return
	}
	// Once more, as there is no revision here and a body can come long after its headers.
	if !wheelFromDashboard(r) && refuseLockedForAgent(w, r, resourceKindWheel, wh.ID, "wheel "+wh.Name) {
		return
	}
	updated, entryID, err := db.AddWheelEntry(wh.ID, db.WheelEntryInput{Text: req.Text, Subject: req.Subject, Weight: req.Weight}, wheelAuthor(me))
	if err != nil {
		writeWheelStoreError(w, err)
		return
	}
	out, err := wheelToJSON(updated, db.GroupResourceLocked(resourceKindWheel, updated.ID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"entry_id": entryID, "wheel": out})
}

// DELETE /wheels/{id}/entries/{entry}
func handleWheelEntryRemove(w http.ResponseWriter, r *http.Request) {
	wh, me, ok := changeWheel(w, r)
	if !ok {
		return
	}
	entryID, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("entry")), 10, 64)
	if err != nil || entryID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_arg", "entry must be an entry id")
		return
	}
	updated, err := db.RemoveWheelEntry(wh.ID, entryID, wheelAuthor(me))
	if err != nil {
		writeWheelStoreError(w, err)
		return
	}
	writeWheel(w, http.StatusOK, updated)
}

type wheelDrawReq struct {
	N         int    `json:"n,omitempty"`
	DryRun    bool   `json:"dry_run,omitempty"`
	Recipient string `json:"recipient,omitempty"`
}

const maxWheelDrawN = 100

// POST /wheels/{id}/draw {n?, dry_run?, recipient?} — draw n entries (1 by
// default) for recipient (the calling agent by default; none for the
// operator). Drawing for another agent (moving or previewing its bag) needs
// write; for oneself, read.
func handleWheelDraw(w http.ResponseWriter, r *http.Request) {
	var req wheelDrawReq
	if r.ContentLength != 0 && !decodeWheelBody(w, r, &req) {
		return
	}
	serveWheelDraw(w, r, req)
}

// POST /wheels/{id}/preview {n?, recipient?} — a dry-run draw of n (10 by
// default).
func handleWheelPreview(w http.ResponseWriter, r *http.Request) {
	var req wheelDrawReq
	if r.ContentLength != 0 && !decodeWheelBody(w, r, &req) {
		return
	}
	if req.N == 0 {
		req.N = 10
	}
	req.DryRun = true
	serveWheelDraw(w, r, req)
}

func serveWheelDraw(w http.ResponseWriter, r *http.Request, req wheelDrawReq) {
	if req.N == 0 {
		req.N = 1
	}
	if req.N < 1 || req.N > maxWheelDrawN {
		writeError(w, http.StatusBadRequest, "invalid_arg", "n must be 1.."+strconv.Itoa(maxWheelDrawN))
		return
	}
	me := wheelCallerAgent(r)
	recipient := strings.TrimSpace(req.Recipient)
	if recipient == "" {
		recipient = me
	}
	if recipient != "" && recipient != me {
		// Bags are keyed by agent id, as cron and trigger draws key them.
		if a, err := db.GetAgent(recipient); err != nil || a == nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", "recipient must be an agent id (agt_…), not "+guideText(recipient, 80))
			return
		}
	}
	// Another agent's draws, even previewed, are its own: write.
	wh, _, ok := loadWheel(w, r, recipient != me)
	if !ok {
		return
	}
	if req.DryRun {
		es, err := db.PreviewWheel(wh.ID, recipient, req.N, wheelRand())
		if err != nil {
			writeWheelStoreError(w, err)
			return
		}
		out := []wheelEntryJSON{}
		for _, e := range es {
			out = append(out, wheelEntryToJSON(e))
		}
		writeJSON(w, http.StatusOK, map[string]any{"dry_run": true, "recipient": recipient, "draws": out})
		return
	}
	type drawn struct {
		DrawID int64          `json:"draw_id"`
		Entry  wheelEntryJSON `json:"entry"`
	}
	out := []drawn{}
	for range req.N {
		e, drawID, err := DrawWheel(r.Context(), wh.ID, recipient, WheelDrawSource{Kind: db.WheelSourceManual})
		if err != nil {
			writeWheelStoreError(w, err)
			return
		}
		out = append(out, drawn{DrawID: drawID, Entry: wheelEntryToJSON(e)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"recipient": recipient, "draws": out})
}

// GET /wheels/{id}/draws?limit=N — the wheel's draw log, newest first.
func handleWheelDraws(w http.ResponseWriter, r *http.Request) {
	wh, _, ok := loadWheel(w, r, false)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	draws, err := db.ListWheelDraws(db.WheelDrawFilter{WheelID: wh.ID, Limit: limit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	out := []wheelDrawJSON{}
	for _, d := range draws {
		out = append(out, wheelDrawToJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"draws": out})
}

// wheelRoutes are the wheel routes, the same under /v1 (agents and the CLI)
// and /api (the dashboard).
var wheelRoutes = []struct {
	pattern string
	h       http.HandlerFunc
}{
	{"GET /wheels", handleWheelList},
	{"POST /wheels", handleWheelCreate},
	{"GET /wheels/{id}", handleWheelRead},
	{"PATCH /wheels/{id}", handleWheelPatch},
	{"DELETE /wheels/{id}", handleWheelDelete},
	{"POST /wheels/{id}/entries", handleWheelEntryAdd},
	{"DELETE /wheels/{id}/entries/{entry}", handleWheelEntryRemove},
	{"POST /wheels/{id}/draw", handleWheelDraw},
	{"POST /wheels/{id}/preview", handleWheelPreview},
	{"GET /wheels/{id}/draws", handleWheelDraws},
}

func registerWheelRoutes(mux *http.ServeMux) {
	for _, rt := range wheelRoutes {
		method, path, _ := strings.Cut(rt.pattern, " ")
		mux.HandleFunc(method+" /v1"+path, rt.h)
	}
}

func registerDashboardWheelRoutes(mux *http.ServeMux) {
	for _, rt := range wheelRoutes {
		method, path, _ := strings.Cut(rt.pattern, " ")
		h := rt.h
		mux.HandleFunc(method+" /api"+path, func(w http.ResponseWriter, r *http.Request) {
			if !checkDashboardAuth(w, r) {
				return
			}
			h(w, r.WithContext(context.WithValue(r.Context(), wheelDashboardKey{}, true)))
		})
	}
}
