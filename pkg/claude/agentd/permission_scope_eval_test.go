package agentd

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// Every dimension the scope parser accepts must be projectable from an
// ActionContext. A dimension without a field would silently evaluate as
// "call site said nothing" forever — a grant an operator can write and the
// gate can never satisfy.
func TestActionContextCoversEveryScopeDimension(t *testing.T) {
	full := ActionContext{
		Group:           "g",
		HTTPProxy:       "service",
		TargetAgent:     "a",
		SpawnProfile:    "p",
		SandboxProfile:  "s",
		ProcessTemplate: "t",
		Remote:          "github.com/acme/repo",
		LinearTeam:      "TCL",
		AWBWorkspace:    "awb",
		Resource:        "drawing_board:b",
		RemotePeer:      "inst_x",
		Channel:         "ch_0123456789ab",
		Count:           1,
	}
	for dim := range permissionScopeDimensions {
		if full.value(dim) == "" {
			t.Errorf("ActionContext.value(%q) = \"\": add a field for this dimension", dim)
		}
	}
}

func TestEvalPermissionScope(t *testing.T) {
	allow := func(scopes ...string) permVerdict {
		return permVerdict{Resolution: permAllow, Source: permSourceGroup, ScopeJSON: scopes}
	}
	for _, tc := range []struct {
		name          string
		verdict       permVerdict
		actx          ActionContext
		wantUnscoped  bool
		wantSatisfied bool
		wantMatched   string
	}{
		{name: "no scope rows is unscoped",
			verdict: allow(), wantUnscoped: true, wantSatisfied: true},
		{name: "empty scope row is unscoped",
			verdict: allow(""), wantUnscoped: true, wantSatisfied: true},
		{name: "empty object is unscoped",
			verdict: allow("{}"), wantUnscoped: true, wantSatisfied: true},
		{name: "single dimension matches",
			verdict: allow(`{"group":["dev"]}`), actx: ActionContext{Group: "dev"},
			wantSatisfied: true, wantMatched: "group=dev"},
		{name: "single dimension mismatches",
			verdict: allow(`{"group":["dev"]}`), actx: ActionContext{Group: "prod"}},
		{name: "context omits the constrained dimension",
			verdict: allow(`{"group":["dev"]}`)},
		{name: "matchers within a dimension OR",
			verdict: allow(`{"group":["dev","qa"]}`), actx: ActionContext{Group: "qa"},
			wantSatisfied: true, wantMatched: "group=dev,qa"},
		{name: "dimensions AND",
			verdict:       allow(`{"group":["dev"],"spawn_profile":["locked"]}`),
			actx:          ActionContext{Group: "dev", SpawnProfile: "locked"},
			wantSatisfied: true, wantMatched: "group=dev spawn_profile=locked"},
		{name: "one failing dimension fails the whole scope",
			verdict: allow(`{"group":["dev"],"spawn_profile":["locked"]}`),
			actx:    ActionContext{Group: "dev", SpawnProfile: "open"}},
		{name: "one missing dimension fails the whole scope",
			verdict: allow(`{"group":["dev"],"spawn_profile":["locked"]}`),
			actx:    ActionContext{Group: "dev"}},
		{name: "absent dimension is unconstrained",
			verdict:       allow(`{"group":["dev"]}`),
			actx:          ActionContext{Group: "dev", SpawnProfile: "anything"},
			wantSatisfied: true, wantMatched: "group=dev"},
		{name: "tier scopes union: first row",
			verdict: allow(`{"group":["dev"]}`, `{"group":["qa"]}`), actx: ActionContext{Group: "dev"},
			wantSatisfied: true, wantMatched: "group=dev"},
		{name: "tier scopes union: second row",
			verdict: allow(`{"group":["dev"]}`, `{"group":["qa"]}`), actx: ActionContext{Group: "qa"},
			wantSatisfied: true, wantMatched: "group=qa"},
		{name: "tier scopes union: neither row",
			verdict: allow(`{"group":["dev"]}`, `{"group":["qa"]}`), actx: ActionContext{Group: "prod"}},
		{name: "unscoped row absorbs the tier even when it sorts last",
			verdict: allow(`{"group":["dev"]}`, ""), actx: ActionContext{Group: "prod"},
			wantUnscoped: true, wantSatisfied: true},
		{name: "undecodable dimension fails closed, never unscoped",
			verdict: allow(`{"mystery":["x"]}`), actx: ActionContext{Group: "dev"}},
		{name: "malformed json fails closed, never unscoped",
			verdict: allow(`{`), actx: ActionContext{Group: "dev"}},
		{name: "undecodable row does not shadow a satisfiable sibling",
			verdict: allow(`{"mystery":["x"]}`, `{"group":["dev"]}`), actx: ActionContext{Group: "dev"},
			wantSatisfied: true, wantMatched: "group=dev"},
		{name: "selector with unknown caller fails closed",
			verdict: allow(`{"target_agent":["@descendants"]}`), actx: ActionContext{TargetAgent: "agt_1"}},
		{name: "exact matcher beside a selector still matches",
			verdict: allow(`{"target_agent":["@descendants","agt_1"]}`), actx: ActionContext{TargetAgent: "agt_1"},
			wantSatisfied: true, wantMatched: "target_agent=@descendants,agt_1"},
		{name: "remote matcher uses slash-segmented wildcard",
			verdict: allow(`{"remote":["github.com/tofutools/*"]}`), actx: ActionContext{Remote: "github.com/tofutools/tclaude"},
			wantSatisfied: true, wantMatched: "remote=github.com/tofutools/*"},
		{name: "remote matcher is case insensitive",
			verdict: allow(`{"remote":["GitHub.com/TofuTools/*"]}`), actx: ActionContext{Remote: "github.com/tofutools/tclaude"},
			wantSatisfied: true, wantMatched: "remote=GitHub.com/TofuTools/*"},
		{name: "remote matcher shorter pattern is a prefix",
			verdict: allow(`{"remote":["github.com/tofutools"]}`), actx: ActionContext{Remote: "github.com/tofutools/tclaude"},
			wantSatisfied: true, wantMatched: "remote=github.com/tofutools"},
		{name: "remote matcher is segment-wise",
			verdict: allow(`{"remote":["github.com/tofu"]}`), actx: ActionContext{Remote: "github.com/tofutools/tclaude"}},
		{name: "remote matcher fails closed without Remote context",
			verdict: allow(`{"remote":["github.com/tofutools/*"]}`)},
		{name: "linear_team matcher is case insensitive",
			verdict: allow(`{"linear_team":["tcl"]}`), actx: ActionContext{LinearTeam: "TCL"},
			wantSatisfied: true, wantMatched: "linear_team=tcl"},
		{name: "linear_team matchers within the dimension OR",
			verdict: allow(`{"linear_team":["TCL","JOH"]}`), actx: ActionContext{LinearTeam: "joh"},
			wantSatisfied: true, wantMatched: "linear_team=JOH,TCL"},
		{name: "linear_team matcher is whole-key, never a prefix",
			verdict: allow(`{"linear_team":["TCL"]}`), actx: ActionContext{LinearTeam: "TCLX"}},
		{name: "linear_team matcher fails closed without LinearTeam context",
			verdict: allow(`{"linear_team":["TCL"]}`)},
		{name: "deny satisfies nothing",
			verdict: permVerdict{Resolution: permDeny, Source: permSourceOverride}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := evalPermissionScope(tc.verdict, "caller-conv", tc.actx)
			if got.Unscoped != tc.wantUnscoped {
				t.Errorf("Unscoped = %v, want %v", got.Unscoped, tc.wantUnscoped)
			}
			if got.Satisfied != tc.wantSatisfied {
				t.Errorf("Satisfied = %v, want %v", got.Satisfied, tc.wantSatisfied)
			}
			if got.Matched != tc.wantMatched {
				t.Errorf("Matched = %q, want %q", got.Matched, tc.wantMatched)
			}
		})
	}
}

// permissionScopeEnumerate is the one read path that answers with what a grant
// SAYS rather than with a decision, so its fail-closed edges matter as much as
// its happy path: every "false" here is a case where reading the list anyway
// would hand a caller authority the grant does not carry.
func TestPermissionScopeEnumerate(t *testing.T) {
	allow := func(scopes ...string) permVerdict {
		return permVerdict{Resolution: permAllow, Source: permSourceGroup, ScopeJSON: scopes}
	}
	for _, tc := range []struct {
		name           string
		verdict        permVerdict
		dim            ScopeDim
		want           []string
		wantEnumerated bool
	}{
		{name: "single row", verdict: allow(`{"linear_team":["TCL"]}`),
			dim: ScopeDimLinearTeam, want: []string{"TCL"}, wantEnumerated: true},
		{name: "rows union and sort", verdict: allow(`{"linear_team":["JOH"]}`, `{"linear_team":["TCL","JOH"]}`),
			dim: ScopeDimLinearTeam, want: []string{"JOH", "TCL"}, wantEnumerated: true},
		{name: "a scope with no such dimension enumerates empty",
			verdict: allow(`{"group":["dev"]}`), dim: ScopeDimLinearTeam, wantEnumerated: true},
		{name: "an unscoped row makes the answer meaningless",
			verdict: allow(`{"linear_team":["TCL"]}`, ""), dim: ScopeDimLinearTeam},
		{name: "no rows at all is unscoped, not an empty set",
			verdict: allow(), dim: ScopeDimLinearTeam},
		{name: "an undecodable row contributes nothing",
			verdict: allow(`{`, `{"linear_team":["TCL"]}`),
			dim:     ScopeDimLinearTeam, want: []string{"TCL"}, wantEnumerated: true},
		{name: "a non-enumerable dimension refuses outright",
			verdict: allow(`{"remote":["github.com/acme/*"]}`), dim: ScopeDimRemote},
		{name: "a selector cannot be enumerated",
			verdict: allow(`{"target_agent":["@descendants"]}`), dim: ScopeDimTargetAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, enumerated := permissionScopeEnumerate(tc.verdict, tc.dim)
			assert.Equal(t, tc.wantEnumerated, enumerated)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestEvalPermissionScopeLineageSelectors(t *testing.T) {
	setupTestDB(t)
	caller, _, err := db.EnsureAgentForConv("selector-caller-old", "spawn")
	require.NoError(t, err)
	direct, _, err := db.EnsureAgentForConv("selector-direct", "spawn")
	require.NoError(t, err)
	grandchild, _, err := db.EnsureAgentForConv("selector-grandchild", "spawn")
	require.NoError(t, err)
	unrelated, _, err := db.EnsureAgentForConv("selector-unrelated", "spawn")
	require.NoError(t, err)
	require.NoError(t, db.RecordAgentLineage(direct, caller, time.Now()))
	require.NoError(t, db.RecordAgentLineage(grandchild, direct, time.Now()))

	allow := func(selector string) permVerdict {
		return permVerdict{Resolution: permAllow, Source: permSourceOverride,
			ScopeJSON: []string{`{"target_agent":["` + selector + `"]}`}}
	}
	for _, tc := range []struct {
		name     string
		selector string
		target   string
		want     bool
	}{
		{"self-spawned direct", "@self-spawned", direct, true},
		{"self-spawned excludes grandchild", "@self-spawned", grandchild, false},
		{"descendants direct", "@descendants", direct, true},
		{"descendants transitive", "@descendants", grandchild, true},
		{"descendants excludes unrelated", "@descendants", unrelated, false},
		{"descendants excludes self", "@descendants", caller, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := evalPermissionScope(allow(tc.selector), "selector-caller-old",
				ActionContext{TargetAgent: tc.target})
			assert.Equal(t, tc.want, got.Satisfied)
		})
	}

	_, _, err = db.EnsureAgentForConv("selector-caller-new", "session-start")
	require.NoError(t, err)
	_, err = db.RotateAgentConv("selector-caller-old", "selector-caller-new", "reincarnate")
	require.NoError(t, err)
	got := evalPermissionScope(allow("@descendants"), "selector-caller-new",
		ActionContext{TargetAgent: grandchild})
	assert.True(t, got.Satisfied, "the successor resolves to the same stable parent actor")
}

// The matched scope lands on an audit row, so a tier where several scopes
// would admit the action must always name the same one.
func TestEvalPermissionScopeMatchedIsDeterministic(t *testing.T) {
	v := permVerdict{Resolution: permAllow, Source: permSourceGroup,
		ScopeJSON: []string{`{"group":["qa","dev"]}`, `{"group":["dev"]}`}}
	first := evalPermissionScope(v, "caller", ActionContext{Group: "dev"}).Matched
	for i := 0; i < 20; i++ {
		reordered := permVerdict{Resolution: permAllow, Source: permSourceGroup,
			ScopeJSON: []string{`{"group":["dev"]}`, `{"group":["qa","dev"]}`}}
		if got := evalPermissionScope(reordered, "caller", ActionContext{Group: "dev"}).Matched; got != first {
			t.Fatalf("matched scope depends on row order: %q vs %q", got, first)
		}
	}
	if first == "" {
		t.Fatal("expected a matched scope")
	}
}

// Precedence is unchanged by scopes: the winning tier decides, and the scope
// it carries out is the winning tier's — never a broader one from below.
func TestResolvePermissionVerdictFromCarriesWinningTierScope(t *testing.T) {
	const slug = PermGroupsMembersSpawn
	for _, tc := range []struct {
		name           string
		src            permSources
		defaultAllowed bool
		wantResolution core.PermResolution
		wantSource     permSource
		wantScopes     []string
	}{
		{
			name: "sudo scope wins over a narrower override",
			src: permSources{resolvable: true,
				sudo:     map[string][]sudoPermSource{slug: {{ID: 7, ScopeJSON: `{"group":["dev"]}`}}},
				override: map[string]overridePermSource{slug: {Effect: db.PermEffectGrant, ScopeJSON: `{"group":["qa"]}`}},
				group:    map[string][]string{slug: {""}}},
			wantResolution: permAllow, wantSource: permSourceSudo, wantScopes: []string{`{"group":["dev"]}`},
		},
		{
			name: "override narrows below a broader group grant",
			src: permSources{resolvable: true,
				override: map[string]overridePermSource{slug: {Effect: db.PermEffectGrant, ScopeJSON: `{"group":["dev"]}`}},
				group:    map[string][]string{slug: {""}}},
			wantResolution: permAllow, wantSource: permSourceOverride, wantScopes: []string{`{"group":["dev"]}`},
		},
		{
			name: "deny beats a scoped group allow and carries no scope",
			src: permSources{resolvable: true,
				override: map[string]overridePermSource{slug: {Effect: db.PermEffectDeny}},
				group:    map[string][]string{slug: {`{"group":["dev"]}`}}},
			wantResolution: permDeny, wantSource: permSourceOverride,
		},
		{
			name: "every group row in the winning tier is carried",
			src: permSources{resolvable: true,
				group: map[string][]string{slug: {`{"group":["dev"]}`, `{"group":["qa"]}`}}},
			wantResolution: permAllow, wantSource: permSourceGroup,
			wantScopes: []string{`{"group":["dev"]}`, `{"group":["qa"]}`},
		},
		{
			name:           "config defaults stay unscoped",
			src:            permSources{resolvable: true},
			defaultAllowed: true,
			wantResolution: permAllow, wantSource: permSourceDefault,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := resolvePermissionVerdictFrom(tc.src, slug, tc.defaultAllowed)
			if v.Resolution != tc.wantResolution {
				t.Fatalf("resolution = %v, want %v", v.Resolution, tc.wantResolution)
			}
			if v.Source != tc.wantSource {
				t.Errorf("source = %q, want %q", v.Source, tc.wantSource)
			}
			if len(v.ScopeJSON) != len(tc.wantScopes) {
				t.Fatalf("scopes = %v, want %v", v.ScopeJSON, tc.wantScopes)
			}
			for i, want := range tc.wantScopes {
				if v.ScopeJSON[i] != want {
					t.Errorf("scope[%d] = %q, want %q", i, v.ScopeJSON[i], want)
				}
			}
		})
	}
}

// The boolean, context-free readers of the resolver (hasPermission and the
// spawn-time conferral checks) cannot evaluate a scope, so a scoped allow
// must not read as an allow to them. permUndecided, not permDeny: the owner
// bypass and the ask-human popup stay reachable.
func TestContextFreeResolutionFailsClosedOnScopedAllow(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    permVerdict
		want core.PermResolution
	}{
		{"unscoped allow is unchanged",
			permVerdict{Resolution: permAllow, ScopeJSON: []string{""}}, permAllow},
		{"no scope rows is unchanged",
			permVerdict{Resolution: permAllow}, permAllow},
		{"scoped allow degrades to undecided",
			permVerdict{Resolution: permAllow, ScopeJSON: []string{`{"group":["dev"]}`}}, core.PermUndecided},
		{"union with an unscoped row stays an allow",
			permVerdict{Resolution: permAllow, ScopeJSON: []string{`{"group":["dev"]}`, ""}}, permAllow},
		{"deny is unchanged",
			permVerdict{Resolution: permDeny}, permDeny},
		{"undecided is unchanged",
			permVerdict{Resolution: core.PermUndecided}, core.PermUndecided},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := contextFreeResolution(tc.v); got != tc.want {
				t.Errorf("contextFreeResolution = %v, want %v", got, tc.want)
			}
		})
	}
}

// Every agent peer view route's slug takes a peer= scope, which
// servePeerViewForAgent evaluates over the route's footprint on the peer.
func init() {
	for _, slug := range agentPeerViewSlugs() {
		if scopedSlugEnforcementPaths[slug] == "" {
			scopedSlugEnforcementPaths[slug] = "servePeerViewForAgent evaluates peer=<inst>/<group> over the route's footprint"
		}
	}
}

// Enforcement checklist. Every slug that declares ScopeDims must have a
// named authorization path that actually evaluates the scope — otherwise an
// operator can write a grant that reads as narrow in `permissions ls` and is
// a wildcard at the gate. This map is that checklist, and adding ScopeDims to
// a slug fails the test until its gate is listed here (which is the moment to
// check the gate really does evaluate).
//
// It is a review prompt, not a proof: it cannot verify the named gate. The
// gap it closes is the one that shipped routes.publish/routes.consume with a
// bespoke, scope-blind gate for the better part of a phase.
var scopedSlugEnforcementPaths = map[string]string{
	PermResourcesRead:                     "requireGroupResourceAccess / requireGroupsResourceAccess evaluate Group and Resource per resource (agentReachesThroughScopedUmbrella); the drawing board and template lists filter per item",
	PermResourcesWrite:                    "requireGroupResourceAccess / requireGroupsResourceAccess evaluate Group (every group for a write) and Resource (agentReachesThroughScopedUmbrella)",
	PermJobsRun:                           "jobCallerAllowed / authorizeJobAccess evaluate concrete RemotePeer and RemoteGroup; list projects only authorized owned jobs",
	PermAgentsStatusRead:                  "handleFederationReachable evaluates peer/group scope before projecting status",
	PermModelsProxy:                       "modelLaunchAllowed checks peer and HTTPProxy on bind and every request",
	PermNodeRead:                          "handleFederationNodes evaluates permissionAllowsAction with RemotePeer",
	PermSelfTeleportPermissions:           "permission carry on self-initiated transfer checks destination peer",
	PermSelfTeleport:                      "self teleport selection and delayed retirement recheck",
	PermAgentsTeleportReceive:             "receiver landing group grant and pre-dispatch recheck",
	PermAgentMove:                         "federation move-agent and delayed move retirement",
	PermAgentShare:                        "handleFederationShareAgent supplies RemotePeer/RemoteGroup",
	PermSessionsWatch:                     "handleFederationAttach — permissionAllowsAction with RemotePeer/RemoteGroup",
	PermSessionsAttach:                    "handleFederationAttach — permissionAllowsAction with RemotePeer/RemoteGroup",
	PermSessionsTakeover:                  "handleFederationTerminal — permissionAllowsAction with RemotePeer/RemoteGroup before a take-over open; the target re-checks fedPeerAllows",
	PermSessionsFilesRead:                 "fedRuntime.terminalFileAuthorized — live pinned viewer plus fedPeerAllows with its peer and target group; dashboard/CLI file routes are human-only",
	PermSessionsRead:                      "handleFederationSessions — permissionAllowsAction with RemotePeer/RemoteGroup",
	PermGroupsVisibilityRead:              "fedPeerGroupGrant / fedPeerExplicitGroupGrant match the concrete local group scope before catalog visibility or optional roster disclosure",
	PermGroupsLinkAccept:                  "proposalChanges / acceptPeerProposal call fedPeerGroupGrant with the exact destination group before automatic ingress acceptance",
	PermGroupsRosterRead:                  "federation peer grants — fedPeerAllows evaluates local group scope for catalogs",
	PermGroupsPresenceRead:                "federation peer grants — fedPeerAllows evaluates local group scope for catalogs",
	PermMessageAttachments:                "federation peer grants — fedPeerAllows evaluates local group scope for inbound attachments",
	PermMessageDirect:                     "Federation outgoing mail supplies RemotePeer/RemoteGroup",
	PermHTTP:                              "requirePermission with HTTPProxy instance name",
	PermAgentSpawn:                        "requireSpawnPermission — evaluates group, spawn_profile, and sandbox_profile",
	PermGroupsMembersSpawn:                "requireSpawnPermission — evaluates group, spawn_profile, and sandbox_profile",
	PermGroupsMembersReincarnate:          "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersMorph:                "requireCrossAgentPermission — checks every current active group and the resolved spawn_profile",
	PermAgentMorph:                        "requireCrossAgentPermission — evaluates the resolved spawn_profile",
	PermSelfMorph:                         "requirePermission — evaluates the resolved spawn_profile",
	PermGroupsMembersCompact:              "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersInterrupt:            "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersRename:               "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersClone:                "requireCrossAgentPermission — checks the frozen clone footprint",
	PermGroupsMembersContextInfo:          "requireCrossAgentPermission / requireGroupContextAccess — check every affected group",
	PermGroupsMembersDebugExport:          "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersAbout:                "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersTask:                 "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersProcess:              "requireCrossAgentPermission — agent-scoped run create checks every current active group",
	PermGroupsMembersPR:                   "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersTags:                 "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersStop:                 "requireCrossAgentPermission / requireGroupPermission — check every affected group",
	PermGroupsMembersResume:               "requireCrossAgentPermission / requireGroupPermission — check every affected group",
	PermGroupsMembersRetire:               "requireCrossAgentPermission / requireGroupPermission — check group and target_agent",
	PermGroupsOwnersManage:                "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsRename:                      "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsDescription:         "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsDefaultDir:          "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsDefaultContext:      "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsContextRead:                 "groupSectionAllowed (groups_show.go) — ActionContext{Group}; from a peer, peerGrantGates (groups_show_peer.go)",
	PermGroupsSettingsRead:                "groupSectionAllowed (groups_show.go) — ActionContext{Group}; from a peer, peerGrantGates (groups_show_peer.go)",
	PermGroupsSettingsEnvironment:         "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsDefaultProfile:      "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsMaxMembers:          "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsNotifications:       "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsRemoteControlPolicy: "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsTaskChannel:         "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsMemberPermissions:   "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsSettingsOwnerScopes:         "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsMembersAdd:                  "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsMembersRemove:               "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsMembersUpdate:               "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsMessagesSchedule:            "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsMembersSchedule:             "requireCrossAgentPermission — checks every current active group",
	PermGroupsArchive:                     "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsNest:                        "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsAttachment:                  "requireGroupPermission — fills ActionContext{Group}",
	PermGroupsMembersDelete:               "requireCrossAgentPermission — checks every current active group",
	PermGroupsLinkAdd:                     "requireGroupLinkAuthority — identifies the outbound ownership subject",
	PermGroupsLinkRemove:                  "requireScopedLinkAuthority — separates grant scope from ownership subject",
	PermGroupsMembersPromote:              "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersRemoteControl:        "requireCrossAgentPermission — checks every current active group",
	PermGroupsMembersInboxWatch:           "requireCrossAgentPermission — checks every current active group",
	PermTemplatesUse:                      "requireGroupPermission — fills ActionContext{Group}",
	PermProcessAdvance:                    "requireGroupPermission — fills ActionContext{Group}",
	PermAgentRetire:                       "requireCrossAgentPermission — derives stable target_agent and evaluates lineage selectors",
	PermAgentStanddown:                    "requireCrossAgentPermission — same as agent.retire",
	PermProcessRunsManage:                 "requirePermission — run create supplies ActionContext{ProcessTemplate}",
	PermProcessRunsStart:                  "requireGroupPermission — group-scoped run create supplies ActionContext{Group, ProcessTemplate}",
	PermRoutesPublish:                     "requireRoutePermissionForIdentity — central resolver plus ActionContext{Group}",
	PermRoutesConsume:                     "requireRoutePermissionForIdentity — central resolver plus ActionContext{Group}",
	PermGroupsTriggersRead:                "requireGroupPermission / triggerRuleReadable — fills ActionContext{Group}",
	PermGroupsPagesRead:                   "pageFor (pages_share.go) — requirePermission with ActionContext{Group: the page's group}",
	PermGroupsResourcesRead:               "requireGroupResourceAccess / agentHoldsGroupResource (group_resource_access.go) — ActionContext{Group: the resource's group}",
	PermGroupsResourcesWrite:              "requireGroupResourceAccess / agentHoldsGroupResource (group_resource_access.go) — ActionContext{Group: the resource's group}",
	PermChatRead:                          "chatReads (chat_access.go) — ActionContext{Group, Channel}; a private channel needs a stored member or a channel= that names it",
	PermChatPost:                          "chatPosts (chat_access.go) — ActionContext{Group, Channel}, as chat.read",
	PermChatChannelsCreate:                "handleChatChannelCreate (chat.go) — requireGroupPermission with ActionContext{Group}",
	PermChatChannelsCreateUngrouped:       "handleChatChannelCreate (chat.go) — requirePermission; chatOwnLimit evaluates max=",
	PermChatMentionAll:                    "chatMentions (chat_threads.go) — ActionContext{Group, Channel}",
	PermChatChannelsManage:                "requireChatManage (chat_access.go) — ActionContext{Group, Channel}",
	PermTaskboardOptionsOwnRead:           "requireTaskboardOptionsRead / agentReadsTaskboardOptions (taskboard_options_access.go) — permissionAllowsAction with groupResourceContext(the board's group), and only on a group the agent is an active member of",
	PermTaskboardOptionsOwnWrite:          "requireTaskboardOptionsChange (taskboard_options_access.go) — permissionAllowsAction with groupResourceContext(the board's group), and only on a group the agent is an active member of",
	PermTaskboardRead:                     "requireTaskboard / agentReadsTaskboard (taskboard.go) — requireGroupPermission with ActionContext{Group: the drawing board's group}",
	PermTaskboardWrite:                    "requireTaskboard (taskboard.go) — requireGroupPermission with ActionContext{Group: the drawing board's group}",
	PermTaskboardOwn:                      "requireTaskboardOwn (taskboard_own.go) — requireGroupPermission with ActionContext{Group: the board's group}, and only on a group the agent is an active member of",
	PermTaskboardManage:                   "handleTaskboardWritersSet (taskboard_assign.go) — requireGroupPermission with ActionContext{Group}",
	PermTaskboardTransfer:                 "requireTaskboardTransfer (taskboard_transfer.go) — requireGroupPermission on the target group with ActionContext{Group}",
	PermTaskboardAssign:                   "handleTaskboardAssign / requireTaskboardAssigneeAction (taskboard_assign.go) — requireGroupPermission with ActionContext{Group, TargetAgent}",
	PermGroupsResourcesLock:               "handleAgentResourceLock / agentHoldsResourceLock (group_resource_access.go) — ActionContext{Group} for each group the resource belongs to",
	PermGroupsPagesPatch:                  "pageFor (pages_share.go) — requirePermission with ActionContext{Group: the page's group}",
	PermGroupsPagesManage:                 "pageFor (pages_share.go) — requirePermission with ActionContext{Group: the page's group}",
	PermGroupsTriggersManage:              "triggerOwnerConv — evaluates ActionContext{Group} again at fire time",
	PermGitRead:                           "git proxy handlers — resolved fetch remote in ActionContext{Remote}",
	PermGitPush:                           "git proxy handler — resolved push remote in ActionContext{Remote}",
	PermGitHubRead:                        "GitHub proxy handlers — derived repository remote in ActionContext{Remote}",
	PermGitHubWrite:                       "GitHub proxy handlers — derived repository remote in ActionContext{Remote}",
	PermGitHubMerge:                       "GitHub proxy pr merge handler — derived repository remote in ActionContext{Remote}",
	PermGitLabRead:                        "GitLab proxy handlers — derived project remote in ActionContext{Remote}",
	PermGitLabWrite:                       "GitLab proxy handlers — derived project remote in ActionContext{Remote}",
	PermGitLabMerge:                       "GitLab proxy mr merge handler — derived project remote in ActionContext{Remote}",
	PermLinearRead: "Linear proxy — linearEffectiveTeams evaluates ActionContext{LinearTeam} per candidate team " +
		"into the session's effective set, which every team check reads",
	PermLinearWrite: "Linear proxy — same effective-set resolution as proxy.linear.read",
	PermAWBRead: "AWB proxy — awbGrantWorkspaces evaluates ActionContext{AWBWorkspace} per candidate " +
		"workspace into the session's effective set, which every workspace check reads; " +
		"escalateAWBWorkspace re-gates the same dimension for the ad-hoc --ask-human approval",
	PermAWBWrite: "AWB proxy — same effective-set resolution as proxy.awb.read",
}

func TestEveryScopedSlugDeclaresAnEnforcementPath(t *testing.T) {
	declared := map[string]bool{}
	for _, entry := range permissionRegistry {
		if len(entry.ScopeDims) == 0 {
			continue
		}
		declared[entry.Slug] = true
		if scopedSlugEnforcementPaths[entry.Slug] == "" {
			t.Errorf("slug %q declares scope dimensions %v but no enforcement path is recorded; "+
				"confirm its gate evaluates the scope and add it to scopedSlugEnforcementPaths",
				entry.Slug, entry.ScopeDims)
		}
	}
	for slug := range scopedSlugEnforcementPaths {
		if !declared[slug] {
			t.Errorf("scopedSlugEnforcementPaths lists %q, which no longer declares scope dimensions", slug)
		}
	}
}

// A cloned agent must not come out holding a wider grant than its source:
// self.clone is default-granted, so a scope-erasing copy would let any agent
// mint an unscoped duplicate of a grant an operator deliberately narrowed.
func TestApplyClonedIdentityPreservesGrantScopes(t *testing.T) {
	setupTestDB(t)
	const src = "clone-scope-src-0001"
	const dst = "clone-scope-dst-0001"
	require.NoError(t, db.GrantAgentPermissionWithScope(src, PermGroupsMembersSpawn, `{"group":["alpha"]}`, "test"))
	require.NoError(t, db.SetAgentPermissionOverride(src, PermHumanClipboard, db.PermEffectDeny, "test"))

	perms, err := db.ListAgentPermissionOverrideRowsForConv(src)
	require.NoError(t, err)
	dstAgent, _, err := db.EnsureAgentForConv(dst, "clone")
	require.NoError(t, err)
	_, err = applyClonedIdentity(dstAgent, "test", nil, perms, nil)
	require.NoError(t, err)

	rows, err := db.ListAgentPermissionOverrideRowsForConv(dst)
	require.NoError(t, err)
	got := map[string]db.AgentPermission{}
	for _, row := range rows {
		got[row.Slug] = row
	}
	require.Contains(t, got, PermGroupsMembersSpawn)
	assert.Equal(t, `{"group":["alpha"]}`, got[PermGroupsMembersSpawn].ScopeJSON,
		"the clone must inherit the source's scope, not a wildcard")
	assert.Equal(t, db.PermEffectGrant, got[PermGroupsMembersSpawn].Effect)
	require.Contains(t, got, PermHumanClipboard)
	assert.Equal(t, db.PermEffectDeny, got[PermHumanClipboard].Effect, "denies still ride along")
}

// A tier this build cannot decode authorizes nothing at the gate, so the
// listing must not render it as an unscoped (i.e. unlimited) grant.
func TestPermissionProvenanceMarksUndecodableScopes(t *testing.T) {
	assert.Equal(t, "override [unreadable scope]",
		permissionProvenance(permSourceOverride, []string{`{"mystery":["x"]}`}))
	assert.Equal(t, "group", permissionProvenance(permSourceGroup, []string{"", `{"group":["dev"]}`}),
		"an unscoped row still makes the whole tier unscoped")
	assert.Equal(t, "group [group=dev]",
		permissionProvenance(permSourceGroup, []string{`{"group":["dev"]}`}))
}

// The scope clause is the authorization fact on an audit row; a describer
// that already filled the detail budget must not be able to push it off.
func TestJoinAuditDetailKeepsTheAppendedClause(t *testing.T) {
	long := strings.Repeat("x", 400)
	got := joinAuditDetail(long, "scope: groups.members.spawn [group=alpha]")
	assert.Contains(t, got, "scope: groups.members.spawn [group=alpha]")
	assert.LessOrEqual(t, len(got), 240)
}
