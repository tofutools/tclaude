package agentd

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// Scribe summon (JOH-361) — the "summon a pre-briefed, pre-granted
// scribe agent by chat" primitive behind the dashboard's "Edit with agent"
// buttons. A scribe is an ordinary agent the human talks to; its whole value
// is that it comes up already briefed on the task and already holding the
// permission slugs to do it (e.g. templates.manage to edit summoning circles).
//
// Deliberately generic: the request is {name, slugs, brief} and the endpoint
// knows nothing about templates. The Templates tab is the first caller; the
// settings-editing follow-up (JOH-362) uses the same endpoint for spawn
// profiles / the role library by passing different slugs + a different brief.
//
// Shape decisions:
//   - Fresh by default; callers may opt into exact structured-scope reuse.
//     Reuse requires an alive active agent with the same persisted kind/id and
//     exact permission overrides, and refreshes its transient brief via inbox.
//   - Scribes of one kind share the base-name group. executeSpawn is group-bound
//     (no group-less spawn primitive), while a random suffix on each agent name
//     keeps simultaneous scribes individually addressable.
//   - Stable, shared, pre-trusted cwd (~/.tclaude/scribe, NOT $HOME): a scribe
//     edits daemon-side state through the `tclaude agent` CLI, so it needs no
//     repo checkout — but it does need a directory it can START in unprompted.
//     $HOME made the harness ask the human to approve the folder on every
//     launch (JOH-369). See scribeWorkdir for why the dir is stable + shared.

// scribeGroupDescr is stamped on the shared scribe-kind group so the Groups tab
// explains why the ad-hoc agents are grouped together.
const scribeGroupDescr = db.ScribeGroupDescr

// scribeSummonRequest is the wire body of POST /api/scribe and its /v1 twin.
type scribeSummonRequest struct {
	// SourceAgentID guards a fresh start against an intervening Steward switch.
	SourceAgentID string `json:"source_agent_id,omitempty"`
	// Name is the base display name and the name of the scribe-kind group. Each
	// spawned agent receives a random suffix.
	Name string `json:"name"`
	// Slugs are the permission slugs to grant the scribe at birth, e.g.
	// ["templates.manage"]. Each is validated against the slug
	// registry; an unknown slug is a 400 listing the known slugs.
	Slugs []string `json:"slugs"`
	// DenySlugs are explicit permission denies applied at birth.
	// This lets a capability-reducing scribe defend its safety boundary even
	// when a global default grants more power.
	DenySlugs []string `json:"deny_slugs,omitempty"`
	// Exclusive turns Slugs into the exact positive capability set: every
	// other registered permission is denied at birth.
	Exclusive bool `json:"exclusive,omitempty"`
	// Scope opts this summon into reuse. Kind and ID are bounded identifiers,
	// never free-form prose: an empty ID is the kind's library scope, while a
	// non-empty ID is one exact resource. The canonical scope is persisted on
	// the scribe's membership; refreshed ref/hash context remains in Brief.
	Scope *scribeReuseScope `json:"scope,omitempty"`
	// TaskURL / TaskLabel give the scoped conversation a durable, clickable
	// task reference. The URL passes the same http(s)-only validation as a
	// regular spawn/task edit before it can reach the dashboard snapshot.
	TaskURL   string `json:"task_ref_url,omitempty"`
	TaskLabel string `json:"task_ref_label,omitempty"`
	// Background starts the scribe in its detached tmux session only, like a
	// regular agent spawn, and reports no terminal at all: callers with their
	// own surface (the process editor's chat dock) set it and open a terminal
	// pane on demand. The dashboard route never opens a native window either
	// way; without Background it answers with the in-browser terminal pane.
	Background bool `json:"background,omitempty"`
	// Brief is the pre-briefing delivered to the scribe's inbox — the concept
	// pointer + scope anchor the human's chat starts from. Same charset/length
	// rule as any spawn initial_message.
	Brief string `json:"brief"`
}

type scribeReuseScope struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

const (
	scribeScopeDescrPrefix = "Reusable scribe scope: "
	maxScribeScopeKindLen  = 64
	maxScribeScopeIDLen    = 128
)

var scribeScopePartPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// scribeOutcome is summonScribe's result: the fresh or reused scribe's conv-id and the
// open-window handshake (native vs the in-browser terminal fallback),
// mirroring the spawn/open-window responses.
// scribeFocus is how a summon surfaces the scribe's terminal.
type scribeFocus int

const (
	// scribeFocusNative pops a native terminal window, falling back to the
	// in-browser pane — the socket API's default.
	scribeFocusNative scribeFocus = iota
	// scribeFocusBrowser opens no window and answers with the in-browser
	// terminal pane: the dashboard's default, so a summon never pops a window
	// over the web UI.
	scribeFocusBrowser
	// scribeFocusNone opens nothing: the caller has its own surface.
	scribeFocusNone
)

type scribeOutcome struct {
	Name      string
	ConvID    string
	FocusMode string // "native" | "browser" | ""
	FocusWS   string // set when FocusMode == "browser"
}

// scribeOverrides are the rights that a summon gives, or what is wrong with them.
func scribeOverrides(body *scribeSummonRequest, isSteward bool) (_ map[string]db.PermissionOverride, wrong string) {
	in := make(map[string]db.PermissionOverride, len(body.Slugs))
	for _, s := range body.Slugs {
		if s = strings.TrimSpace(s); s != "" {
			in[s] = db.Grant()
		}
	}
	if isSteward {
		mergeStewardCarried(in)
	}
	for _, s := range body.DenySlugs {
		if s = strings.TrimSpace(s); s != "" {
			if in[s].Effect == db.PermEffectGrant {
				return nil, "permission slug " + s + " cannot be both granted and denied"
			}
			in[s] = db.Deny()
		}
	}
	if body.Exclusive {
		for _, spec := range permissionRegistry {
			if in[spec.Slug].Effect != db.PermEffectGrant {
				in[spec.Slug] = db.Deny()
			}
		}
	}
	overrides, wrong := normalizeSpawnPermissionOverrides(in)
	if wrong == "" && len(overrides) == 0 {
		wrong = "at least one permission slug is required to summon a scribe"
	}
	return overrides, wrong
}

// sayScribe is what a summoned scribe gets, as the operator is asked for it.
func sayScribe(name string, overrides map[string]db.PermissionOverride) string {
	return sayBirth("A new scribe, or the one made for the same before, named "+strconv.Quote(clipRunes(name, 80)), false, overrides)
}

// handleScribeSummon is the shared /v1 handler. The human (dashboard peer or a
// human on the socket) always passes; an agent caller must hold groups.members.spawn —
// and, because a summon applies birth-time grants, permissions.grant too. That
// is exactly the bar handleGroupSpawn sets for a birth-time-granted spawn, so
// no new privilege model is introduced.
func handleScribeSummon(w http.ResponseWriter, r *http.Request) {
	summonScribeHTTP(w, r, scribeFocusNative)
}

// summonScribeHTTP serves a summon whose terminal, unless the body asks for a
// background start, surfaces the way defaultFocus says.
func summonScribeHTTP(w http.ResponseWriter, r *http.Request, defaultFocus scribeFocus) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	// requirePermission hands back the caller's conv-id: a real agent resolves
	// to its conv, the human resolves to "".
	spawnerConvID, ok := requirePermission(w, r, PermGroupsMembersSpawn)
	if !ok {
		return
	}

	var body scribeSummonRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "json", err.Error())
			return
		}
	}

	titleBase := "" // the group's name, unless the operator named this agent
	// The Steward is a Collab surface; other scribes are not.
	isSteward := body.Scope != nil && strings.TrimSpace(body.Scope.Kind) == stewardScopeKind
	// The group holds Stewards and nothing else: a summon that lands there
	// without being one would prune them without demoting them.
	if !isSteward && body.SourceAgentID != "" {
		writeError(w, http.StatusBadRequest, "source_agent_id", "only a Steward summon accepts a source")
		return
	}
	if !isSteward && strings.TrimSpace(body.Name) == stewardGroupName {
		writeError(w, http.StatusBadRequest, "name", "the name "+stewardGroupName+" is the Steward's")
		return
	}
	if isSteward {
		// Who is a Steward is the human's alone, whatever the caller holds.
		if !requireHuman(w, r, "summon a Steward") {
			return
		}
		if !stewardsEnabled() {
			writeError(w, http.StatusNotFound, stewardsDisabledCode, stewardsDisabledMessage)
			return
		}
		// Grants stored for future Stewards reach only the one real Steward.
		if strings.TrimSpace(body.Scope.ID) != "" {
			writeError(w, http.StatusBadRequest, "scope", "a Steward's scope takes no id")
			return
		}
		// Everything that recognises a Steward looks in this one group, and
		// the name is the group.
		if strings.TrimSpace(body.Name) != stewardGroupName {
			writeError(w, http.StatusBadRequest, "name", "a Steward's name must be "+stewardGroupName)
			return
		}
		// A Steward's access is the operator's setting, not the caller's.
		cfg, err := config.LoadShared()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "config", err.Error())
			return
		}
		body.Slugs = stewardLevelSlugs(cfg)
		body.Brief = stewardBrief(strings.TrimSpace(stewardRoleBrief()+"\n"+body.Brief), cfg)
		titleBase = cfg.StewardName()
	}

	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name", "name is required")
		return
	}
	// The name is the scribe's group name (and, when it clears the rename-title
	// gate, its launch --name). Validate it as a group name up front.
	if err := validateGroupName(name); err != nil {
		writeError(w, http.StatusBadRequest, "name", "invalid scribe name: "+err.Error())
		return
	}

	// Slugs → birth-time grants. Reuse the spawn-boundary normaliser so an
	// unknown slug is rejected with the same actionable "known slugs: …" list
	// the spawn endpoint gives.
	// A scribe summon names bare slugs, so every grant it mints is UNSCOPED —
	// the widest form. checkGrantAttenuation below is what stops a caller
	// whose own hold on a slug is scoped from laundering it wide this way.
	overrides, wrong := scribeOverrides(&body, isSteward)
	if wrong != "" {
		writeError(w, http.StatusBadRequest, "slugs", wrong)
		return
	}

	// A summon applies birth-time grants, so an agent caller (not the human)
	// needs permissions.grant on top of groups.members.spawn — the same guard
	// handleGroupSpawn puts on a spawn carrying permission_overrides.
	var permissionGrantSudoID int64
	if spawnerConvID != "" {
		resolution, sudoID := resolvePermissionWithSudoGrantID(spawnerConvID, PermPermissionsGrant)
		var refusal *spawnFailure
		if resolution != permAllow {
			refusal = &spawnFailure{Status: http.StatusForbidden, Kind: "permission",
				Msg: "granting a scribe birth-time permissions requires the " + PermPermissionsGrant + " permission"}
		} else if err := checkGrantAttenuation(spawnerConvID, grantConferee{descendantByConstruction: true}, conferredGrantsFromOverrides(overrides)); err != nil {
			// A summon's grants are unscoped by construction, so a caller whose
			// own hold on one of these slugs is scoped is refused here rather than
			// laundering it wide through a scribe.
			refusal = &spawnFailure{Status: http.StatusForbidden, Kind: "scope_not_attenuated", Msg: err.Error()}
		}
		permissionGrantSudoID = sudoID
		if refusal != nil && !askToHandOut(w, r, spawnerConvID, PermPermissionsGrant, refusal,
			sayScribe(body.Name, overrides)) {
			return
		}
	}

	brief := strings.TrimSpace(body.Brief)
	if brief == "" {
		writeError(w, http.StatusBadRequest, "brief", "brief is required")
		return
	}
	// The brief rides the inbox as an agent_messages row, so it must clear the
	// same charset/length rule every initial_message does.
	if !isValidInitialMessage(brief) {
		writeError(w, http.StatusBadRequest, "brief",
			fmt.Sprintf("brief must be at most %d characters; newlines and tabs are allowed "+
				"(it is delivered to the scribe's inbox, not typed into its pane), but other "+
				"control characters are not", agentwire.MaxInitialMessageBytes))
		return
	}
	scopeKey, scopeErr := canonicalScribeScope(body.Scope)
	if scopeErr != "" {
		writeError(w, http.StatusBadRequest, "scope", scopeErr)
		return
	}
	taskURL := strings.TrimSpace(body.TaskURL)
	taskLabel := strings.TrimSpace(body.TaskLabel)
	if err := validateTaskRefLabel(taskLabel); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_task_label", err.Error())
		return
	}
	if taskURL != "" {
		if err := validateTaskRefURL(taskURL); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_task_url", err.Error())
			return
		}
	}

	correlationID := newApprovalID()
	granter := scribeSummonGranter(r, spawnerConvID, permissionGrantSudoID, correlationID)
	focus := defaultFocus
	if body.Background {
		focus = scribeFocusNone
	}
	// requirePermission records no decision on the request, so ask directly.
	var spawnSudoGrant int64
	if spawnerConvID != "" {
		spawnSudoGrant = loadBearingSudoGrantID(r, spawnerConvID, PermGroupsMembersSpawn, ActionContext{})
	}
	spawnUse, ok := takeSudoUse(w, spawnSudoGrant)
	if !ok {
		return
	}
	defer spawnUse.release()
	// Keep seat selection, birth and adoption atomic with respect to switches.
	scribeSummonMu.Lock()
	out, reused, fail := summonScribe(name, titleBase, body.SourceAgentID, overrides, brief, body.Exclusive, focus, scopeKey, taskURL, taskLabel, granter, spawnerConvID)
	if isSteward && fail == nil {
		adoptSummonedSteward(out.ConvID)
	}
	scribeSummonMu.Unlock()
	if fail != nil {
		writeSpawnFailure(w, fail)
		return
	}
	if !reused {
		spawnUse.keep()
	}

	resp := map[string]any{
		"name":    out.Name,
		"conv_id": out.ConvID,
		"reused":  reused,
	}
	if aid := peerAgentID(out.ConvID); aid != "" {
		resp["agent_id"] = aid
	}
	// FocusMode is "browser" when no native window could be popped (headless
	// agentd / no terminal emulator) — the dashboard points at the in-browser
	// terminal instead of claiming success, the same handshake spawn uses.
	if out.FocusMode != "" {
		resp["focus_mode"] = out.FocusMode
		if out.FocusMode == "browser" {
			resp["focus_ws"] = out.FocusWS
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// scribeSummonGranter records the trusted actor class, any sudo lineage for
// permissions.grant, and one server-minted correlation id on every birth-time
// permission row. The id is not an authorization token, and no caller-supplied
// value enters it.
func scribeSummonGranter(r *http.Request, spawnerConvID string, sudoGrantID int64, correlationID string) string {
	actor := granterLabel(spawnerConvID)
	if spawnerConvID != "" && sudoGrantID != 0 {
		actor = fmt.Sprintf("%s:via-sudo:grant-id=%d", spawnerConvID, sudoGrantID)
	}
	if p := peerFromContext(r.Context()); p != nil && p.DashboardHuman {
		actor = dashboardGranter
	}
	return actor + ":scribe-summon:correlation-id=" + correlationID
}

// canonicalScribeScope validates and canonicalises the structured reuse key.
// The slash separator is unambiguous because neither component may contain
// one. Raw briefs/template bodies never enter the key, name, cwd, or pane path.
func canonicalScribeScope(scope *scribeReuseScope) (string, string) {
	if scope == nil {
		return "", ""
	}
	kind := strings.TrimSpace(scope.Kind)
	id := strings.TrimSpace(scope.ID)
	if kind == "" {
		return "", "scope.kind is required"
	}
	if len(kind) > maxScribeScopeKindLen || !scribeScopePartPattern.MatchString(kind) {
		return "", fmt.Sprintf("scope.kind must match %s and be at most %d characters", scribeScopePartPattern, maxScribeScopeKindLen)
	}
	if len(id) > maxScribeScopeIDLen || (id != "" && !scribeScopePartPattern.MatchString(id)) {
		return "", fmt.Sprintf("scope.id must be empty or match %s and be at most %d characters", scribeScopePartPattern, maxScribeScopeIDLen)
	}
	return kind + "/" + id, ""
}

// handleDashboardScribeAPI is the cookie-auth /api twin: the dashboard cookie +
// Origin pin is the human-consent layer, so it stamps a synthetic human peer
// and delegates to the shared handler (same pattern as dashboardSpawnInGroup).
// A dashboard summon starts the scribe in tmux only, like a regular spawn, and
// never pops a native window over the web UI: the browser terminal pane is
// its surface unless the caller has its own (Background).
func handleDashboardScribeAPI(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	summonScribeHTTP(w, asDashboardHumanPeer(r), scribeFocusBrowser)
}

// scribeSummonMu serializes summons so two near-simultaneous clicks cannot
// race on the UNIQUE group-name insert.
// Summons are rare human actions, so a global lock costs nothing.
var scribeSummonMu sync.Mutex

// summonScribe is the reusable core: ensure the scribe-kind group, reuse one
// exact compatible structured scope when requested, or spawn a fresh uniquely
// named agent in the shared pre-trusted workdir with birth-time grants. focus
// says how the scribe's terminal surfaces.
func summonScribe(name, titleBase, sourceID string, overrides map[string]db.PermissionOverride, brief string, exclusive bool, focus scribeFocus, scopeKey, taskURL, taskLabel, granter, spawnerConvID string) (*scribeOutcome, bool, *spawnFailure) {
	var current *selectedStewardLaunch
	if name == stewardGroupName {
		var err error
		current, err = selectedSteward(sourceID)
		if err != nil {
			return nil, false, &spawnFailure{Status: http.StatusConflict, Kind: "steward_source", Msg: err.Error()}
		}
	}

	g, fail := ensureScribeGroup(name)
	if fail != nil {
		return nil, false, fail
	}

	// Dead sessions are no longer doing useful parallel work. Preserve the old
	// cleanup behavior by unlinking them, while every live scribe stays in the
	// group and continues its independent editing task.
	// A Steward's group is pruned once its replacement exists: adoptSummonedSteward.
	if g.Name != stewardGroupName {
		pruneDeadScribes(g)
	}
	if scopeKey != "" && (current == nil || current.onlineConv != "") {
		onlyConv := ""
		if current != nil {
			onlyConv = current.onlineConv
		}
		if reused, reuseFail := reuseScopedScribe(g, scopeKey, onlyConv, overrides, brief, taskURL, taskLabel, focus); reused != nil || reuseFail != nil {
			return reused, reused != nil, reuseFail
		}
		if current != nil {
			return nil, false, &spawnFailure{Status: http.StatusConflict, Kind: "steward_source", Msg: "The current Steward is running and cannot be reused. Stop it before starting fresh."}
		}
	}

	if current == nil {
		stampScribeProfileFromConfig(g)
	} else {
		titleBase = current.name
	}

	// The shared scribe workdir is fixed: a scribe always runs there. It is
	// created only once the launch has resolved, so a refused summon leaves
	// nothing behind.
	cwd, ok := scribeWorkdir()
	if !ok {
		return nil, false, &spawnFailure{Status: http.StatusInternalServerError, Kind: "home", Msg: "resolve home directory for scribe workdir"}
	}
	// A Steward starts in the operator's steward.dir when one is set. It is
	// the operator's own directory, so it must already exist: the daemon
	// creates only its own scribe workdir.
	stewardDir := ""
	if current != nil {
		stewardDir, cwd = current.dir, current.dir
	} else if g.Name == stewardGroupName {
		if dir, fail := configuredStewardDir(); fail != nil {
			return nil, false, fail
		} else if dir != "" {
			stewardDir, cwd = dir, dir
		}
	}

	// executeSpawn enrolls the scribe into its group, applies the birth-time
	// grants (enrollSpawnedConv), delivers the brief to its inbox and —
	// AutoFocus, for a native non-exclusive summon — opens its terminal window.
	// Synchronous (Async left false) so the conv-id materialises for the
	// grants + the response.
	p := spawnParams{
		Name:                uniqueScribeName(cmp.Or(titleBase, name)),
		Role:                scribeScopeRole(scopeKey),
		Descr:               scribeScopeDescr(scopeKey),
		TaskURL:             taskURL,
		TaskLabel:           taskLabel,
		Cwd:                 cwd,
		InitialMessage:      brief,
		AutoFocus:           !exclusive && focus == scribeFocusNative,
		PermissionOverrides: overrides,
		PermissionGranter:   granter,
		SpawnedByConv:       spawnerConvID,
	}
	// The same launch resolution as a trigger worker: the default profile
	// tiers, then the group's sandbox profiles and environment (Q8). With
	// nothing configured the scribe launches with no sandbox snapshot, as it
	// always has.
	//
	// It is not checked against the summoning agent's own sandbox. A scribe's
	// sandbox is the operator's policy for the scribe group, not something
	// the summoner hands it, and a scribe was never contained in its summoner.
	// Containing it now would refuse summons from every agent that launched
	// with no snapshot or with profiles omitted (a Steward started before any
	// profile was configured) as soon as a workspace profile is added.
	if current != nil {
		current.apply(&p)
	}
	if fail := resolveManagedLaunch(g, &p, "", true); fail != nil {
		return nil, false, fail
	}
	if denial := fixedWorkdirDenial(p.EffectiveSandbox, cwd); denial != "" {
		return nil, false, &spawnFailure{Status: http.StatusUnprocessableEntity, Kind: "sandbox_denies_workdir", Msg: fmt.Sprintf(
			"cannot summon into group %q: %s, and this scribe works in %s. "+
				"Remove the deny, or change the sandbox profile assigned to the group or the workspace",
			g.Name, denial, cwd)}
	}
	if stewardDir == "" {
		if _, fail := ensureScribeWorkdir(); fail != nil {
			return nil, false, fail
		}
	}
	// Pre-trust the workdir for the harness this scribe launches on, so its
	// detached pane comes up without a folder-trust prompt (JOH-369). The
	// harness comes from the resolution above, so the seed and the launch
	// agree by construction.
	if stewardDir == "" || !trustsTooWide(stewardDir) {
		seedScribeDirTrust(harnessOrDefault(p.Harness), cwd)
	}
	outcome, spawnFail := executeSpawn(g, p)
	if spawnFail != nil {
		return nil, false, spawnFail
	}
	if exclusive {
		if err := enforceExclusiveScribeOverrides(outcome.ConvID, overrides, granter); err != nil {
			killScribeSession(outcome.ConvID)
			return nil, false, &spawnFailure{Status: http.StatusInternalServerError, Kind: "permission",
				Msg: "capability-reducing scribe stopped after permission override failure: " + err.Error()}
		}
	}
	if scopeKey == stewardScopeKind+"/" {
		recordStewardOffer(outcome.ConvID, overrides)
		if cfg, err := config.LoadShared(); err == nil {
			autoFetchKnowledgeSource(cfg)
		}
	}
	if scopeKey == stewardScopeKind+"/" {
		inheritStewardCarriedSudo(outcome.ConvID)
	}
	out := &scribeOutcome{Name: p.Name, ConvID: outcome.ConvID, FocusMode: outcome.FocusMode}
	if outcome.FocusMode == "browser" {
		aid := outcome.AgentID
		if aid == "" {
			aid = peerAgentID(outcome.ConvID)
		}
		out.FocusWS = spawnFocusWSPath(outcome.Label, aid)
	}
	if exclusive || focus != scribeFocusNative {
		focusScribe(outcome.ConvID, out, focus)
	}
	return out, false, nil
}

// scribeRole and stewardRole are what the members' lists call such an agent. No code goes by
// them; a schedule or a standing order that the operator limited to a role does.
const (
	scribeRole  = "scribe"
	stewardRole = "steward"
)

func scribeScopeRole(scopeKey string) string {
	switch scopeKey {
	case "":
		return ""
	case stewardScopeKind + "/":
		return stewardRole
	}
	return scribeRole
}

func scribeScopeDescr(scopeKey string) string {
	if scopeKey == "" {
		return ""
	}
	return scribeScopeDescrPrefix + scopeKey
}

// storedMemberDescr is db.ShownMemberDescr the other way, for what comes back from a reader.
func storedMemberDescr(g *db.AgentGroup, descr string) string {
	if strings.TrimSpace(descr) == db.StewardShownDescr && g.Name == stewardGroupName && isScribeGroup(g) {
		return db.StewardMemberDescr
	}
	return descr
}

// reuseScopedScribe returns the one alive, active, permission-compatible
// scribe for scopeKey. The caller holds scribeSummonMu, making lookup plus
// potential spawn idempotent across concurrent clicks.
func reuseScopedScribe(g *db.AgentGroup, scopeKey, onlyConv string, overrides map[string]db.PermissionOverride, brief, taskURL, taskLabel string, focus scribeFocus) (*scribeOutcome, *spawnFailure) {
	members, err := db.ListAgentGroupMembers(g.ID)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "group", Msg: "list reusable scribes: " + err.Error()}
	}
	wantDescr := scribeScopeDescr(scopeKey)
	for _, member := range members {
		if onlyConv != "" && member.ConvID != onlyConv {
			continue
		}
		if member.Descr != wantDescr || pickAliveSession(member.ConvID) == nil {
			continue
		}
		state, err := db.AgentState(member.ConvID)
		if err != nil || state != db.AgentStateActive {
			continue
		}
		// Compare the full override shape, scope included: a candidate whose
		// grant is narrower (or wider) than the one being summoned is a
		// different capability set and must not be reused.
		current, err := agentPermissionOverrides(member.ConvID)
		if err != nil || !maps.Equal(current, overrides) {
			continue
		}
		// Sudo changes the effective capability set and wins over permanent
		// denies. Treat an elevated candidate as incompatible instead of
		// revoking another agent's grants: scribe callers hold grant authority,
		// not the distinct permissions.revoke authority.
		activeSudo, err := db.ListActiveSudoGrants(member.ConvID)
		if err != nil || len(activeSudo) != 0 {
			continue
		}
		if taskURL != "" {
			agentID, err := db.AgentIDForConv(member.ConvID)
			if err != nil || agentID == "" {
				return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "task_ref", Msg: "resolve reusable scribe task reference"}
			}
			if _, err := db.SetAgentTaskRef(agentID, taskURL, taskLabel); err != nil {
				return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "task_ref", Msg: "refresh reusable scribe task reference: " + err.Error()}
			}
		}
		subject := "Scribe scope refreshed"
		if scribeScopeRole(scopeKey) == stewardRole {
			subject = "Steward brief refreshed"
		}
		_, err = queueAgentMessage(&db.AgentMessage{
			GroupID:      g.ID,
			FromConv:     "",
			ToConv:       member.ConvID,
			Subject:      subject,
			Body:         brief,
			ToRecipients: []string{member.ConvID},
		})
		if err != nil {
			return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "brief", Msg: "refresh reusable scribe context: " + err.Error()}
		}
		out := &scribeOutcome{Name: agentwire.FreshTitle(member.ConvID), ConvID: member.ConvID}
		focusScribe(member.ConvID, out, focus)
		return out, nil
	}
	return nil, nil
}

// scribeWorkdir returns the ONE shared workdir all scribes spawn into,
// ~/.tclaude/scribe. Deliberately flat and shared across every scribe kind
// (JOH-369, revised from a per-name dir): a per-name dir would fire the
// harness's folder-trust prompt once PER scribe kind (every future JOH-362
// scribe — profiles, roles, … — re-prompting), whereas one shared path is
// trusted ONCE, ever. Still stable (not a per-summon temp dir), so a scribe's
// CC conversation — which is cwd-bound — starts from the same place and the
// path-attached trust holds. Accepted trade-off: all scribes share this
// dir's CC per-project memory (a shared "scribe house" know-how; revisit
// per-kind isolation only if cross-contamination ever bites).
func scribeWorkdir() (string, bool) {
	dir := config.ConfigDir() // ~/.tclaude, or "" if home can't be resolved
	if dir == "" {
		return "", false
	}
	return filepath.Join(dir, "scribe"), true
}

// configuredStewardDir is the operator's steward.dir, or "" when unset. A set
// directory that is missing or not a directory refuses the summon, rather than
// quietly starting the Steward somewhere else.
func configuredStewardDir() (string, *spawnFailure) {
	cfg, err := config.LoadShared()
	if err != nil {
		return "", &spawnFailure{Status: http.StatusInternalServerError, Kind: "config", Msg: err.Error()}
	}
	if cfg.Steward == nil || strings.TrimSpace(cfg.Steward.Dir) == "" {
		return "", nil
	}
	dir, err := resolveStewardDir(cfg.Steward.Dir)
	if err != nil {
		return "", &spawnFailure{Status: http.StatusUnprocessableEntity, Kind: "steward_dir", Msg: err.Error() + ": change it in Config > Steward"}
	}
	return dir, nil
}

// resolveStewardDir validates an operator-owned directory without creating it.
// The harness sees the resolved cwd, so sandbox checks key on it too.
func resolveStewardDir(raw string) (string, error) {
	dir := chosenFolder(strings.TrimSpace(raw))
	if !filepath.IsAbs(dir) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", errors.New("choose an absolute directory or a path starting with ~/")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("cannot resolve Steward directory %s: %w", dir, err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("the Steward's start directory %s is not a directory on this machine", dir)
	}
	return resolved, nil
}

// trustsTooWide reports a directory whose pre-trust would reach well past the
// Steward: the home directory or one of its ancestors. A harness may treat an
// ancestor's trust as covering every folder under it, so these are not seeded;
// the pane may ask once instead.
func trustsTooWide(dir string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return dir == string(filepath.Separator)
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	rel, err := filepath.Rel(dir, home)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

// ensureScribeWorkdir resolves and creates the shared scribe workdir. 0700:
// it's a private per-user scratch dir agents operate in — no need for group /
// other access.
func ensureScribeWorkdir() (string, *spawnFailure) {
	dir, ok := scribeWorkdir()
	if !ok {
		return "", &spawnFailure{Status: http.StatusInternalServerError, Kind: "home", Msg: "resolve home directory for scribe workdir"}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", &spawnFailure{Status: http.StatusInternalServerError, Kind: "workdir", Msg: "create scribe workdir: " + err.Error()}
	}
	return dir, nil
}

// stampScribeProfileFromConfig points the scribe group's default spawn profile
// at config.scribe.profile (JOH-371), so the existing group-default-profile
// resolution launches the fresh scribe on that profile with ZERO new spawn
// logic: resolveManagedLaunch resolves the launch from it, and the trust
// pre-seed takes that resolved harness, so the trust seed can never target a
// different harness than the spawn (the coupling JOH-369 introduced).
//
// Re-stamped on every fresh summon so it tracks a config edit between summons;
// "" clears the stamp (harness default). A name whose profile was
// deleted/renamed is stamped as-is and self-heals to the default at resolution
// time (groupDefaultProfile → nil), mirroring `tclaude ask`'s live self-heal.
// Called on every fresh summon; a compatible reuse keeps its running profile.
//
// Best-effort: a config-load or DB-write failure logs and leaves the group's
// existing default profile in place (worst case the scribe launches on the
// previously-stamped profile, or the harness default), never a failed summon.
// The in-memory g.DefaultProfile is updated on success so the trust seed and
// spawn this same summon runs observe the new stamp without a group reload.
func stampScribeProfileFromConfig(g *db.AgentGroup) {
	cfg, err := config.Load()
	if err != nil {
		// config.Load already degraded to defaults; keep the group's current
		// default rather than clearing it on a transient/corrupt-file error.
		slog.Warn("scribe: load config for profile stamp failed; keeping group default",
			"group", g.Name, "error", err)
		return
	}
	profile := cfg.ScribeProfileName()
	if g.Name == stewardGroupName {
		profile = cfg.StewardProfile()
	}
	if g.DefaultProfile == profile {
		return // already stamped — idempotent, skip the write
	}
	if _, err := db.SetAgentGroupDefaultProfile(g.Name, profile); err != nil {
		slog.Warn("scribe: stamp default profile failed; keeping group default",
			"group", g.Name, "profile", profile, "error", err)
		return
	}
	g.DefaultProfile = profile
}

// seedScribeDirTrust pre-trusts the shared scribe workdir for the given harness
// so a detached scribe pane never freezes on a folder-trust prompt (JOH-369).
// Best-effort by design: a failure logs and the summon proceeds — the worst
// case is a single one-time trust dialog the human clears via the pane's focus
// button, never a failed summon. Human-consented by construction: it only ever
// pre-trusts the daemon-created scribe dir or the Steward's steward.dir, which
// only the operator sets (Config is a dashboard-only surface), never a
// caller-supplied path.
func seedScribeDirTrust(harnessName, dir string) {
	switch harnessName {
	case harness.CodexName:
		if err := harness.EnsureCodexDirTrusted(dir); err != nil {
			slog.Warn("scribe: pre-trust codex workdir failed", "dir", dir, "error", err)
		}
	case harness.DefaultName: // "claude"
		// Through the launch-aware path, not the top-level ~/.claude.json: every
		// tclaude-launched Claude pane reads its config from the state root
		// (session.ApplyClaudeConfigDirEnv), so the trust entry must land in
		// that relocated file — the ambient ~/.claude.json is one the scribe
		// pane never opens.
		if err := session.PretrustClaudeLaunchDir(dir); err != nil {
			slog.Warn("scribe: pre-trust claude workdir failed", "dir", dir, "error", err)
		}
	case harness.CopilotName:
		// Copilot's modal blocks BEFORE the CLI contacts the provider, so a
		// scribe pane that hits it never reaches its first turn at all.
		//
		// This seeds the AMBIENT COPILOT_HOME, which is right for the ordinary
		// summon and is a known gap for one configuration: unlike HOME, which
		// a sandbox profile may not move, COPILOT_HOME is not reserved — so a
		// scribe profile that relocates it would have the daemon seed one file
		// while the pane reads another. The consequence is the same non-fatal
		// degradation as any other failure here (one trust dialog a human
		// clears via the pane's focus button), not a wrong or widened grant.
		// The launch-time path (session.New) does resolve the launch
		// environment; wiring the scribe's profile through to here is a
		// separate change.
		if err := harness.EnsureCopilotDirTrusted(dir); err != nil {
			slog.Warn("scribe: pre-trust copilot workdir failed", "dir", dir, "error", err)
		}
	case harness.GeminiName:
		// Same ambient-environment caveat as Copilot: GEMINI_CLI_HOME can
		// move the trust store, and a scribe profile that moves it is not
		// followed here.
		if err := harness.EnsureGeminiDirTrustedForLaunch(nil, "", dir); err != nil {
			slog.Warn("scribe: pre-trust gemini workdir failed", "dir", dir, "error", err)
		}
	case harness.PiName:
		// Nothing to seed: pi asks for trust only in a directory carrying
		// project resources (.pi/, .agents/skills), and the daemon-created
		// scribe dir has none.
	case harness.VibeName:
		// Same ambient-environment caveat: VIBE_HOME can move the store.
		if err := harness.EnsureVibeDirTrustedForLaunch(nil, dir); err != nil {
			slog.Warn("scribe: pre-trust vibe workdir failed", "dir", dir, "error", err)
		}
	default:
		// A harness with no known trust store (or one added later without a
		// seeding path wired here). Skip rather than guess — the pane may raise
		// a one-time trust prompt the human clears via its focus button.
		slog.Warn("scribe: no dir-trust seeding for harness; pane may prompt once",
			"harness", harnessName, "dir", dir)
	}
}

// ensureScribeGroup returns the shared scribe-kind group, creating it on first
// summon. The group may contain multiple concurrently active scribes.
//
// It fails closed on a NON-scribe group of the same name: the caller supplies
// the name, so without this a summon whose name collided with a real working
// group would resolve that group and spawn a privileged stray scribe into it.
// Verifying the scribe-group marker
// before touching an existing group keeps the summon operating only on groups
// this machinery created.
func ensureScribeGroup(name string) (*db.AgentGroup, *spawnFailure) {
	g, err := db.GetAgentGroupByName(name)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "group", Msg: "look up scribe group: " + err.Error()}
	}
	if g != nil {
		if !isScribeGroup(g) {
			return nil, &spawnFailure{Status: http.StatusConflict, Kind: "group",
				Msg: fmt.Sprintf("a non-scribe group named %q already exists — rename or remove it to summon a scribe by that name", name)}
		}
		return g, nil
	}
	id, err := db.CreateAgentGroup(name, scribeGroupDescr)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "group", Msg: "create scribe group: " + err.Error()}
	}
	g, err = db.GetAgentGroupByID(id)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "group", Msg: "reload scribe group: " + err.Error()}
	}
	if g == nil {
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "group", Msg: "scribe group vanished after create"}
	}
	return g, nil
}

// isScribeGroup reports whether g is a group this machinery created (marked by
// its descr), so a summon never spawns into a same-named foreign group.
// The descr is stamped at creation and nothing in the scribe path rewrites it; a
// human who edits it just makes future summons fail closed (safe), not misfire.
func isScribeGroup(g *db.AgentGroup) bool {
	return g != nil && g.Descr == scribeGroupDescr
}

// uniqueScribeName makes each summon individually addressable while retaining
// a normalized form of the caller-supplied base as a recognizable prefix. The
// suffix budget is reserved before truncation so the result always clears the
// same 64-byte safe-name gate used by spawn and rename. newApprovalID is a
// cryptographically random 32-hex token; eight characters are ample here
// because this name is cosmetic and the conversation ID remains authoritative.
func uniqueScribeName(base string) string {
	const suffixLen = 9 // '-' + eight hex characters
	prefix := agentwire.NormalizeSpawnName(base)
	if len(prefix) > agentwire.MaxSpawnNameLen-suffixLen {
		prefix = strings.TrimRight(prefix[:agentwire.MaxSpawnNameLen-suffixLen], "-")
	}
	if prefix == "" {
		prefix = "scribe"
	}
	return prefix + "-" + newApprovalID()[:suffixLen-1]
}

// pruneDeadScribes unlinks non-alive members from the shared scribe-kind group.
// Live members are deliberately retained: they may be editing different
// profiles or templates in parallel. Removing membership does not delete the
// old conversation.
func pruneDeadScribes(g *db.AgentGroup, keep ...string) {
	members, err := db.ListAgentGroupMembers(g.ID)
	if err != nil {
		return
	}
	for _, m := range members {
		if pickAliveSession(m.ConvID) != nil || slices.Contains(keep, m.ConvID) {
			continue
		}
		if err := db.RemoveAgentGroupMember(g.ID, m.ConvID); err != nil {
			slog.Warn("scribe: prune dead member failed", "group", g.Name, "conv", short8(m.ConvID), "error", err)
		}
	}
}

// enforceExclusiveScribeOverrides pins the complete capability set after
// enrollment. Exclusive sandbox scribes fail closed on any write error.
func enforceExclusiveScribeOverrides(convID string, overrides map[string]db.PermissionOverride, granter string) error {
	if _, err := db.RevokeSudoGrantsByConv(convID); err != nil {
		return fmt.Errorf("revoke active sudo grants: %w", err)
	}
	if err := db.ApplyAgentPermissionOverrides(convID, overrides, granter, false, false); err != nil {
		slog.Warn("scribe: apply permission overrides failed", "conv", short8(convID), "error", err)
		return fmt.Errorf("apply permission overrides: %w", err)
	}
	return nil
}

func killScribeSession(convID string) {
	if sess := pickAliveSession(convID); sess != nil {
		if err := clcommon.TmuxRun("kill-session", "-t", clcommon.ExactTarget(sess.TmuxSession)); err != nil {
			slog.Error("scribe: failed to kill unsafe capability-reducing scribe", "conv", short8(convID), "error", err)
		}
	}
}

// focusScribe surfaces a live scribe's terminal the way focus says.
func focusScribe(convID string, out *scribeOutcome, focus scribeFocus) {
	switch focus {
	case scribeFocusNative:
		openScribeWindow(convID, out)
	case scribeFocusBrowser:
		if pickAliveSession(convID) != nil {
			out.FocusMode = "browser"
			out.FocusWS = "/api/open-window-ws/" + url.PathEscape(convID)
		}
	case scribeFocusNone:
	}
}

// openScribeWindow opens a terminal attached to the scribe's live session,
// recording the native/browser outcome onto out — the same native-first /
// in-browser-fallback the open-window row action does.
func openScribeWindow(convID string, out *scribeOutcome) {
	sess := pickAliveSession(convID)
	if sess == nil {
		return // caller just confirmed it was alive; a race here is harmless
	}
	if err := openTerminal(openAttachCmd(sess.ID)); err != nil {
		out.FocusMode = "browser"
		out.FocusWS = "/api/open-window-ws/" + url.PathEscape(convID)
		return
	}
	out.FocusMode = "native"
}
