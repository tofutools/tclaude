package agentd

import (
	"encoding/json"
	"log/slog"
	"sort"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// ActionContext describes WHAT a gated request is about, in the typed
// vocabulary the permission registry scopes grants by. It is the other half
// of a scoped grant: the grant says "only for spawn_profile p1", the gate
// site says "this request spawns with p1", and the resolver's winning scope
// is evaluated against it.
//
// The exported fields are one-per-ScopeDim. The two unexported fields identify
// the ownership subject used by the same central permission resolver: they are
// authorization context, not operator-configurable scope dimensions.
//
// The zero value means "the call site said nothing about this action", which
// is exactly how the ~129 gate sites that pass no context behave. A scoped
// grant evaluated against it is never satisfied — see permissionScopeSatisfied.
type ActionContext struct {
	// Group is the target group NAME (the identifier group grants and the
	// dashboard use), not the numeric group id.
	Group     string
	HTTPProxy string
	// TargetAgent is the agent the action acts upon. Phase 2 has no
	// production caller for this dimension; Phase 5 defines the identifier
	// form alongside the lineage table and the @descendants selector.
	TargetAgent string
	// SpawnProfile is the RESOLVED spawn profile name for a spawn — the
	// profile actually used after request/group-default resolution, never
	// the raw request field. Wired up in Phase 4.
	SpawnProfile string
	// SandboxProfile is the sandbox profile a spawn will RESOLVE to, never the
	// raw request field: the caller's explicit selection when it makes one,
	// else the ambient assignment the launch inherits (the group's, else the
	// global one). A grant naming the profile the operator already made the
	// default therefore admits a spawn that does not override it, and a
	// managed cron/trigger spawn — which never selects one — is describable at
	// all. "" (nothing resolves) leaves the dimension undescribed, which a
	// scoped grant cannot satisfy.
	SandboxProfile string
	// ProcessTemplate is the stable, user-authored template id supplied as
	// templateId when creating a run. It deliberately is not a version ref:
	// grants remain useful when a template gets a new stored version.
	ProcessTemplate string
	// Remote is the normalized host/owner/repo key the proxy will contact.
	// URL scheme, credentials, port spelling and a trailing .git are absent.
	Remote string
	// LinearTeam is the Linear team KEY the request acts within — the short
	// prefix of an issue identifier, so "TCL" for TCL-568. Case is irrelevant
	// (the matcher folds it), but it must be a single whole key: a Linear
	// action that spans several teams describes each of them in turn rather
	// than passing a set, so every check is one team against one grant.
	LinearTeam string
	// AWBWorkspace is the AWB workspace KEY the request acts within — the prefix of
	// an issue ID, so "awb" for awb-a3f9c1. Case is irrelevant (the matcher
	// folds it), but it must be a single whole key: an AWB action that spans
	// several workspaces describes each of them in turn rather than passing a
	// set, so every check is one workspace against one grant.
	AWBWorkspace string
	// Resource is the resource acted on as kind:id (drawing_board:plan,
	// process_template:release), "" when the action targets no one resource.
	Resource string
	// Channel is the id of the chat channel acted in.
	Channel string
	// Count is how many the caller would then have of what the slug makes (ScopeDimMax),
	// 0 when the action says nothing of it.
	Count int
	// RemotePeer is the trusted instance ID targeted by a federation action.
	RemotePeer string
	// RemoteGroup is the target group name from that peer's catalog.
	RemoteGroup string

	// structuralGroup is the group whose ownership or membership may confer the requested slug.
	// It is deliberately distinct from Group: Group evaluates an explicit
	// grant's scope, while structuralGroup selects a structural permission source.
	// Keeping both lets an inbound-link mutation describe its group to scoped
	// grants without accidentally treating ownership of the destination as
	// authority over the source's link.
	structuralGroup string
	// targetConv is the live conversation acted on by a whole-agent operation.
	// TargetAgent remains the stable, operator-facing scope value.
	targetConv string
	// affectedConvs, when non-nil, is a stable, precomputed cohort for a bulk
	// whole-agent mutation. Nil means the operation can affect the live roster.
	affectedConvs []string
	// affectedGroups, when non-nil, is a stable, precomputed authorization
	// footprint for an operation such as clone that also creates inherited
	// ownership relationships. It is already deduplicated by the producer.
	affectedGroups []string
	// bulkGroupMemberCoverage asks the central evaluator to require this slug
	// for every current active group containing every affected conversation.
	// Keeping the check inside the evaluator means an uncovered footprint is
	// still eligible for the ordinary one-shot human approval path.
	bulkGroupMemberCoverage bool
	// strictPeerScope admits, for a remote action, only grants whose scope
	// names a peer: no unscoped grant bound to an unrestricted peer, and no
	// agent default. An agent's peer view needs an explicit peer= grant.
	strictPeerScope bool
	// alternatePermission is an ordinary second slug that may authorize the
	// same action. Group-wide views use it to preserve a global agent.* grant
	// while also accepting the dedicated groups.members.* capability.
	alternatePermission string
}

// value projects the context onto one scope dimension. An unknown dimension
// answers "" — the fail-closed reading, since a build that cannot describe a
// dimension cannot claim to satisfy it either.
func (a ActionContext) value(dim ScopeDim) string {
	switch dim {
	case ScopeDimHTTPProxy:
		return a.HTTPProxy
	case ScopeDimGroup:
		return a.Group
	case ScopeDimTargetAgent:
		return a.TargetAgent
	case ScopeDimSpawnProfile:
		return a.SpawnProfile
	case ScopeDimSandboxProfile:
		return a.SandboxProfile
	case ScopeDimProcessTemplate:
		return a.ProcessTemplate
	case ScopeDimRemote:
		return a.Remote
	case ScopeDimLinearTeam:
		return a.LinearTeam
	case ScopeDimAWBWorkspace:
		return a.AWBWorkspace
	case ScopeDimResource:
		return a.Resource
	case ScopeDimChannel:
		return a.Channel
	case ScopeDimMax:
		if a.Count > 0 {
			return strconv.Itoa(a.Count)
		}
		return ""
	case ScopeDimPeer:
		if a.RemotePeer != "" && a.RemoteGroup != "" {
			return a.RemotePeer + "/" + a.RemoteGroup
		}
		return a.RemotePeer
	}
	return ""
}

// actionContextOf reads the optional variadic context the gates accept. The
// variadic shape is what keeps every existing call site compiling untouched;
// callers pass at most one, and a second is ignored rather than merged.
func actionContextOf(actx []ActionContext) ActionContext {
	if len(actx) == 0 {
		return ActionContext{}
	}
	return actx[0]
}

// permScopeEval is the outcome of evaluating one verdict's winning tier
// against an ActionContext.
type permScopeEval struct {
	// Unscoped: the winning tier imposes no constraint, so the decision is
	// byte-for-byte the pre-scope decision. Every grant that exists today is
	// unscoped, which is why Phase 2 changes no existing behaviour.
	Unscoped bool
	// Satisfied: the action may proceed as far as scope is concerned. Always
	// true when Unscoped.
	Satisfied bool
	// Matched renders the scope that authorized the action, for the audit
	// row. Empty when Unscoped (there is no scope to record) or unsatisfied.
	Matched string
	// MatchedDims names the dimensions the authorizing scope actually pinned.
	// A gate whose value has to stay load-bearing past the gate itself — not
	// merely satisfy it once — needs to tell "the operator constrained this
	// dimension" apart from "the value happened to resolve to something". Nil
	// when Unscoped (nothing was pinned) or unsatisfied.
	MatchedDims map[ScopeDim]bool
	// SudoGrantID is the sudo grant that authorized the action, 0 when
	// something the agent holds without it did.
	SudoGrantID int64
}

// evalPermissionScope evaluates a verdict against actx: a sudo grant, or a grant
// that adds, for what its scope covers, and what is below it for the rest. What the agent holds
// without sudo goes first, so that a grant which was not needed is neither
// spent nor named in the audit log.
func evalPermissionScope(v permVerdict, callerConvID string, actx ActionContext) permScopeEval {
	if v.Below != nil && v.Below.Resolution == permAllow {
		if eval := evalPermissionScope(*v.Below, callerConvID, actx); eval.Satisfied {
			return eval
		}
	}
	return evalPermissionTier(v, callerConvID, actx)
}

// evalPermissionTier evaluates one tier's scopes (§5) against actx.
//
// Union within the tier: an agent whose two groups grant the same slug with
// different scopes may act within either. A single UNSCOPED row absorbs the
// tier — union with unscoped is unscoped — which is why an unscoped row wins
// wherever it appears in the list rather than only when it sorts first.
//
// Only this tier is consulted. What is below it counts only when the verdict has
// a Below: a per-agent grant that holds back applies its scope also where a group
// grant is broader, which lets an operator narrow one agent without touching its
// group.
//
// callerConvID is the acting agent, needed by relational @selectors.
func evalPermissionTier(v permVerdict, callerConvID string, actx ActionContext) permScopeEval {
	if v.Resolution != permAllow || actx.RemotePeer != "" && len(v.ScopeJSON) == 0 {
		return permScopeEval{}
	}
	if len(v.ScopeJSON) == 0 {
		return permScopeEval{Unscoped: true, Satisfied: true}
	}
	// Deterministic order so a tier with several matching scopes always
	// records the same one on the audit row.
	raws := append([]string(nil), v.ScopeJSON...)
	sort.Strings(raws)
	out := permScopeEval{}
	for _, raw := range raws {
		scope, err := permissionScopeForEval(raw)
		if err != nil {
			// A row this build cannot decode can never authorize anything.
			// It must NOT read as unscoped: a scope naming a dimension only a
			// newer daemon knows would then widen the grant to a wildcard,
			// which is the exact inversion of what the operator wrote.
			slog.Warn("permissions: undecodable grant scope ignored (fails closed)",
				"source", string(v.Source), "error", err)
			continue
		}
		if actx.RemotePeer != "" && len(scope[ScopeDimPeer]) == 0 {
			continue
		}
		if len(scope) == 0 {
			return permScopeEval{Unscoped: true, Satisfied: true, SudoGrantID: v.SudoGrantID}
		}
		if !out.Satisfied && permissionScopeSatisfied(callerConvID, scope, actx) {
			out.Satisfied = true
			out.SudoGrantID = v.SudoGrantID
			out.Matched = permissionScopeDisplay(scope)
			out.MatchedDims = make(map[ScopeDim]bool, len(scope))
			for dim := range scope {
				out.MatchedDims[dim] = true
			}
		}
	}
	return out
}

// permissionScopeSatisfied applies §4's semantics to one scope: matchers
// within a dimension OR, dimensions AND, an absent dimension is
// unconstrained.
//
// A dimension the call site did not describe fails CLOSED. A scoped grant at
// an un-migrated gate site therefore degrades to "not decided here" — the
// ask-human popup, then 403 — never to a silent allow.
func permissionScopeSatisfied(callerConvID string, scope PermissionScope, actx ActionContext) bool {
	if actx.RemotePeer == "" && len(scope[ScopeDimPeer]) != 0 {
		return false
	}
	if actx.RemotePeer != "" && len(scope[ScopeDimPeer]) == 0 {
		return false
	}
	for dim, matchers := range scope {
		value := actx.value(dim)
		if value == "" {
			return false
		}
		matched := false
		for _, matcher := range matchers {
			if strings.HasPrefix(matcher, "@") {
				if permissionScopeSelectorMatches(callerConvID, dim, matcher, value) {
					matched = true
					break
				}
				continue
			}
			if permissionScopeLiteralMatches(dim, matcher, value) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func permissionScopeLiteralMatches(dim ScopeDim, matcher, value string) bool {
	spec, ok := permissionScopeDimensions[dim]
	if !ok {
		return false
	}
	switch spec.matcher {
	case permissionScopeMatchInstanceID:
		peer, remoteGroup, grouped := strings.Cut(matcher, "/")
		if strings.HasPrefix(peer, db.FederationNodeGroupScopePrefix) {
			target, targetGroup, _ := strings.Cut(value, "/")
			if grouped && targetGroup != remoteGroup {
				return false
			}
			ok, err := db.FederationNodeGroupContainsID(strings.TrimPrefix(peer, db.FederationNodeGroupScopePrefix), target)
			return err == nil && ok
		}
		return matcher == value || (!grouped && strings.HasPrefix(value, peer+"/"))
	case permissionScopeMatchExact, permissionScopeMatchResourceRef, permissionScopeMatchChannelID:
		return matcher == value
	case permissionScopeMatchCount:
		most, count := permissionScopeCount(matcher), permissionScopeCount(value)
		return count > 0 && count <= most
	case permissionScopeMatchRemotePattern:
		pattern := strings.Split(strings.ToLower(strings.Trim(matcher, "/")), "/")
		target := strings.Split(strings.ToLower(strings.Trim(value, "/")), "/")
		return matchRemotePattern(pattern, target)
	case permissionScopeMatchTeamKey, permissionScopeMatchWorkspaceKey:
		return strings.EqualFold(strings.TrimSpace(matcher), strings.TrimSpace(value))
	default:
		return false
	}
}

// permissionScopeEnumerate reads the concrete values a verdict, with what is
// below a sudo grant, admits for ONE enumerable dimension, for a gate whose action spans several at
// once — the Linear proxy's cross-team listings, which need a team universe to
// build a filter from and have no single team to test.
//
// It is a read of what the grant SAYS, never a decision: the caller must still
// put each returned value through the evaluator (permissionScopeSatisfied), so
// a scope that also constrains another dimension still ANDs, and a value the
// tier does not actually admit still fails. Enumerating without that second
// step would widen a conjunction into its first term.
//
// Union across the tier's rows, matching evalPermissionScope. A row this build
// cannot decode contributes nothing — the same fail-closed treatment the
// evaluator gives it. An UNSCOPED row makes the answer meaningless (the tier
// admits every value there is, not a list), so callers must check
// evalPermissionScope(...).Unscoped first; this reports (nil, false) for that
// case rather than an empty list, which would read as "admits nothing".
func permissionScopeEnumerate(v permVerdict, dim ScopeDim) (values []string, enumerated bool) {
	if !permissionScopeDimensions[dim].enumerable {
		return nil, false
	}
	var raws []string
	for _, tier := range v.tiers() {
		if tier.Resolution != permAllow {
			continue
		}
		if len(tier.ScopeJSON) == 0 {
			return nil, false
		}
		raws = append(raws, tier.ScopeJSON...)
	}
	if len(raws) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	for _, raw := range raws {
		scope, err := permissionScopeForEval(raw)
		if err != nil {
			slog.Warn("permissions: undecodable grant scope skipped while enumerating (fails closed)",
				"source", string(v.Source), "dimension", string(dim), "error", err)
			continue
		}
		if len(scope) == 0 {
			return nil, false
		}
		for _, matcher := range scope[dim] {
			// A relational @selector names no concrete value, so a dimension
			// carrying one cannot be enumerated at all. Refusing the whole
			// enumeration (rather than skipping the selector) is the honest
			// answer: a partial list would silently drop authority the grant
			// really carries.
			if strings.HasPrefix(matcher, "@") {
				return nil, false
			}
			if !seen[matcher] {
				seen[matcher] = true
				values = append(values, matcher)
			}
		}
	}
	sort.Strings(values)
	return values, true
}

// permissionScopeSelectorMatches evaluates a relational @selector matcher
// (@descendants / @self-spawned) for callerConvID against a concrete value.
//
// Only target_agent has relational selectors. The caller conv resolves to its
// stable actor at check time, so reincarnation keeps the same ancestry while a
// clone (a new actor with no spawn edge) does not inherit it. Any lookup error
// fails closed: a deliberately narrow grant must never become a wildcard.
func permissionScopeSelectorMatches(callerConvID string, dim ScopeDim, selector, value string) bool {
	if dim != ScopeDimTargetAgent || callerConvID == "" || value == "" {
		return false
	}
	callerAgentID, err := db.AgentIDForConv(callerConvID)
	if err != nil {
		slog.Warn("permissions: selector caller lookup failed (fails closed)",
			"selector", selector, "caller_conv", callerConvID, "error", err)
		return false
	}
	if callerAgentID == "" {
		return false
	}
	var matched bool
	switch selector {
	case "@self-spawned":
		matched, err = db.IsDirectAgentChild(callerAgentID, value)
	case "@descendants":
		matched, err = db.IsAgentDescendant(callerAgentID, value)
	default:
		return false
	}
	if err != nil {
		slog.Warn("permissions: selector lineage lookup failed (fails closed)",
			"selector", selector, "caller_agent", callerAgentID,
			"target_agent", value, "error", err)
		return false
	}
	return matched
}

// permissionScopeForEval decodes a persisted scope row for AUTHORIZATION.
//
// It differs from permissionScopeFromJSON (the display helper) in exactly one
// way, and it is the difference that matters: a value that does not decode is
// an error here, never a silent "unscoped". Empty and "{}" both mean unscoped
// per §4 and answer (nil, nil).
func permissionScopeForEval(raw string) (PermissionScope, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	scope, _, err := parsePermissionScope(json.RawMessage(raw))
	if err != nil {
		return nil, err
	}
	return scope, nil
}
