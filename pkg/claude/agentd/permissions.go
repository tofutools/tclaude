package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// PermSlug describes one agent permission. Slugs are dotted strings that
// identify capabilities the daemon evaluates via requirePermission.
//
// Defaults — granted to every agent — live in ~/.tclaude/config.json
// under agent.default_permissions. Per-conv grants live in SQLite (table
// agent_permissions) and are written through the grant/revoke endpoints.
//
// OwnerImplied marks a slug group ownership contributes as an ordinary
// permission source. If the slug declares ScopeDimGroup, each owned active
// group contributes one grant scoped to that group; otherwise owning any
// active group contributes an unscoped global owner bonus. Per-group owner
// constraints add dimensions to that derived grant. An explicit per-conv deny
// still suppresses the owner tier.
// AutoGrantable marks a slug the approval popup may persist from its
// "Always allow for this agent" button — a one-click write of an allow
// override alongside approving the pending request, so future calls skip
// the popup. It is a deliberately SMALL allowlist: only low-blast-radius,
// human-machine-surface slugs qualify (the clipboard / notify channels).
// Destructive or fleet-affecting slugs (agent.delete, groups.delete, the
// permissions.* meta-slugs) are NOT auto-grantable — persisting those from
// a single popup click is too sharp an edge; the human sets them
// deliberately via the permission editor / config. Rendered button
// visibility AND the popup's server-side persist both gate on this flag,
// so a scraped popup URL can't self-grant an ineligible slug. Kept in
// lockstep with the popup by TestPermissionRegistry_AutoGrantableSet.
type PermSlug struct {
	Slug        string `json:"slug"`
	Description string `json:"description"`
	// ScopeDims declares the dimensions a grant for this slug may constrain.
	// An empty list means the slug only supports today's unscoped grants.
	ScopeDims    []ScopeDim `json:"scope_dims,omitempty"`
	OwnerImplied bool       `json:"owner_implied,omitempty"`
	// GroupSibling is the group-scoped alternative for a global agent.*
	// capability. Cross-agent gates evaluate the global slug first, then require
	// complete current-group coverage through this sibling.
	GroupSibling string `json:"group_sibling,omitempty"`
	// MemberImplied marks a group-scoped slug conferred by membership in the
	// action's target group. Like ownership, it is a structural source below an
	// explicit deny, not an endpoint-specific bypass.
	MemberImplied bool `json:"member_implied,omitempty"`
	AutoGrantable bool `json:"auto_grantable,omitempty"`
	// Umbrella is the slug that implies this one (permissionUmbrellaFor):
	// groups.admin for the groups.* namespace, resources.read or
	// resources.write for a per-kind resource slug. The editor shows a row its
	// umbrella covers as covered, so the chain is served, never re-derived.
	Umbrella string `json:"umbrella,omitempty"`
	// Risky marks a slug the editors call out: see riskySlugs.
	Risky bool `json:"risky,omitempty"`
	// ReadOnly marks a slug that only looks: see readOnlySlug. The editors
	// filter on it, so this is display guidance, not a gate.
	ReadOnly bool `json:"read_only,omitempty"`
	// Countable marks a slug a sudo grant can limit by uses: see countableSudoSlugs.
	Countable bool `json:"countable,omitempty"`
	// NotCountableWhy says why it cannot, for the editor to show.
	NotCountableWhy string `json:"not_countable_why,omitempty"`
	// Federation is what a federation peer can be granted for the slug,
	// filled from slugFederationReach (permission_federation_reach.go).
	Federation FedReach `json:"-"`
}

func initPermissionRegistry() {
	initAgentPeerViewScopes(permissionRegistry)
	initPermissionRegistryEntries(permissionRegistry)
	initFederationReach(permissionRegistry, slugFederationReach)
}

func initPermissionRegistryEntries(registry []PermSlug) {
	for i := range registry {
		registry[i].Risky = slices.Contains(riskySlugs, registry[i].Slug)
		registry[i].ReadOnly = readOnlySlug(registry[i].Slug)
		registry[i].Countable = slices.Contains(countableSudoSlugs, registry[i].Slug)
		registry[i].NotCountableWhy = sudoUseLimitRefusal(registry[i].Slug)
		registry[i].Umbrella = permissionUmbrellaFor(registry[i].Slug)
	}
	seenSlugs := map[string]bool{}
	for i := range registry {
		p := &registry[i]
		if p.Slug == "" {
			panic("permission registry: empty slug")
		}
		if seenSlugs[p.Slug] {
			panic(fmt.Sprintf("permission registry: duplicate slug %q", p.Slug))
		}
		seenSlugs[p.Slug] = true
		seenDims := map[ScopeDim]bool{}
		for _, dim := range p.ScopeDims {
			if _, ok := permissionScopeDimensions[dim]; !ok {
				panic(fmt.Sprintf("permission registry: slug %q declares unknown scope dimension %q", p.Slug, dim))
			}
			if seenDims[dim] {
				panic(fmt.Sprintf("permission registry: slug %q declares scope dimension %q more than once", p.Slug, dim))
			}
			seenDims[dim] = true
		}
		if p.OwnerImplied && strings.HasPrefix(p.Slug, "groups.") &&
			!seenDims[ScopeDimGroup] {
			panic(fmt.Sprintf("permission registry: owner-conferred group slug %q must declare scope dimension %q",
				p.Slug, ScopeDimGroup))
		}
	}
	for _, p := range registry {
		if p.GroupSibling == "" {
			continue
		}
		var sibling *PermSlug
		for i := range registry {
			if registry[i].Slug == p.GroupSibling {
				sibling = &registry[i]
				break
			}
		}
		if sibling == nil || !sibling.OwnerImplied || !containsScopeDim(sibling.ScopeDims, ScopeDimGroup) {
			panic(fmt.Sprintf("permission registry: slug %q has invalid group sibling %q", p.Slug, p.GroupSibling))
		}
	}
}

func containsScopeDim(dims []ScopeDim, want ScopeDim) bool {
	for _, dim := range dims {
		if dim == want {
			return true
		}
	}
	return false
}

func init() { initPermissionRegistry() }

// riskySlugs are the slugs the permission editors mark: each reaches past
// tclaude's own state to the host or to credentials, destroys work, or widens
// what an agent can hand itself. It is display guidance, not a gate.
var riskySlugs = []string{
	PermNodeExec, PermSessionsShell, PermSessionsAttach, PermSessionsTakeover,
	PermNodeUpdate, PermNodeUpdateSettings, PermNodeHarnessesInstall, PermNodeCredentialsReceive,
	PermNodeConfigAgents, PermNodeConfigNetwork, PermNodeConfigCredentials,
	PermConfigImport, PermConfigExport, PermAgentBundleImport,
	PermAgentDelete, PermGroupsMembersDelete,
	PermGroupsMembersSpawnPermissions, PermGroupsMembersSpawnSandbox, PermGroupsMembersSpawnAll,
	PermGroupsOwnersManage, PermGroupsAdmin, PermSandboxProfilesManage, PermSandboxHarnessConfig, PermRelaunchPolicyManage,
	PermPermissionsGrant, PermPermissionsRevoke,
}

// readOnlyWatchSlugs are the slugs that only look but whose name does not
// end in ".read".
var readOnlyWatchSlugs = []string{
	PermAgentContextInfo, PermGroupsMembersContextInfo,
	PermAgentInboxWatch, PermGroupsMembersInboxWatch,
	PermSessionsWatch, PermDashboardCapture,
}

// readOnlySlug says whether a slug only reads: it shows the holder something
// and changes nothing, in tclaude or outside it. The permission editors offer
// it as a "read" filter and everything else as "write". An export counts as a
// write: it produces something. Display guidance, not a gate.
func readOnlySlug(slug string) bool {
	return strings.HasSuffix(slug, ".read") || slices.Contains(readOnlyWatchSlugs, slug)
}

// permissionRegistry is the single source of truth for known slugs. It's
// what `permissions slugs` returns and what the validators consult when
// they want to refuse an unknown slug. Legacy config/DB rows may retain an
// unknown string for round-trip compatibility, but it is inert until a future
// build registers it; all mutation and authorization boundaries accept only
// this vocabulary.
var permissionRegistry = []PermSlug{
	{Slug: PermJobsRun, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Request and inspect remote one-shot jobs in an allowed repository. Requires peer= scope. Peer grants independently require a receiving group and launch policy."},
	{Slug: PermDashboardViewRead, Description: "Read which dashboard view the operator is currently looking at (tab, path, title). Granted to the companion Steward at summon; not default-granted."},
	{Slug: PermDashboardGuide, Description: "Point at the operator's dashboard: switch it to a view, highlight a control with a short note, or open an agent in their companion window, which attaches its terminal there. Cannot press buttons or change state. Granted to the companion Steward at summon; not default-granted."},
	{Slug: PermDashboardCapture, Description: "Capture what the operator's dashboard shows right now: an image of the focused dashboard tab, terminals and open messages included, plus cursor, focus, viewport and open drawing board. Dashboard pages only, never other windows; a hidden tab is not captured and the operator sees a cue each time. Granted to the companion Steward at summon; not default-granted."},
	{Slug: PermDashboardFormsCapture, Description: "Read the values in the operator's open dashboard form as text with a capture (`guide capture --form`, which also takes dashboard.capture): the whole form including what is off screen or collapsed, or what is on screen when no form is open. Passwords and fields marked secret are never delivered, and terminals are named but not read. The operator's cue says so each time, and the text is not stored. Not default-granted, including for the companion Steward."},
	{Slug: PermDashboardFormsFill, Description: "Propose values in the operator's open spawn or Config form (`guide fill`). Values go through the form's own validation, stay highlighted and can be undone in one click. It never submits or presses anything, never overwrites a field the operator edited, and cannot fill a password or marked field. Anything that widens access shows a warning naming the agent. Not default-granted, including for the companion Steward."},
	{Slug: PermDashboardMark, Description: "Draw marks on the operator's dashboard to get their attention: highlights, shapes, arrows, freehand strokes and labels with a short tip, and list how past marks ended. Marks take no clicks, time out on their own, and the operator can dismiss, acknowledge or answer them. Granted to the companion Steward at summon; not default-granted."},
	{Slug: PermFleetRead, Description: "See the whole fleet: every active agent with its status, groups, task link and presented PRs, plus what needs the operator (pending approvals, prompts, questions, failed turns, idle agents). `tclaude agent ls` and `groups ls` then cover every agent and group, as they do for the operator. Granted to the companion Steward at summon; not default-granted."},
	{Slug: PermKnowledgeRead, Description: "Read the knowledge base: the docs and source of the build this daemon is running, through a read-only API. It holds only what ships with tclaude, so it gives no other access. Granted to the companion Steward at summon; not default-granted."},
	{Slug: PermDrawingBoardsRead, Description: "Read collab drawing boards: list them, show their elements and fetch the latest PNG snapshot. Granted to the companion Steward at summon; not default-granted."},
	{Slug: PermWheelsRead, Description: "Read every wheel of context: list them, show their entries and draw log, and preview or draw entries. An agent reads its own wheels, and members the wheels linked to their group, without it. Not default-granted."},
	{Slug: PermWheelsWrite, Description: "Create, change and delete any wheel of context and its entries, and draw from one for another agent. An agent manages its own wheels, and members the wheels linked to their group, without it. An operator lock still refuses the change. Not default-granted."},
	{Slug: PermDrawingBoardsWrite, Description: "Create collab drawing boards, add, change or delete elements on them (authored as the calling agent, which joins the drawing board), and open or close the agent's own drawing board session. Granted to the companion Steward at summon; not default-granted."},
	{
		Slug: PermResourcesRead, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimResource},
		Description: "Umbrella for reading every kind of resource: drawing boards (drawing-boards.read), wheels (wheels.read), process templates (process.templates.read) and their runs (process.runs.read), for a manager agent. Scope with group=<name> for the resources linked to those groups, or resource=<kind>:<id> (drawing_board:<id>, wheel:<id>, process_template:<id>) for specific ones; no scope reaches every resource. Never member- or owner-implied and not default-granted. A dedicated deny of a per-kind slug still wins.",
	},
	{
		Slug: PermResourcesWrite, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimResource},
		Description: "Umbrella for changing every kind of resource: drawing boards (drawing-boards.write), wheels (wheels.write) and process templates (process.templates.manage), for a manager agent. Implies resources.read (a deny of resources.read still wins); the per-kind write slugs do not imply their read slugs. Scoped like resources.read; a resource in several groups needs every one of them in a group= scope. It does not pass an operator lock (only groups.resources.lock or the human unlocks), and run mutations stay on process.runs.manage. Never member- or owner-implied and not default-granted.",
	},
	{Slug: PermHostRead, Description: "Read cached host CPU, RAM, disk and live agent/session load, including configured local work-directory paths. Not default-granted."},
	{Slug: PermHumanInboxRead, Description: "Peer-only: read this node's unread human notifications that agents sent in the granted groups, and the pending ask-human requests of agents all of whose groups are granted. Unrestricted trust reads them all."},
	{Slug: PermHumanInboxAnswer, Description: "Peer-only: reply to the human notifications human.inbox.read shows and answer those ask-human requests once. Deny needs only this grant; approve also needs the requested action within what the peer may grant here (the peer ceiling). Unrestricted trust answers them all."},
	{Slug: PermHumanChatRead, Description: "Peer-only: read what waits for you in this node's chat, also in private channels, and your direct messages. That is the questions to you and the threads that you are to confirm as done, with their threads, and nothing else of the chat. Given for a group it covers that group's channels, private ones too; without a scope all channels and your direct messages. Only the other machine's operator can use it, never an agent there. It does not include answering."},
	{Slug: PermHumanChatAnswer, Description: "Peer-only: answer as you in the threads that wait for you in this node's chat, also in private channels, and your direct messages. It answers, picks, dismisses a question, confirms that a thread is done or says that it is not, and the post says from which machine it came. The words work as yours do: @name and @channel wake agents. Given for a group it covers that group's channels, private ones too; without a scope all channels and your direct messages. Only the other machine's operator can use it, never an agent there. It works only where human.chat.read is held too, and does not include it."},
	{Slug: PermApprovalsAnswer, Description: "Peer-only one-shot access-request answers while selected as away cover. Configure as an unscoped federation peer grant; ordinary agent grants do not authorize answers."},
	{Slug: PermModelsProxyLeased, Description: "Peer-only access to requester-issued model gateway leases. Configure through federation peer grants."},
	{Slug: PermConfigOffer, Description: "Peer-only: offer configuration bundles to this node for its operator to review; nothing is imported until they accept. Configure as an unscoped federation peer grant; ordinary agent grants do not authorize it."},
	{Slug: PermSelfTeleportPermissions, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Opt in to carrying permissions on self-initiated teleport; requires peer scope and receiver approval. Default off."},
	{Slug: PermAgentsReceivePermissions, Description: "Peer-only: allow opt-in permission carry into a receiving group, optionally limited to permission slugs. Does not transfer ownership or sensitive authority."},
	{Slug: PermAgentsReceive, Description: "Peer-only admission for agent bundle offers into an explicitly granted receiving group. Configure through federation peer grants; ordinary agent grants do not authorize receipt."},
	{Slug: PermGroupsVisibilityRead, Description: "Share group name, description and member count; roster is an explicit peer-grant option.", ScopeDims: []ScopeDim{ScopeDimGroup}},
	{Slug: PermGroupsLinkAccept, Description: "Accept exact directed peer links into a shared group.", ScopeDims: []ScopeDim{ScopeDimGroup}},
	{Slug: PermGroupsRosterRead, Description: "Read group member names and roles.", ScopeDims: []ScopeDim{ScopeDimGroup}},
	{Slug: PermGroupsPresenceRead, Description: "Read group member presence.", ScopeDims: []ScopeDim{ScopeDimGroup}},
	{Slug: PermMessageAttachments, Description: "Send message attachments.", ScopeDims: []ScopeDim{ScopeDimGroup}},
	{Slug: PermUsageRead, Description: "Read cached account subscription quotas and usage forecasts (tclaude usage)."},
	{Slug: PermCostsRead, Description: "Read account cost history and agent spend (tclaude costs)."},
	{Slug: PermUsageRulesManage, Description: "Create, edit and delete usage limits and usage profiles, assign profiles, and adjust an agent's budget (extend, snooze, exempt). An agent holding it could lift its own budget, so it is not default-granted and group ownership does not confer it (effectively human-only)."},
	{Slug: PermUsageRulesEnforce, Description: "Peer grant: the peer's fleet usage limits notify, wrap up, stop and block spawns of this node's agents in the granted groups (an unscoped grant also covers agents in no group). This node performs and records each action; no agent holds it."},
	{
		Slug:        PermSelfRename,
		Description: "Rename own conversation via /rename (tclaude agent rename)",
	},
	{
		Slug:        PermSelfCompact,
		Description: "Compact own conversation via /compact (tclaude agent compact)",
	},
	{
		Slug:        PermSelfInterrupt,
		Description: "Interrupt own active Codex app-server turn (tclaude agent interrupt)",
	},
	{
		Slug:        PermSelfClone,
		Description: "Fork this agent into a sibling that inherits its identity; the original keeps running (tclaude agent clone)",
	},
	{
		Slug:        PermSelfRemoteControl,
		Description: "Toggle own Claude Code Remote Access (tclaude agent remote-control). Default-granted for supported harnesses.",
	},
	{
		Slug:        PermSelfTask,
		Description: "Set/clear own task-reference link — the Task column's Linear/GitHub/ticket URL (tclaude agent task set/clear). Default-granted, mirroring the self-lifecycle slugs.",
	},
	{
		Slug:        PermSelfAbout,
		Description: "Change what the dashboard and the chat show of this agent itself: its picture, a few words about it and a status (tclaude agent about set/clear). Never its name (self.rename), and never what is said of the operator. Default-granted, mirroring the self-lifecycle slugs.",
	},
	{
		Slug:        PermSelfIntrospect,
		Description: "Read own full setup (tclaude agent whoami --full): name, role, task link, spawn and sandbox profile, startup directory, groups and the links that reach them, effective permissions with their sources, the startup briefing and the reinject policy. Read only, of the calling agent only. Default-granted, mirroring the self-lifecycle slugs.",
	},
	{
		Slug:        PermSelfTaskboard,
		Description: "Deprecated alias of taskboard.own, which every active member of a group now holds on its board. An existing grant keeps working and adds nothing; an explicit deny of it still denies taskboard.own. No longer default-granted.",
	},
	{
		Slug:        PermSelfPR,
		Description: "Present own pull request to the operator dashboard (tclaude agent present-pr). Default-granted, mirroring the self-lifecycle slugs.",
	},
	{
		Slug:        PermSelfTags,
		Description: "Set own agent tags — the short labels rendered as chips in the Description column (tclaude agent tags set/add/rm). Default-granted, mirroring the self-lifecycle slugs.",
	},
	{
		Slug:        PermSelfDirRepair,
		Description: "Recreate own recorded startup directory when it has been deleted (tclaude agent dir --repair). The path is daemon-selected and cannot be overridden. Default-granted.",
	},
	{
		Slug:        PermSelfProcess,
		Description: "Start an agent-scoped process run bound to self (tclaude process run start --agent <self>). Default-granted, mirroring the self-lifecycle slugs. Authorizing program profiles still needs process.runs.manage.",
	},
	{
		Slug:        PermSelfPage,
		Description: "Show the operator a live page of own port or worktree files, and list or close own pages (tclaude agent show / agent page). Acts only on pages this agent showed. Default-granted, mirroring the self-lifecycle slugs.",
	},
	{
		Slug: PermGroupsPagesRead, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Read a live page another member of the page's group showed: its marks (and what the operator typed in them), snapshot, DOM and live-patch journal. Both agents must be current members of that group; never across groups, to peers or over federation, and a static page only when its shower's view is exact. Default-granted, so sharing within a group is what membership implies; a deny override, or a page shown with --private, stops it.",
	},
	{
		Slug: PermGroupsPagesPatch, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Add or reset live patches on a live page another member of the page's group showed: CSS, set-text and remove. A set-attr or insert-html patch can carry script (an onclick, an onerror), so on another agent's page it needs groups.pages.manage. Default-granted, like groups.pages.read.",
	},
	{
		Slug: PermGroupsPagesManage, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Run a script (page eval) in, add a set-attr or insert-html patch to, or close (or delete with resources rm), a live page another member of the page's group showed. Eval runs code in the operator's view of the page and returns what it reads, so it is not default-granted and not owner-implied: by default only the page's shower does these. groups.admin covers it.",
	},
	{
		Slug: PermAgentProcess, GroupSibling: PermGroupsMembersProcess,
		Description: "Start a process run scoped to ANOTHER agent globally (tclaude process run start --agent <agent>). Group-scoped authority uses groups.members.process.",
	},
	{
		Slug: PermGroupsMembersProcess, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Start a process run scoped to another member when its current active groups are covered.",
	},
	{
		Slug: PermSelfMorph, ScopeDims: []ScopeDim{ScopeDimSpawnProfile},
		Description: "Morph own launch form (model, effort, approval) in place, applied when the current turn ends (tclaude agent morph). Not default-granted and never conferred by group ownership.",
	},
	{
		Slug: PermAgentMorph, GroupSibling: PermGroupsMembersMorph, ScopeDims: []ScopeDim{ScopeDimSpawnProfile},
		Description: "Morph ANOTHER agent's launch form in place globally (tclaude agent morph <agent>). Group-scoped authority uses groups.members.morph.",
	},
	{
		Slug: PermAgentReincarnate, GroupSibling: PermGroupsMembersReincarnate,
		Description: "Reincarnate ANOTHER agent globally (tclaude agent reincarnate --target). Group-scoped authority uses groups.members.reincarnate.",
	},
	{
		Slug: PermAgentCompact, GroupSibling: PermGroupsMembersCompact,
		Description: "Compact ANOTHER agent's context window globally (tclaude agent compact --target). Group-scoped authority uses groups.members.compact.",
	},
	{
		Slug: PermAgentInterrupt, GroupSibling: PermGroupsMembersInterrupt,
		Description: "Interrupt ANOTHER agent's active Codex app-server turn globally (tclaude agent interrupt --target). Group-scoped authority uses groups.members.interrupt.",
	},
	{
		Slug: PermAgentRename, GroupSibling: PermGroupsMembersRename,
		Description: "Rename ANOTHER agent globally (tclaude agent rename --target). Group-scoped authority uses groups.members.rename.",
	},
	{
		Slug: PermAgentClone, GroupSibling: PermGroupsMembersClone,
		Description: "Clone ANOTHER agent globally into a sibling that inherits its identity (tclaude agent clone --target). Group-scoped authority uses groups.members.clone.",
	},
	{
		Slug: PermAgentContextInfo, GroupSibling: PermGroupsMembersContextInfo,
		Description: "Read ANOTHER agent's context-window state globally (tclaude agent context-info --target / --group). Group-scoped authority uses groups.members.context-info.",
	},
	{
		Slug: PermAgentDebugExport, GroupSibling: PermGroupsMembersDebugExport,
		Description: "Export ANOTHER agent's recorded launch and sandbox configuration globally (tclaude agent debug-export <target>). Group-scoped authority uses groups.members.debug-export.",
	},
	{
		Slug: PermAgentTask, GroupSibling: PermGroupsMembersTask,
		Description: "Set/clear ANOTHER agent's task-reference link globally (tclaude agent task set/clear --target). Group-scoped authority uses groups.members.task.",
	},
	{
		Slug: PermAgentAbout, GroupSibling: PermGroupsMembersAbout,
		Description: "Change ANOTHER agent's picture, words about it and status globally (tclaude agent about set/clear --target). Never what is said of the operator. Group-scoped authority uses groups.members.about.",
	},
	{
		Slug: PermAgentPR, GroupSibling: PermGroupsMembersPR,
		Description: "Present or handle ANOTHER agent's pull request globally (tclaude agent present-pr --target). Group-scoped authority uses groups.members.pr.",
	},
	{
		Slug: PermAgentTags, GroupSibling: PermGroupsMembersTags,
		Description: "Set ANOTHER agent's tags globally (tclaude agent tags set/add/rm --target). Group-scoped authority uses groups.members.tags.",
	},
	{
		Slug: PermAgentSpawn, GroupSibling: PermGroupsMembersSpawn,
		ScopeDims:   []ScopeDim{ScopeDimGroup, ScopeDimSpawnProfile, ScopeDimSandboxProfile, ScopeDimPeer},
		Description: "Spawn a fresh agent into any group globally. Group-scoped authority uses groups.members.spawn.",
	},
	{
		Slug: PermGroupsMembersMorph, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimSpawnProfile},
		Description: "Morph another agent's launch form when all of its current active group memberships are covered. Never covers the caller itself.",
	},
	{
		Slug: PermGroupsMembersReincarnate, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Reincarnate another agent when all of its current active group memberships are covered.",
	},
	{
		Slug: PermGroupsMembersCompact, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Compact another agent when all of its current active group memberships are covered.",
	},
	{
		Slug: PermGroupsMembersInterrupt, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Interrupt another agent when all of its current active group memberships are covered.",
	},
	{
		Slug: PermGroupsMembersRename, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Rename another agent when all of its current active group memberships are covered.",
	},
	{
		Slug: PermGroupsMembersClone, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Clone another agent when all current source and inherited destination groups are covered.",
	},
	{
		Slug: PermGroupsMembersContextInfo, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Read another member's context-window state when its current active groups are covered.",
	},
	{
		Slug: PermGroupsMembersDebugExport, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Export another member's recorded launch and sandbox configuration when its current active groups are covered.",
	},
	{
		Slug: PermGroupsMembersTask, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Set another member's task-reference link when its current active groups are covered.",
	},
	{
		Slug: PermGroupsMembersAbout, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Change another member's picture, words about it and status when its current active groups are covered.",
	},
	{
		Slug: PermGroupsMembersPR, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Present another member's pull request when its current active groups are covered.",
	},
	{
		Slug: PermGroupsMembersTags, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Set another member's tags when its current active groups are covered.",
	},
	{
		Slug:        PermGroupsAdmin,
		Description: "Umbrella for every registered groups.* group-administration operation. A dedicated per-operation deny still wins, so groups.admin can be narrowed without replacing it with many grants.",
	},
	{
		Slug:        PermGroupsCreate,
		Description: "Create new agent groups (tclaude agent groups create)",
	},
	{
		Slug:        PermGroupsDelete,
		Description: "Delete agent groups (tclaude agent groups rm)",
	},
	{
		Slug:         PermGroupsMembersStop,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Stop a group's running members (tclaude agent groups stop), or one agent when every affected current group is covered. Ownership contributes this slug scoped to each owned group.",
	},
	{
		Slug:         PermGroupsMembersResume,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Resume a group's offline members (tclaude agent groups resume), or one agent when every affected current group is covered. Ownership contributes this slug scoped to each owned group.",
	},
	{
		Slug:         PermGroupsMembersRetire,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup, ScopeDimTargetAgent},
		Description:  "Retire members in bulk or retire one agent when every affected current group is covered. Demotes each member to a plain conversation, drops memberships, and revokes permission/sudo grants. Ownership contributes this slug scoped to each owned group.",
	},
	{
		Slug:         PermGroupsMembersSpawn,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup, ScopeDimSpawnProfile, ScopeDimSandboxProfile, ScopeDimPeer},
		Description:  "Spawn a fresh session and add it to a group (tclaude agent spawn). Whoever has this decides who gets what the group gives its members. Ownership contributes this slug scoped to each owned group; spawn guardrails still apply.",
	},
	{
		Slug:         PermGroupsOwnersManage,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Grant or revoke group ownership (tclaude agent groups grant-owner / revoke-owner). Ownership contributes this slug scoped to each owned group.",
	},
	{
		Slug:         PermGroupsRename,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Rename a group (tclaude agent groups rename). Ownership contributes this slug scoped to each owned group. This permission authorizes only rename.",
	},
	{
		Slug:         PermGroupsSettingsDescription,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's description (tclaude agent groups set-descr)",
	},
	{
		Slug:         PermGroupsSettingsDefaultDir,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's default spawn directory (tclaude agent groups set-default-dir)",
	},
	{
		Slug:         PermGroupsSettingsDefaultContext,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's shared startup context (tclaude agent groups set-context)",
	},
	{
		Slug: PermGroupsContextRead, OwnerImplied: true, MemberImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Read a group's shared startup context through tclaude agent groups show: its text and hash, its saved prompts and its reinject policy. Membership and ownership confer it for that group, live; an explicit deny stops it. Writing it stays on groups.settings.default-context.",
	},
	{
		Slug: PermGroupsSettingsRead, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Read a group's settings through tclaude agent groups show: default directory, spawn and sandbox profile, environment names (never values), member cap, notifications, remote-control policy, owner scopes, the default spawn target, the taskboard's writers and the group's grants. Ownership confers it for each owned group; members do not get it by default. Changing a setting stays on its groups.settings.* slug.",
	},
	{
		Slug:         PermGroupsSettingsEnvironment,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's common spawn environment",
	},
	{
		Slug:        PermGroupsSettingsDefaultSpawnTarget,
		Description: "Make or unmake a group the default spawn target (tclaude agent groups set-default)",
	},
	{
		Slug:         PermGroupsSettingsDefaultProfile,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's default spawn profile (tclaude agent groups set-default-profile)",
	},
	{
		Slug:         PermGroupsSettingsMaxMembers,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's hard member cap (tclaude agent groups set-max-members)",
	},
	{
		Slug:         PermGroupsSettingsNotifications,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Mute or unmute notifications for a group's agents (tclaude agent groups set-notifications)",
	},
	{
		Slug:         PermGroupsSettingsRemoteControlPolicy,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's Claude Code remote-control policy (tclaude agent groups set-remote-control)",
	},
	{
		Slug:         PermGroupsSettingsTaskChannel,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set the chat channel in which the tasks of a group's new agents are posted (tclaude agent groups set-task-channel). Gives no right to read or post there",
	},
	{
		Slug:         PermGroupsSettingsMemberPermissions,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Replace a group's live member permission grants. Also requires permissions.grant and permissions.revoke.",
	},
	{
		Slug:         PermGroupsSettingsOwnerScopes,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's owner-grant constraints, or change or remove a group template's (which every group later deployed from it inherits). Also requires permissions.grant and permissions.revoke.",
	},
	{
		Slug:         PermGroupsMembersAdd,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Add members to a group (tclaude agent groups add). Whoever has this decides who gets what the group gives its members.",
	},
	{
		Slug:         PermGroupsMembersRemove,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Remove members from a group (tclaude agent groups remove)",
	},
	{
		Slug:         PermGroupsMembersUpdate,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Edit role/descr on existing members (tclaude agent groups update-member)",
	},
	{
		Slug:          PermGroupsMessagesSchedule,
		OwnerImplied:  true,
		ScopeDims:     []ScopeDim{ScopeDimGroup},
		MemberImplied: true,
		Description:   "Create and manage recurring messages targeting a group. Membership or ownership confers this slug only for that group.",
	},
	{
		Slug:        PermPermissionsGrant,
		Description: "Grant agent permissions (tclaude agent permissions grant): only those that the granting agent has itself, with a scope no wider than its own",
	},
	{
		Slug:        PermPermissionsRevoke,
		Description: "Revoke agent permissions (tclaude agent permissions revoke)",
	},
	{
		Slug:        PermSelfSchedule,
		Description: "Manage own scheduled cron jobs — list / add / remove (tclaude agent cron). Default-granted, mirroring the self-lifecycle slugs.",
	},
	{
		Slug: PermAgentSchedule, GroupSibling: PermGroupsMembersSchedule,
		Description: "Manage ANOTHER agent's scheduled cron jobs globally. Group-scoped authority uses groups.members.schedule.",
	},
	{
		Slug: PermGroupsMembersSchedule, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Manage another member's scheduled cron jobs when its current active groups are covered.",
	},
	{
		Slug: PermAgentStop, GroupSibling: PermGroupsMembersStop,
		Description: "Stop ANOTHER agent's tmux session globally. Group-scoped authority uses groups.members.stop.",
	},
	{
		Slug: PermAgentResume, GroupSibling: PermGroupsMembersResume,
		Description: "Resume ANOTHER agent globally into a fresh tmux session. Group-scoped authority uses groups.members.resume.",
	},
	{
		Slug:         PermGroupsArchive,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Archive (soft-delete) a group: freezes membership + ownership and hides the group from default listings, while preserving message history (tclaude agent groups archive / unarchive)",
	},
	{
		Slug:         PermGroupsNest,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Nest a group under another as a subgroup, or clear its parent. Board organisation only. Ownership contributes this slug scoped to each owned group.",
	},
	{
		Slug:         PermGroupsAttachment,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Set or clear a group's persistent external reference link. Ownership contributes this slug scoped to each owned group.",
	},
	{
		Slug:        PermGroupsClone,
		Description: "Clone a group and its selected group-level configuration (tclaude agent groups clone). An owner who clones their group owns the copy, with the same owners.",
	},
	{
		Slug: PermAgentDelete, GroupSibling: PermGroupsMembersDelete,
		Description: "Permanently delete ANOTHER agent globally. Group-scoped authority uses groups.members.delete.",
	},
	{
		Slug: PermGroupsMembersDelete, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Permanently delete another member when all current active groups containing it are covered.",
	},
	{
		// Not owner-implied: a link gives a whole group reach into another one.
		Slug:        PermGroupsLinkAdd,
		ScopeDims:   []ScopeDim{ScopeDimGroup},
		Description: "Create an inter-group link enabling messages from one group to another, or change its mode. Held for the target group too, the link also opens that group's open chat channels. Owning a group does not give it.",
	},
	{
		Slug:         PermGroupsLinkRemove,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Remove an inter-group link. Ownership contributes this slug scoped to each owned source group.",
	},
	{
		Slug: PermAgentPromote, GroupSibling: PermGroupsMembersPromote,
		Description: "Promote a plain conversation into an agent, or reinstate a retired one, globally. Group-scoped authority uses groups.members.promote.",
	},
	{
		Slug: PermGroupsMembersPromote, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Promote or reinstate another member when its current active groups are covered.",
	},
	{
		Slug: PermAgentRetire, GroupSibling: PermGroupsMembersRetire,
		ScopeDims:   []ScopeDim{ScopeDimGroup, ScopeDimTargetAgent},
		Description: "Retire an agent globally. Group-scoped authority uses groups.members.retire.",
	},
	{
		Slug:        PermAgentStanddown,
		ScopeDims:   []ScopeDim{ScopeDimGroup, ScopeDimTargetAgent},
		Description: "Stand down an agent from active work. Reserved for the scoped-permissions standdown flow.",
	},
	{
		Slug: PermAgentRemoteControl, GroupSibling: PermGroupsMembersRemoteControl,
		Description: "Toggle ANOTHER agent's built-in remote access (tclaude agent remote-control --target). " +
			"Group-scoped authority uses groups.members.remote-control.",
	},
	{
		Slug: PermGroupsMembersRemoteControl, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Toggle another member's remote access when its current active groups are covered.",
	},
	{
		Slug: PermAgentSandboxImplementation,
		Description: "Assign the durable sandbox implementation and explicit sandbox profile an EXISTING agent relaunches under (tclaude agent sandbox set). " +
			"It can move an agent onto an implementation with no OS-level access confinement, or onto a wider profile, so group ownership does NOT confer it and it is not default-granted (effectively human-only).",
	},
	{
		Slug: PermAgentInboxWatch, GroupSibling: PermGroupsMembersInboxWatch,
		Description: "Watch ANOTHER agent's inbox — a live read of messages addressed to it. " +
			"Group-scoped authority uses groups.members.inbox-watch.",
	},
	{
		Slug: PermGroupsMembersInboxWatch, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Watch another member's inbox when its current active groups are covered.",
	},
	{
		Slug:        PermMessageDirect,
		ScopeDims:   []ScopeDim{ScopeDimPeer},
		Description: "Send a 1:1 message to ANY agent regardless of shared-group membership — the off-group escape hatch (tclaude agent message). Intra-group messaging, owner-of-group, and via-link reach need no slug; this covers everything else. Not default-granted.",
	},
	{
		Slug:        PermGroupsExport,
		Description: "Export a whole group to a portable .paf (or legacy .zip) archive — DB rows plus every member's conversation .jsonl (tclaude agent groups export). The archive holds full conversation content; not default-granted (effectively human-only).",
	},
	{
		Slug:        PermGroupsImport,
		Description: "Import a group from a .zip archive, recreating the group, its agents, permissions and conversations on this machine (tclaude agent groups import). Not default-granted (effectively human-only).",
	},
	{
		Slug:        PermTemplatesManage,
		Description: "Create, edit, delete group templates and snapshot a live group into a template (dashboard Templates tab). Changing or removing an existing template's owner scopes also needs groups.settings.owner-scopes, permissions.grant and permissions.revoke. A template is a reusable blueprint, not a conversation snapshot. Not default-granted (effectively human-only).",
	},
	{
		Slug:         PermTemplatesUse,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Instantiate a working group from a template, or rebrief/reinforce an existing group. Ownership contributes this slug scoped to each owned group; instantiating a new group still needs another positive source.",
	},
	{Slug: PermSelfTeleport, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Move or clone only yourself to an authorized peer; no grants travel. Not default-granted."},
	{Slug: PermAgentsTeleportReceive, ScopeDims: []ScopeDim{ScopeDimGroup}, Description: "Automatically land peer teleports under the applied node profile landing policy. Peer grant is group-scoped."},
	{Slug: PermAgentMove, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Move an agent to a peer with native history, retiring the source after running confirmation. Requires peer= scope and ordinary source retire authority; not default-granted."},
	{Slug: PermAgentShare, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Share your portable agent configuration and optional private transcript with a peer. Requires peer= scope; exporting another agent also requires agent.bundle.export."},
	{Slug: PermAgentBundleExport, Description: "Export portable agents and optional private transcripts. Not default-granted."},
	{Slug: PermAgentBundleImport, Description: "Preview or import portable agents through normal spawn checks. Not default-granted."},
	{Slug: PermConfigExport, Description: "Export portable setup bundles; may read private setup text. Not default-granted."},
	{Slug: PermConfigImport, Description: "Import setup bundles, including default permissions and sandbox policy. Grants authority to change agent access. Not default-granted."},
	{
		Slug:        PermProfilesManage,
		Description: "Create, edit and delete reusable spawn profiles — named, saved bundles of the spawn-agent dialog (harness/model/effort/role/… ) that pre-fill spawns and back a group's default spawn settings (JOH-210). Reads are open; writes rewrite shared spawn config, so not default-granted (effectively human-only).",
	},
	{
		Slug: PermSandboxHarnessConfig,
		Description: "Select the harness-config posture for a spawn (--harness-config), i.e. ask for the read-only floor over the harness's own settings, hook, skill and command surface to be lifted. " +
			"Lifting it lets the launched agent rewrite the policy that confines it and drop code that runs in the human's next unsandboxed session, so group ownership does NOT confer it and it is not default-granted (effectively human-only). " +
			"It gates selection only; sandbox lineage still refuses a child whose posture is wider than its recorded parent.",
	},
	{
		Slug:        PermSandboxProfilesManage,
		Description: "Read, create, edit, delete and assign sandbox profiles — operator policy that can add host filesystem access and launch environment to agents. This is intentionally separate from profiles.manage and is not default-granted (effectively human-only).",
	},
	{
		Slug:        PermRelaunchPolicyManage,
		Description: "Change the global relaunch policy: how every agent's resume, reincarnate and clone resolve the configurable launch fields, such as whether an explicit --harness-config posture or the sandbox profiles' posture wins. A change can widen what a relaunch gives every agent, so treat it like sandbox-profiles.manage. An agent also needs it to give a spawn, or to save into a spawn profile, a per-agent row that keeps old settings (reuse, explicit-wins) where the agent would not inherit it; rows that apply the operator's current settings are free. Reads are open; not default-granted (effectively human-only).",
	},
	{
		Slug:        PermSandboxProfilesDraft,
		Description: "Submit a server-validated sandbox-profile draft for explicit human preview and save. Cannot persist or assign profiles and cannot launch agents. Intended for dashboard-summoned sandbox scribes.",
	},
	{
		Slug:        PermPromptsManage,
		Description: "Create, edit and delete global saved prompts. Reads are open; writes change shared operator text and are not default-granted.",
	},
	{
		Slug:        PermRolesManage,
		Description: "Create, edit and delete roles in the role library — named, reusable bundles of a canonical role-brief and default permission grants. Launch policy belongs to spawn profiles. Reads are open; writes rewrite shared role defaults, so not default-granted (effectively human-only).",
	},
	{
		Slug:         PermProcessAdvance,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup},
		Description:  "Advance a group's advisory process to the next or a named phase. Ownership contributes this slug scoped to each owned group. Reads are open.",
	},
	{
		Slug:        PermProcessTemplatesRead,
		Description: "List, show, and validate process templates through tclaude agent process-templates. Read-only and installed as a default alongside the bundled process-template scribe skill; an explicit per-agent deny still wins.",
	},
	{
		Slug:        PermProcessTemplatesManage,
		Description: "Create and edit process templates through tclaude agent process-templates save. Does not execute or instantiate a process. Not default-granted; requires an explicit grant or one-shot human approval.",
	},
	{
		Slug:         PermProcessRunsRead,
		OwnerImplied: true,
		Description:  "List and inspect daemon-owned process runs and reconciliation state. Group owners get this by default (a coordinating role driving process validation needs run status and evidence without a popup per read), suppressible by a deny override; otherwise not in the global defaults, because runtime state can contain bound command details and parameters. Read-only — it confers no run mutation authority.",
	},
	{
		Slug:         PermProcessRunsStart,
		OwnerImplied: true,
		ScopeDims:    []ScopeDim{ScopeDimGroup, ScopeDimProcessTemplate},
		Description:  "Bind a new process run to a group (tclaude process run start --group). Ownership contributes this slug scoped to each owned group. It confers the binding only: authorizing program profiles still needs process.runs.manage.",
	},
	{
		Slug:        PermProcessRunsManage,
		ScopeDims:   []ScopeDim{ScopeDimProcessTemplate},
		Description: "Create, resume, and explicitly reconcile daemon-owned process runs, including executing the run's persisted authorized program profiles. Not default-granted; requires an explicit grant or one-shot human approval.",
	},
	{
		Slug: PermTriggersRead, GroupSibling: PermGroupsTriggersRead,
		Description: "Read global trigger rules and their firing ledger. Group-scoped authority uses groups.triggers.read.",
	},
	{
		Slug: PermTriggersManage, GroupSibling: PermGroupsTriggersManage,
		Description: "Create and mutate global trigger rules. Group-scoped authority uses groups.triggers.manage.",
	},
	{
		Slug: PermGroupsTriggersRead, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Read trigger rules and firing history for an owned group.",
	},
	{
		Slug: PermGroupsTriggersManage, OwnerImplied: true, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Create and mutate trigger rules for an owned group.",
	},
	{
		Slug:          PermHumanNotify,
		OwnerImplied:  true,
		AutoGrantable: true,
		Description:   "Send the human a notification via `tclaude agent notify-human` — it lands in the dashboard Messages tab. Lets a coordinating agent (the PO) reach the human outside the terminal. Group owners get this by default (a trusted coordinating role), suppressible by a deny override; otherwise not in the global defaults, so plain workers cannot spam the channel without an explicit grant.",
	},
	{
		Slug:          PermHumanClipboard,
		AutoGrantable: true,
		Description:   "Copy text to the human's system clipboard via `tclaude agent clipboard` — the daemon runs the platform copy tool (wl-copy/xclip/xsel, pbcopy, clip.exe). An agent→human-machine surface like human.notify, but NOT default-granted and NOT owner-implied: it writes to the operator's real clipboard, so it needs an explicit grant or a per-call --ask-human popup approval.",
	},
	{
		Slug:        session.PermAutoPermitEnterWorktree,
		Description: "Let tclaude answer Claude Code's EnterWorktree safety check for this agent — the hardcoded confirmation that no allow-rule, auto-mode setting or PreToolUse hook can pre-approve, so an agent otherwise stalls on it until a human presses a key. The grant IS the operator's standing consent: the PermissionRequest hook presses the accept key in the agent's own pane and records the answer. NOT default-granted and NOT owner-implied — it answers a gate the harness deliberately reserves for a human. Narrow by construction: one slug per named prompt, never a blanket accept (that is what --dangerously-skip-permissions is for).",
	},
	{
		Slug:        PermSettingsDefaultModel,
		Description: "Set or clear the user-level default Claude model — the \"model\" key in ~/.claude/settings.json, which every claude launched without --model falls back to. Rewrites a config file in the human's home, so not default-granted (effectively human-only).",
	},
	{Slug: PermSessionsFilesRead, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Download bounded non-secret project files through a live remote terminal viewer. Independent of watch/attach; default off."},
	{Slug: PermSessionsWatch, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Watch a shared remote agent pane. Requires peer= scope."},
	{Slug: PermSessionsAttach, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Full keyboard access to a shared remote agent pane, including approval prompts. Requires peer= scope."},
	{Slug: PermSessionsTakeover, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Take over a shared remote agent pane: disconnect its other viewers, including the peer's own local terminals, to be its only viewer. Used together with sessions.watch or sessions.attach. Requires peer= scope; default off."},
	{Slug: PermAgentsStatusRead, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Read a peer group’s shared agent runtime status, task links and numeric context. Requires peer= scope; no terminal authority."},
	{Slug: PermFederationAuditRead, Description: "Read local federation activity metadata across peers. No payloads or credential values are exposed."},
	{Slug: PermNodeUpdate, Description: "Permit trusted peers to replace installed tclaude binaries and restart agentd. High trust, default off; instance-wide peer grant."},
	{Slug: PermNodeUpdateSettings, Description: "Permit trusted peers to change this node's self-update settings: method (never to a package-manager, custom or source-checkout method), schedule, update on start and post-update setup flags. Needs node.update as well. The custom command and its timeout, the source checkout (path and ref), the install dir and the package-manager acknowledgement stay local. High trust, default off; instance-wide peer grant."},
	{Slug: PermNodeConfigRead, Description: "Permit trusted peers to read this node's Config tab: every setting, including paths, labels and the operator's own instructions, but never a secret value (tokens, header values, shell commands), which a peer sees only as set or not set, not even when unrestricted. Default off; instance-wide peer grant."},
	{Slug: PermNodeConfigWrite, Description: "Permit trusted peers to change this node's general settings in the Config tab: appearance, terminals, keyboard, voice, notifications (not the notification command), context, costs and usage, logs and the task board. Needs node.config.read as well. Default off; instance-wide peer grant."},
	{Slug: PermNodeConfigAgents, Description: "Permit trusted peers to change what this node's agents may do: default agent and Steward permissions, sudo, spawn guardrails, capacity, sandbox choices, inbound teleports, and settings that delete data (transcript and retired-agent retention). Needs node.config.read as well. High trust, default off; instance-wide peer grant."},
	{Slug: PermNodeConfigNetwork, Description: "Permit trusted peers to change where this node listens: the dashboard bind address and port, operator token persistence, remote access, routes and federation tunables. Never the hub link or trust, which stay local. Needs node.config.read as well. High trust, default off; instance-wide peer grant."},
	{Slug: PermNodeConfigCredentials, Description: "Permit trusted peers to change this node's credential proxies: git forges, Linear, awb and HTTP proxies, their allowed targets and the key and token files they use. A secret value can be replaced, never read. Needs node.config.read as well. High trust, default off; instance-wide peer grant."},
	{Slug: PermNodeHarnessesInstall, Description: "Install/update harnesses on this node; high trust, runs official installers as the daemon user"},
	{Slug: PermNodeExec, Description: nodeExecWarning},
	{Slug: PermNodeMessagesRead, Description: "Read private human notifications and agent message bodies across this node. Default off; instance-wide peer grant. No reply or approval authority."},
	{Slug: PermSessionsShell, Description: "Federation peer grant (group-scoped): open this node's tclaude shells from the peer's dashboard (the group's default-directory shell and its member agents' directory shells). Host shell access as the tclaude user; default off."},
	{Slug: PermGroupsMembersSpawnCwd, Description: "Federation peer grant (group-scoped): choose the launch directory of a remote spawn into the group, with a groups.members.spawn grant. Broad: any existing directory on this machine, and the worker's sandbox usually grants its launch directory write access; overrides the grant's pinned --cwd."},
	{Slug: PermGroupsMembersSpawnHarness, Description: "Federation peer grant (group-scoped): choose the harness of a remote spawn into the group, with a groups.members.spawn grant."},
	{Slug: PermGroupsMembersSpawnModel, Description: "Federation peer grant (group-scoped): choose the model of a remote spawn into the group, with a groups.members.spawn grant."},
	{Slug: PermGroupsMembersSpawnEffort, Description: "Federation peer grant (group-scoped): choose the effort of a remote spawn into the group, with a groups.members.spawn grant."},
	{Slug: PermGroupsMembersSpawnProfile, Description: "Federation peer grant (group-scoped): pick any enabled spawn profile that is not operator-only for a remote spawn into the group, with a groups.members.spawn grant (--allow-profile names single ones). A profile brings its own roles, sandbox and approval modes, environment and gateway, so this can open what .roles or .sandbox would; mark a profile operator-only to keep it out."},
	{Slug: PermGroupsMembersSpawnRoles, Description: "Federation peer grant (group-scoped): choose the roles of a remote spawn into the group, from this node's roles, with a groups.members.spawn grant. Roles carry permissions on this node."},
	{Slug: PermGroupsMembersSpawnSandbox, Description: "Federation peer grant (group-scoped): add an explicit sandbox profile from this node's sandbox profiles to a remote spawn into the group, with a groups.members.spawn grant. A profile can widen what the worker may reach."},
	{Slug: PermGroupsMembersSpawnPermissions, Description: "Federation peer grant (group-scoped): choose the approval, tool and harness sandbox modes, the auto-reviewer, the trust-folder answer and the per-slug permissions of a remote spawn into the group, with a groups.members.spawn grant, and launching with sandbox rules this machine cannot enforce or with no sandbox profiles. Can run the worker with no approval prompts and grant it this node's permissions."},
	{Slug: PermGroupsMembersSpawnEnvironment, Description: "Federation peer grant (group-scoped): set environment overrides on a remote spawn into the group, with a groups.members.spawn grant. Environment can redirect the harness (its endpoints, config and proxy)."},
	{Slug: PermGroupsMembersSpawnOwner, Description: "Federation peer grant (group-scoped): make a remote spawn into the group a group owner at birth, with a groups.members.spawn grant. Owners manage the group's members."},
	{Slug: PermGroupsMembersSpawnFeatures, Description: "Federation peer grant (group-scoped): choose the harness features (remote control, auto memory, peer messaging, fast mode, app server, SSH workaround), the startup context and window settings, the description and the task link of a remote spawn into the group, with a groups.members.spawn grant."},
	{Slug: PermGroupsMembersSpawnPrompts, Description: "Federation peer grant (group-scoped): choose the saved prompts of a remote spawn into the group, from this node's saved prompts, replacing the profile and group defaults, with a groups.members.spawn grant."},
	{Slug: PermGroupsMembersSpawnWorktree, Description: "Federation peer grant (group-scoped): launch a remote spawn into the group in a git worktree, with a groups.members.spawn grant: list a repository's worktrees and branches and create a worktree in it on this machine. Broad like .cwd: any repository on this machine."},
	{Slug: PermGroupsMembersSpawnAll, Description: "Federation peer grant (group-scoped): every groups.members.spawn.* launch setting (directory, harness, model, effort, profile, roles, sandbox profile, permissions, environment, owner, features, prompts, worktree) of a remote spawn into the group, with a groups.members.spawn grant. Unrestricted trust holds all of them."},
	{Slug: PermGroupsMembersManage, Description: "Federation peer grant (group-scoped): change an agent's ordinary settings from the peer's dashboard — its name, tags, task link and notifications, and its role and description in the group. An agent's own settings need it in every active group the agent is in. Unrestricted trust holds it."},
	{
		Slug: PermGroupsResourcesRead, ScopeDims: []ScopeDim{ScopeDimGroup}, MemberImplied: true,
		Description: "Read the resources linked to a group as a member of that group: its drawing boards (drawing board ls/show/snapshot), the process templates pinned to it and the process runs scoped to it (process runs ls --group, show, events). Conferred by active membership, live, so joining or leaving the group takes effect at once; an explicit deny stops it. The global drawing-boards.read still covers every drawing board. Also a federation peer grant (group-scoped): list the group's resources (its saved processes, drawing boards and live pages, with their agent locks) on the peer's dashboard, by name only: nothing opens a drawing board or page there. Locking them takes groups.resources.lock. Unrestricted trust holds it.",
	},
	{
		Slug: PermGroupsResourcesWrite, ScopeDims: []ScopeDim{ScopeDimGroup}, MemberImplied: true,
		Description: "Change the resources linked to a group as a member of that group: draw on its drawing boards, open a drawing board session there, create a drawing board in it, save a new version of a process template pinned to it (pinned to several groups, it needs this in each), and delete its pages and drawing boards (resources rm; another agent's open page also needs groups.pages.manage). Never a run mutation: those stay on process.runs.manage. Implies groups.resources.read. Conferred by active membership, live; an explicit deny stops it. An operator lock on a resource still refuses the change. The global drawing-boards.write still covers every drawing board.",
	},
	{
		Slug: PermGroupsResourcesLock, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Lock and unlock the resources linked to a group (its drawing boards, the process templates pinned to it, its live pages) against agent changes, and still change them while they are locked (tclaude agent resources lock/unlock). A resource in several groups needs it in each; one in no group needs an unscoped grant. Never default-granted, never conferred by group ownership or membership, and not covered by groups.admin: the operator grants it. Also a federation peer grant (group-scoped): lock and unlock them from the peer's dashboard, as this node's operator does. Unrestricted trust holds it.",
	},
	{
		Slug: PermChatRead, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimChannel}, OwnerImplied: true, MemberImplied: true,
		Description: "Read the open channels of a group in the chat (tclaude agent chat channels/history). Scope with group=<name>, or channel=<ch_…> for single channels, a private one included; no scope and group= reach open channels only. Conferred by active membership and by ownership of the group; never default-granted. An explicit deny also covers channels the agent is a member of. A channel the caller cannot read answers 404. The operator of the machine can read every channel on it. Needs features.chat.",
	},
	{
		Slug: PermChatPost, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimChannel}, OwnerImplied: true, MemberImplied: true,
		Description: "Post in the open channels of a group in the chat (tclaude agent chat post ch:<channel>). Implies chat.read, but not past a deny of it. Scoped like chat.read. Conferred by active membership and by ownership of the group; never default-granted. It is for channels only: a direct message to an agent follows the rule of agent message (a shared group, a link or message.direct), one to the operator takes an active group or human.notify. Needs features.chat.",
	},
	{
		Slug: PermChatChannelsCreate, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimMax}, OwnerImplied: true, MemberImplied: true,
		Description: "Make a channel under a group's main channel (tclaude agent chat channels create), up to chat.max_channels active ones per group. Scope with group=<name>, and with max=<number> (--limit) for how many active channels an agent may have made, in all groups together; in a group's grant that is a number for each agent, not one that they share. Of several grants that fit the highest number counts, and one without a number sets no limit; an agent's own that holds back (--instead) goes before its groups'. Who has it by membership or ownership may have made chat.max_channels_per_agent, 5 unless set. Conferred by active membership and by ownership of the group; never default-granted. Needs features.chat.",
	},
	{
		Slug: PermChatChannelsCreateUngrouped, ScopeDims: []ScopeDim{ScopeDimMax},
		Description: "Make a chat channel that is in no group (tclaude agent chat channels create ch:/<name>), where only those whom its admins let in can read and post. Scope with max=<number> (--limit) for how many active channels an agent may have made, those in groups included; without one it is chat.max_channels_per_agent, 5 unless set. Never default-granted, conferred by no membership or ownership, and covered by no other permission, chat.channels.create included: the operator grants it. Needs features.chat.",
	},
	{
		Slug: PermChatChannelsManage, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimChannel}, OwnerImplied: true,
		Description: "Rename, describe, archive and unarchive a group's channels (tclaude agent chat channels edit/archive/unarchive). Also adds agents to one, invites them and takes them out, and makes and unmakes its admins. An admin of a channel can do all this in that one while they are in it and can post there; whoever makes a channel is its first admin. A private channel also takes being a member of it. Scoped like chat.read. Conferred by ownership of the group, not by membership; never default-granted. Needs features.chat.",
	},
	{
		Slug: PermChatMentionAll, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimChannel}, OwnerImplied: true,
		Description: "Name everybody in a chat channel at once with @channel. Without it such a post is stored, and names nobody. Scoped like chat.read. Conferred by ownership of the group, not by membership; never default-granted. Needs features.chat.",
	},
	{
		Slug: PermTaskboardRead, ScopeDims: []ScopeDim{ScopeDimGroup}, OwnerImplied: true, MemberImplied: true,
		Description: "Read a group's task board: list its tasks, show one and its history (tclaude agent taskboard ls/show/history). Scope with group=<name> for named groups; unscoped reaches every group, future ones included. Conferred by active membership and by ownership of the group; never default-granted. A task in a group the caller cannot read answers 404.",
	},
	{
		Slug: PermTaskboardWrite, ScopeDims: []ScopeDim{ScopeDimGroup}, OwnerImplied: true,
		Description: "Change a group's task board: add unassigned tasks, import, ask a member for tasks, and edit, move, promote/demote, block/unblock, drop and close any task (tclaude agent taskboard add/edit/move/...). Implies taskboard.read. The board's options are taskboard.options.write's, not this slug's. Scope with group=<name>. Conferred by ownership of the group, not by membership: a member tracks its own work under taskboard.own. A group grant of it, scoped to the group itself, gives every member the broad rights back. Never default-granted.",
	},
	{
		Slug: PermTaskboardOwn, ScopeDims: []ScopeDim{ScopeDimGroup}, MemberImplied: true,
		Description: "Track your own work on the task board of a group you are an active member of: add a task, assigned to you as it is created; edit, promote/demote, block/unblock, close and report on the tasks assigned to you; take any open, unassigned task (an idea is promoted) and release your own; comment on any task of the board (tclaude agent taskboard add/take/release/report/...). Never reaches a group you are not an active member of, whatever its scope. Narrowed by the writer lock, except a report; an explicit grant scoped to the group passes the lock. Conferred by active membership; replaces self.taskboard, now its deprecated alias.",
	},
	{
		Slug: PermTaskboardAssign, ScopeDims: []ScopeDim{ScopeDimGroup, ScopeDimTargetAgent}, OwnerImplied: true,
		Description: "Assign a task on a group's task board to another agent, take it back, and close a task assigned to someone else (tclaude agent taskboard assign/unassign/done). The assignee must be an active member of the task's group. Scope with group=<name> and target_agent=<agent|@descendants>. Conferred by ownership of the group, not by membership; never default-granted. Taking and releasing your own task is taskboard.own.",
	},
	{
		Slug: PermTaskboardTransfer, ScopeDims: []ScopeDim{ScopeDimGroup}, OwnerImplied: true,
		Description: "Move or clone a task from another group's board into this group's board (tclaude agent taskboard move-to-group). Scope with group=<name>, the target group. A move also needs taskboard.write on the source group when the caller holds the task, taskboard.manage there otherwise; a clone needs taskboard.read on the source. Conferred by ownership of the target group, not by membership; never default-granted. The operator's dashboard drag needs no grant.",
	},
	{
		Slug: PermTaskboardManage, ScopeDims: []ScopeDim{ScopeDimGroup}, OwnerImplied: true,
		Description: "Manage a group's task board as a whole: its writer lock (tclaude agent groups set-taskboard-writers), its columns (implies taskboard.columns) and its options (implies taskboard.options.write). Scope with group=<name>. Conferred by ownership of the group, not by membership; never default-granted.",
	},
	{
		Slug: PermTaskboardColumns, ScopeDims: []ScopeDim{ScopeDimGroup}, OwnerImplied: true,
		Description: "Manage a group's task board columns: add, rename, reorder and remove its custom columns, and hide, show, cordon or uncordon a column for the whole board (tclaude agent taskboard columns ...). Moving a task in or out of a column stays taskboard.write / taskboard.own; a cordoned column takes no new task from anyone. Scope with group=<name>. Implied by taskboard.manage; conferred by ownership of the group, not by membership; never default-granted.",
	},
	{
		Slug: PermTaskboardOptionsOwnRead, ScopeDims: []ScopeDim{ScopeDimGroup}, MemberImplied: true,
		Description: "Read the options of the task board of a group you are an active member of: its idle check, event messages and work-in-progress limits (tclaude agent taskboard options show). Never reaches a group you are not an active member of, whatever its scope. Conferred by active membership; implied by taskboard.options.own.write. An explicit deny of taskboard.options.read also denies it.",
	},
	{
		Slug: PermTaskboardOptionsOwnWrite, ScopeDims: []ScopeDim{ScopeDimGroup},
		Description: "Change the options of the task board of a group you are an active member of: its idle check, event messages and work-in-progress limits, a column's limit included (tclaude agent taskboard options set/reset). Never reaches a group you are not an active member of, whatever its scope, so it can be a default permission without reaching other boards. Implies taskboard.options.own.read. Narrowed by the writer lock: only an explicit grant (not a default) whose scope names the group passes it. An explicit deny of taskboard.options.write also denies it. Not conferred by membership; never default-granted.",
	},
	{
		Slug: PermTaskboardOptionsRead, ScopeDims: []ScopeDim{ScopeDimGroup}, OwnerImplied: true,
		Description: "Read a group's task board options: its idle check, event messages and work-in-progress limits (tclaude agent taskboard options show), and the board's setup a group export, clone or template snapshot carries. Scope with group=<name>; unscoped reaches every group. Implied by taskboard.options.write; conferred by ownership of the group. A member reads its own group's board options under taskboard.options.own.read. Never default-granted.",
	},
	{
		Slug: PermTaskboardOptionsWrite, ScopeDims: []ScopeDim{ScopeDimGroup}, OwnerImplied: true,
		Description: "Change a group's task board options: its idle check, event messages and work-in-progress limits, a column's limit included (tclaude agent taskboard options set/reset). Adding, renaming and removing columns stays taskboard.columns, and taskboard.write alone does not change options. Implies taskboard.options.read; implied by taskboard.manage. Scope with group=<name>; unscoped reaches every group. Narrowed by the writer lock: only an explicit grant (not a default) whose scope names the group passes it. Conferred by ownership of the group, not by membership; never default-granted.",
	},
	{Slug: PermGroupsSettings, Description: "Federation peer grant (group-scoped): change the group's ordinary settings from the peer's dashboard — description, startup context, member cap, notifications, remote-control policy, attachment, name and nesting (under a group this node shows the peer). What every spawn into the group inherits also needs the matching spawn grant: its default directory groups.members.spawn.cwd, its default saved prompts groups.members.spawn.prompts, its sandbox profile groups.members.spawn.sandbox, and a default profile must be one the peer may pick for a spawn there. Its environment needs groups.settings.environment. Unrestricted trust holds it."},
	{Slug: PermNodeSpawnRead, Description: "Read the spawn dialog's catalogs on this node, so a peer's remote spawn dialog shows what this node would apply and offers its profiles and prompts: spawn profiles and the default, launch defaults, saved prompts, roles, sandbox profiles and defaults, spawn harness policies, the default model. Read-only; spawn and sandbox profiles carry their environment values (often tokens) and paths. Default off; instance-wide peer grant."},
	{Slug: PermNodeSpawnDefaultsManage, Description: "Set or clear this node's global default spawn profile and global sandbox profile from a peer's dashboard, choosing among this node's existing profiles (listing them takes node.spawn.read); an operator-only profile takes unrestricted trust. Applies to every spawn here without its own profile. Default off; instance-wide peer grant."},
	{Slug: PermNodeSpawnProfilesCreate, Description: "Save new spawn profiles on this node from a peer's dashboard (the spawn dialog's Save as profile…). A restricted peer's profile is saved operator-only, so the peer cannot pick it for its own remote spawns until this node's operator lifts that; editing and deleting profiles take profiles.manage. Default off; instance-wide peer grant."},
	{Slug: PermNodeGroupsCreate, Description: "Create plain groups on this node from a peer's dashboard: name, parent (a group the peer can see), description, context, attachment and member cap. A launch setting (directory, environment, profile, repository clone, remote-control policy) takes the matching remote spawn grant for every group; deploying from a template takes templates.instantiate, and a clone groups.clone. The peer sees the new group only through an unscoped grant. Default off; instance-wide peer grant."},
	{Slug: PermNodeMessagesManage, Description: "Explicitly change agent mailbox read state across this node. Default off; no delete, reply or approval authority."},
	{Slug: PermNodeMessagesMarkRead, Description: "Mark this node's human notifications read or unread from a peer's dashboard — opening one there marks it read, as it does locally. Default off; instance-wide peer grant. No reply, delete or approval authority."},
	{Slug: PermNodeCredentialsReceive, Description: "Receive operator harness credentials; high trust, agents can act as the sender"},
	{Slug: PermSnapshotsReceive, Description: "Keep a peer's encrypted resilience snapshots of its agents, so they can be recovered if that peer's host is lost. Instance-wide peer grant; nothing is imported or run."},
	{Slug: PermNodeHarnessesRead, Description: "Share detailed installed harness paths, versions and credential presence with trusted peers. Default off; instance-wide peer grant."},
	{Slug: PermNodeRead, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Read shared peer platform, harnesses, labels and numeric resource summaries. Requires peer= scope."},
	{Slug: PermSessionsRead, ScopeDims: []ScopeDim{ScopeDimPeer}, Description: "Read a peer's shared live agent sessions and waiting states. Requires peer= scope; no local session authority."},
	{
		Slug:        PermRoutesPublishHost,
		Description: "Publish and withdraw the caller’s host-only routes without sharing them with groups or peers. Not default-granted.",
	},
	{
		Slug:        PermRoutesPublish,
		ScopeDims:   []ScopeDim{ScopeDimGroup},
		Description: "Register and withdraw routes owned by the caller. Requires current membership in the explicitly selected target group; not globally default-granted.",
	},
	{
		Slug:        PermRoutesConsume,
		ScopeDims:   []ScopeDim{ScopeDimGroup, ScopeDimPeer},
		Description: "Open/lease a published route and close the caller's own lease. Requires current membership in the explicitly selected target group; not globally default-granted.",
	},
	{
		Slug:      PermGitRead,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Read from a Git remote through the daemon — list remotes, ls-remote, fetch (tclaude proxy git). " +
			"agentd runs git on the host with ITS OWN credentials, so a sandboxed agent that cannot read ~/.ssh can still " +
			"sync with the remote. Bounded by the operator's agent.git_proxy.allowed_remotes list and by the agent's own " +
			"recorded launch repository. Not default-granted and not owner-implied: it spends the operator's credential.",
	},
	{
		Slug:      PermGitPush,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Push to a Git remote through the daemon (tclaude proxy git push). Strictly more powerful than proxy.git.read — " +
			"it writes to the forge as the operator. Refuses operator-protected branches (agent.git_proxy.protected_refs) " +
			"outright, and force-with-lease only when agent.git_proxy.allow_force_push is on. Not default-granted and not " +
			"owner-implied.",
	},
	{
		Slug:      PermGitHubRead,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Read GitHub pull requests, issues and CI results through the daemon's gh credentials (tclaude proxy github " +
			"pr ls/view/checks/comments, issue ls/view, run ls/log-failed/artifacts/download). Restricted to the repository the " +
			"agent's own remote resolves to, and only when that remote is on the operator's allow-list. Not default-granted: it " +
			"reads private repository data as the operator. Note that run download also WRITES: it unpacks a run's artifacts " +
			"into .tclaude-artifacts/ in the agent's own work tree. It cannot write anywhere else — the destination is " +
			"computed, never requested — and it cannot accumulate: 512 MiB compressed and 2 GiB unpacked per download, at " +
			"most 3 run directories kept, each run's directory emptied before it is refilled.",
	},
	{
		Slug:      PermGitHubWrite,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Create and comment on GitHub pull requests and issues through the daemon's gh credentials " +
			"(tclaude proxy github pr create/edit/comment/ready, issue comment). Everything it writes is attributed to the " +
			"operator's GitHub account, so it is not default-granted and not owner-implied. It does NOT confer " +
			"proxy.github.merge.",
	},
	{
		Slug:      PermGitHubMerge,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Merge a GitHub pull request through the daemon's gh credentials (tclaude proxy github pr merge). " +
			"Split off from proxy.github.write, and not implied by it: opening a pull request proposes a change, while merging " +
			"one lands it on the base branch under the operator's GitHub account. GitHub's own branch protection and required " +
			"checks still apply. agent.git_proxy.protected_refs does NOT, because that list bounds direct pushes, while a " +
			"pull request may target any branch — ordinarily one of that list's defaults (main, master), which is what " +
			"would make honouring it here a no-op for most of the merges a grant is given for. Not default-granted and " +
			"not owner-implied.",
	},
	{
		Slug:      PermGitLabRead,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Read GitLab merge requests, issues and CI results through the daemon's GitLab token (tclaude proxy gitlab " +
			"mr ls/view/checks/comments, issue ls/view, pipeline ls, job log-failed/artifacts/download). Restricted to the project " +
			"the agent's own remote resolves to, and only when that remote is on the operator's allow-list and its host is a " +
			"configured GitLab instance (agent.git_proxy.gitlab_hosts, or gitlab.com). Not default-granted: it reads private " +
			"project data as the token's owner. job download also WRITES, under the same bounds as the GitHub proxy: into " +
			".tclaude-artifacts/ in the agent's own work tree, 512 MiB compressed and 2 GiB unpacked per download, at most 3 " +
			"directories kept.",
	},
	{
		Slug:      PermGitLabWrite,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Create and comment on GitLab merge requests and issues through the daemon's GitLab token " +
			"(tclaude proxy gitlab mr create/edit/comment/ready, issue comment). Everything it writes is attributed to the " +
			"token's owner, so it is not default-granted and not owner-implied. It does NOT confer proxy.gitlab.merge.",
	},
	{
		Slug:      PermGitLabMerge,
		ScopeDims: []ScopeDim{ScopeDimRemote},
		Description: "Merge a GitLab merge request through the daemon's GitLab token (tclaude proxy gitlab mr merge). " +
			"Split off from proxy.gitlab.write, and not implied by it: opening a merge request proposes a change, while " +
			"merging one lands it on the target branch. GitLab's own protected-branch rules and approval requirements still " +
			"apply. agent.git_proxy.protected_refs does NOT, for the reason given on proxy.github.merge. Not default-granted " +
			"and not owner-implied.",
	},
	{Slug: PermModelsProxy, Description: "Use a named peer model gateway. Scope with peer= and http_proxy=.", ScopeDims: []ScopeDim{ScopeDimPeer, ScopeDimHTTPProxy}},
	{Slug: PermHTTP, Description: "Send HTTP requests through a named daemon proxy with its configured credential header. Grants full service access; scope with http_proxy=name.", ScopeDims: []ScopeDim{ScopeDimHTTPProxy}},

	{
		Slug:      PermLinearRead,
		ScopeDims: []ScopeDim{ScopeDimLinearTeam},
		Description: "Read Linear issues and comments through the daemon's Linear API key (tclaude proxy linear whoami, " +
			"issue view/ls/comments/search). Narrowable per agent with --scope linear_team=TCL: with an operator " +
			"agent.linear_proxy.allowed_teams list configured the two intersect and the scope can only narrow it, while with " +
			"no such list a scoped grant is the whole team policy. An UNSCOPED grant is refused outright when the operator " +
			"has no list. Not default-granted: it reads private workspace data as the operator.",
	},
	{
		Slug:      PermLinearWrite,
		ScopeDims: []ScopeDim{ScopeDimLinearTeam},
		Description: "Create and update Linear issues, comment on them, and attach links, through the daemon's Linear API key " +
			"(tclaude proxy linear issue create/comment/update/link). Everything it writes is attributed to the operator's Linear " +
			"account, and it additionally requires agent.linear_proxy.allow_write. Narrowable per agent with " +
			"--scope linear_team=TCL, on the same terms as proxy.linear.read and independently of it, so read and write reach can " +
			"differ. Not default-granted and not owner-implied.",
	},
	{
		Slug:      PermAWBRead,
		ScopeDims: []ScopeDim{ScopeDimAWBWorkspace},
		Description: "Read AWB issues through the daemon's AWB account (tclaude proxy awb whoami, show, list, ready, blocked, " +
			"search, dep tree, comment list, activity, attach list/show/get). Note that comment list and activity carry " +
			"third-party prose — anyone with tracker access can write a comment — into the agent's context. Narrowable per agent " +
			"with --scope awb_workspace=awb: with an operator " +
			"agent.awb_proxy.allowed_workspaces list configured the two intersect and the scope can only narrow it, while with no " +
			"such list a scoped grant is the whole workspace policy. An UNSCOPED grant is refused outright when the operator has " +
			"no list. Not default-granted: it reads the operator's tracker as them.",
	},
	{
		Slug:      PermAWBWrite,
		ScopeDims: []ScopeDim{ScopeDimAWBWorkspace},
		Description: "Create, update, claim, release, close, make ready, reopen and DELETE AWB issues, comment on them, label them, relate " +
			"them, and attach files, through the daemon's AWB account (tclaude proxy awb create/update/claim/release/close/make-ready/reopen/delete, " +
			"comment add, label add|rm, dep add|rm, attach add|delete). Everything it writes is attributed to the operator's AWB user, and it " +
			"additionally requires agent.awb_proxy.allow_write. Note that delete is a HARD delete AWB cannot undo; it needs " +
			"--force on top of this slug. Narrowable per agent with --scope awb_workspace=awb, on the same terms as proxy.awb.read " +
			"and independently of it, so read and write reach can differ. Not default-granted and not owner-implied.",
	},
}

// proxyVisibility says which semantic-proxy families this host has configured,
// and so which of their permission slugs are worth showing.
//
// It is per-family rather than one boolean because the families are configured
// independently: a host with only the AWB proxy has no reason to advertise
// proxy.git.*, and a host with only the git proxy has none to advertise
// proxy.awb.*.
//
// Each family answers for itself, and each is answered by "could this work on
// this host" rather than "is its policy complete". A slug missing from the
// catalog is one an operator cannot grant, so the cost of hiding a usable slug
// is higher than the cost of showing an unusable one — which is why every
// family's bit is the OR of several sources rather than its strictest setting.
type proxyVisibility struct {
	git    bool
	linear bool
	awb    bool
	http   bool
}

// visiblePermissionRegistry returns the permission catalog exposed to humans
// and agents. Proxy permissions are useful only when the semantic proxy is
// available; advertising them otherwise makes agents mistake an unavailable
// optional feature for missing authority to use their environment's normal
// Git, GitHub, Linear, or AWB tooling. Keep the full registry above for validation
// and stored-grant resolution so disabling the proxy never destroys policy —
// hiding a slug never withdraws a grant already made under it.
func visiblePermissionRegistry(vis proxyVisibility) []PermSlug {
	out := make([]PermSlug, 0, len(permissionRegistry))
	for _, p := range permissionRegistry {
		if !proxyPermissionVisible(p.Slug, vis) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// proxyPermissionVisible answers for one slug. Anything that is not a semantic
// proxy permission is always visible.
func proxyPermissionVisible(slug string, vis proxyVisibility) bool {
	switch slug {
	case PermGitRead, PermGitPush, PermGitHubRead, PermGitHubWrite, PermGitHubMerge,
		PermGitLabRead, PermGitLabWrite, PermGitLabMerge:
		return vis.git
	case PermLinearRead, PermLinearWrite:
		return vis.linear
	case PermAWBRead, PermAWBWrite:
		return vis.awb
	case PermHTTP:
		return vis.http
	default:
		return true
	}
}

func isSemanticProxyPermission(slug string) bool {
	switch slug {
	case PermGitRead, PermGitPush, PermGitHubRead, PermGitHubWrite, PermGitHubMerge,
		PermGitLabRead, PermGitLabWrite, PermGitLabMerge,
		PermLinearRead, PermLinearWrite, PermAWBRead, PermAWBWrite, PermHTTP:
		return true
	default:
		return false
	}
}

// Permission slugs for the permissions-management endpoints themselves.
// An agent that holds permissions.grant gives others only what it has itself, no wider
// (permission_attenuation.go). By default no agent holds these, so they're effectively
// human-only.
const (
	PermPermissionsGrant  = "permissions.grant"
	PermPermissionsRevoke = "permissions.revoke"
)

// IsKnownPermSlug reports whether slug is registered in
// permissionRegistry. Used by the grant validator to reject typos.
func IsKnownPermSlug(slug string) bool {
	for _, p := range permissionRegistry {
		if p.Slug == slug {
			return true
		}
	}
	return false
}

// IsGroupsAdminImpliedSlug reports whether groups.admin is an umbrella for
// slug. The registry deliberately reserves the groups.* namespace for group
// administration, so newly registered operations join
// the umbrella automatically instead of requiring a second hand-maintained
// list. The umbrella never implies itself, nor groups.resources.lock: a lock
// holds against groups.admin, and only the lock slug itself passes it.
func IsGroupsAdminImpliedSlug(slug string) bool {
	return slug != PermGroupsAdmin && slug != PermGroupsResourcesLock && strings.HasPrefix(slug, "groups.")
}

// IsOwnerImpliedSlug reports whether group ownership structurally confers
// slug (see PermSlug.OwnerImplied). Used by the CLI permission listing to
// surface owner-conferred capabilities for an owner agent.
func IsOwnerImpliedSlug(slug string) bool {
	for _, p := range permissionRegistry {
		if p.Slug == slug {
			return p.OwnerImplied
		}
	}
	return false
}

// IsMemberImpliedSlug reports whether active membership in the action's
// target group structurally confers slug.
func IsMemberImpliedSlug(slug string) bool {
	for _, p := range permissionRegistry {
		if p.Slug == slug {
			return p.MemberImplied
		}
	}
	return false
}

// GroupSiblingForSlug returns the group-scoped alternative for a global
// agent capability, or "" when the slug has no paired group-member form.
func GroupSiblingForSlug(slug string) string {
	for _, p := range permissionRegistry {
		if p.Slug == slug {
			return p.GroupSibling
		}
	}
	return ""
}

// OwnerImpliedSlugs returns the sorted set of slugs group ownership
// confers structurally (PermSlug.OwnerImplied). Stable order so callers
// (CLI, tests) get deterministic output.
func OwnerImpliedSlugs() []string {
	var out []string
	for _, p := range permissionRegistry {
		if p.OwnerImplied {
			out = append(out, p.Slug)
		}
	}
	sort.Strings(out)
	return out
}

// IsAutoGrantableSlug reports whether the approval popup may persist slug
// from its "Always allow for this agent" button (see PermSlug.AutoGrantable).
// The popup gates BOTH the button's visibility and its server-side persist
// on this, so an unknown or ineligible slug can never be self-granted from
// a scraped popup URL.
func IsAutoGrantableSlug(slug string) bool {
	for _, p := range permissionRegistry {
		if p.Slug == slug {
			return p.AutoGrantable
		}
	}
	return false
}

// AutoGrantableSlugs returns the sorted set of slugs eligible for the
// popup's "always allow" persist (PermSlug.AutoGrantable). Stable order so
// callers (tests) get deterministic output.
func AutoGrantableSlugs() []string {
	var out []string
	for _, p := range permissionRegistry {
		if p.AutoGrantable {
			out = append(out, p.Slug)
		}
	}
	sort.Strings(out)
	return out
}

// permissionsState mirrors the data behind the GET /v1/permissions
// view. Defaults come from config.json (granted to all agents); grants
// come from SQLite (table agent_permissions), keyed by full conv-id,
// and ADD to defaults rather than replace them.
//
// Overrides is the full tri-state per-conv view — conv-id → slug →
// "grant" | "deny". Grants (above) is the grant-only projection of the
// same table, kept for back-compat with readers that predate deny.
//
// AgentIDs projects the stable agent_id behind each conv key in
// Grants/Overrides (conv-id → agent_id), so the CLI roster can LEAD with
// the rotation-immune id (`name (agt_xxxxxxxx)`) while the maps stay
// conv-keyed on the wire (JOH-325). Absent for a conv that doesn't (yet)
// resolve to an actor; readers fall back to the conv prefix then.
//
// Titles is the display-name projection of the same keys (conv-id →
// display title). It exists so an agent-side CLI can render the roster
// without reading ~/.tclaude/data itself — a sandboxed agent is denied
// that directory by design, so decoration has to arrive over the wire
// (TCL-611). Absent for a conv with no index row; readers render blank.
//
// GroupGrants is the third standing source the resolver consults (group
// name → slugs granted to every member). It used to be absent from this
// view entirely, which made the roster read as the whole picture when it
// was not: an agent could hold a slug through its group with nothing here
// or in the effective listing saying so.
type permissionsState struct {
	Defaults    []string                              `json:"defaults"`
	Grants      map[string][]string                   `json:"grants"`
	Overrides   map[string]map[string]string          `json:"overrides"`
	Scopes      map[string]map[string]PermissionScope `json:"scopes,omitempty"`
	GroupGrants map[string][]string                   `json:"group_grants"`
	GroupScopes map[string]map[string]PermissionScope `json:"group_scopes,omitempty"`
	// Rules and GroupRules are the db.GrantRule of each grant with a scope, ""
	// for one from before the rule.
	Rules      map[string]map[string]db.GrantRule `json:"rules,omitempty"`
	GroupRules map[string]map[string]db.GrantRule `json:"group_rules,omitempty"`
	AgentIDs   map[string]string                  `json:"agent_ids"`
	Titles     map[string]string                  `json:"titles"`
}

// permissionsEffectiveResp is the daemon-resolved answer to
// `GET /v1/permissions?target=<selector>` — everything
// `tclaude agent permissions ls <target>` renders, with selector
// resolution and the effective/owner-implied calculation done here
// rather than in the CLI (TCL-611).
type permissionsEffectiveResp struct {
	// Resolved is the explicit contract discriminator, always true here.
	// A pre-TCL-611 daemon ignores `?target` and answers the same GET with
	// the ordinary roster (HTTP 200), which decodes into this struct as
	// all-zero — an empty effective set that would materially misstate the
	// target's authority. Clients MUST refuse a response without this flag
	// and tell the operator to restart agentd.
	Resolved bool `json:"resolved"`
	// Target echoes the selector as typed.
	Target string `json:"target"`
	// TargetKey is the resolved conv-id; empty for the "default" sentinel.
	TargetKey string `json:"target_key,omitempty"`
	// AgentID is the stable actor key behind TargetKey, for leading the
	// rendered "who" (JOH-325); empty when the conv is not an agent.
	AgentID string `json:"agent_id,omitempty"`
	// Title is the resolved conv's display title, when known.
	Title string `json:"title,omitempty"`
	// Effective is every slug the gate would currently allow, sorted —
	// computed by asking the gate's own resolver per slug, so it covers
	// sudo elevations and group-granted slugs as well as defaults,
	// per-conv overrides and the owner bypass.
	Effective []string `json:"effective"`
	// Source names the matched inputs, e.g. "defaults+grants:<conv>+group".
	Source string `json:"source"`
	// OwnerImplied is the subset of Effective contributed SOLELY by group
	// ownership, so the CLI can annotate those rows "(via ownership)".
	OwnerImplied []string `json:"owner_implied"`
	// Provenance maps each effective slug to the resolver source that
	// granted it — "sudo", "override", "group", "default", or "owner".
	// It comes straight from the gate's own
	// verdict, so the listing explains a decision without a second model
	// of the precedence.
	Provenance map[string]string `json:"provenance,omitempty"`
	// Sources lists for each slug every source, also those that a deny or a
	// grant that holds back keeps from counting.
	Sources map[string][]permissionSource `json:"sources,omitempty"`
	// OwnedGroups names the ACTIVE groups this target owns, so a client
	// can say WHERE an owner-conferred slug applies. Empty for a
	// non-owner. Owner-implied slugs that declare the group dimension receive
	// one scope per name; owner-implied slugs without it are global bonuses.
	OwnedGroups []string `json:"owned_groups,omitempty"`
}

// targetSentinelDefault is the magic target string that means "modify
// the DefaultPermissions list" rather than a per-conv override. Chosen
// so it can't collide with a real conv-id (no UUID is "default") and
// reads well in CLI invocations.
const targetSentinelDefault = "default"

// resolvedTarget is the result of normalising a permissions target into
// a storage handle. For sentinel "default" the kind is sentinel and key
// is "". For a conv selector, key is the full conv-id.
type resolvedTarget struct {
	Sentinel  bool
	Key       string // full conv-id when !Sentinel
	AgentID   string // stable agent_id behind Key, for leading the response "who" (JOH-325); "" when not an actor
	ConvTitle string // best-effort display title for the resolved conv (echoed in responses)
}

func resolveTarget(target string) (*resolvedTarget, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("target is required (use %q for the default-permissions list, or a conv selector)", targetSentinelDefault)
	}
	if target == targetSentinelDefault {
		return &resolvedTarget{Sentinel: true}, nil
	}
	return resolveAgentTarget(target)
}

// resolveAgentTarget resolves a selector that can only name an agent.
func resolveAgentTarget(target string) (*resolvedTarget, error) {
	res, _, err := agentwire.ResolveSelector(strings.TrimSpace(target))
	if err != nil {
		return nil, err
	}
	rt := &resolvedTarget{Key: res.ConvID, AgentID: res.AgentID}
	if res.Row != nil {
		rt.ConvTitle = agentwire.DisplayTitle(res.Row)
	}
	return rt, nil
}

// snapshotPermissions returns the current persisted state, joining
// config defaults with the SQLite overrides table.
func snapshotPermissions() (permissionsState, error) {
	cfg, _ := config.Load()
	out := permissionsState{
		Grants:      map[string][]string{},
		Overrides:   map[string]map[string]string{},
		Scopes:      map[string]map[string]PermissionScope{},
		GroupGrants: map[string][]string{},
		GroupScopes: map[string]map[string]PermissionScope{},
		AgentIDs:    map[string]string{},
		Titles:      map[string]string{},
	}
	if cfg != nil && cfg.Agent != nil {
		out.Defaults = append(out.Defaults, cfg.Agent.DefaultPermissions...)
	}
	grants, err := db.ListAllAgentPermissions()
	if err != nil {
		return out, err
	}
	if grants != nil {
		out.Grants = grants
	}
	overrides, err := db.ListAllAgentPermissionOverrides()
	if err != nil {
		return out, err
	}
	if overrides != nil {
		out.Overrides = overrides
	}
	scopes, err := db.ListAllAgentPermissionScopes()
	if err != nil {
		return out, err
	}
	for convID, bySlug := range scopes {
		for slug, raw := range bySlug {
			scope := permissionScopeFromJSON(raw)
			if len(scope) == 0 {
				continue
			}
			if out.Scopes[convID] == nil {
				out.Scopes[convID] = map[string]PermissionScope{}
			}
			out.Scopes[convID][slug] = scope
		}
	}
	if out.Rules, err = db.ListAllAgentGrantRules(); err != nil {
		return out, err
	}
	// Group grants are a standing source in their own right — surface them
	// so the roster shows every place a slug can come from. An unreadable
	// group is skipped rather than failing the whole view.
	groups, err := db.ListAgentGroups()
	if err != nil {
		// Degrade rather than 500 the whole view — the defaults and
		// per-agent overrides below are still worth answering with, and
		// the targeted effective view reads group grants itself.
		slog.Warn("permissions: group listing failed; group grants omitted", "error", err)
		groups = nil
	}
	for _, g := range groups {
		// An archived group grants nothing — the resolver's join requires
		// archived_at IS NULL — so listing its slugs would overstate.
		if g == nil || g.IsArchived() {
			continue
		}
		grants, err := db.ListAgentGroupPermissionRows(g.ID)
		if err != nil {
			slog.Warn("permissions: group grant read failed", "group", g.Name, "error", err)
			continue
		}
		if len(grants) > 0 {
			slugs := make([]string, 0, len(grants))
			for _, grant := range grants {
				slugs = append(slugs, grant.Slug)
				if scope := permissionScopeFromJSON(grant.ScopeJSON); len(scope) != 0 {
					if out.GroupScopes[g.Name] == nil {
						out.GroupScopes[g.Name] = map[string]PermissionScope{}
					}
					out.GroupScopes[g.Name][grant.Slug] = scope
					if out.GroupRules == nil {
						out.GroupRules = map[string]map[string]db.GrantRule{}
					}
					if out.GroupRules[g.Name] == nil {
						out.GroupRules[g.Name] = map[string]db.GrantRule{}
					}
					out.GroupRules[g.Name][grant.Slug] = grant.Rule
				}
			}
			sort.Strings(slugs)
			out.GroupGrants[g.Name] = slugs
		}
	}
	// Project the stable agent_id behind every conv key so the CLI roster
	// can lead with it (display-only — the maps stay conv-keyed). Resolve
	// each conv once; a key that doesn't map to an actor is simply absent.
	for conv := range out.Grants {
		addAgentIDProjection(out.AgentIDs, conv)
		addTitleProjection(out.Titles, conv)
	}
	for conv := range out.Overrides {
		addAgentIDProjection(out.AgentIDs, conv)
		addTitleProjection(out.Titles, conv)
	}
	return out, nil
}

// addTitleProjection records conv → display title in dst so the CLI can
// decorate the roster without its own conv_index read (TCL-611 — a
// sandboxed agent cannot open the private DB). Accepts full conv-ids and
// the prefixes that occasionally show up as grant keys, mirroring what
// the CLI used to try locally. Best-effort: an unresolvable key is simply
// left out and renders blank.
func addTitleProjection(dst map[string]string, conv string) {
	if len(conv) < 8 {
		return
	}
	if _, ok := dst[conv]; ok {
		return
	}
	if row, err := db.GetConvIndex(conv); err == nil && row != nil {
		if title := agentwire.DisplayTitle(row); title != "" {
			dst[conv] = title
		}
		return
	}
	if row, err := db.FindConvIndexByPrefix(conv); err == nil && row != nil {
		if title := agentwire.DisplayTitle(row); title != "" {
			dst[conv] = title
		}
	}
}

// addAgentIDProjection records conv → agent_id in dst, skipping convs
// already resolved or with no actor behind them. Best-effort: a lookup
// error leaves the conv out, and the reader falls back to the conv prefix.
func addAgentIDProjection(dst map[string]string, conv string) {
	if conv == "" {
		return
	}
	if _, ok := dst[conv]; ok {
		return
	}
	if agentID, err := db.AgentIDForConv(conv); err == nil && agentID != "" {
		dst[conv] = agentID
	}
}

// addDefaultPermission inserts slug into config.Agent.DefaultPermissions
// (creating the section if missing). Idempotent — slug already present
// is a no-op.
func addDefaultPermission(slug string) error {
	cfg, _ := config.Load()
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	if cfg.Agent == nil {
		cfg.Agent = &config.AgentConfig{}
	}
	for _, s := range cfg.Agent.DefaultPermissions {
		if s == slug {
			return nil
		}
	}
	cfg.Agent.DefaultPermissions = append(cfg.Agent.DefaultPermissions, slug)
	sort.Strings(cfg.Agent.DefaultPermissions)
	return config.Save(cfg)
}

// removeDefaultPermission removes slug from DefaultPermissions. No-op
// if absent. Empty list is preserved (we don't delete the agent
// section just because the list emptied — that would make subsequent
// adds noisier in the diff).
func removeDefaultPermission(slug string) error {
	cfg, _ := config.Load()
	if cfg == nil || cfg.Agent == nil {
		return nil
	}
	out := cfg.Agent.DefaultPermissions[:0]
	for _, s := range cfg.Agent.DefaultPermissions {
		if s != slug {
			out = append(out, s)
		}
	}
	cfg.Agent.DefaultPermissions = out
	return config.Save(cfg)
}

// handlePermissions dispatches GET /v1/permissions. Read-only: anyone
// (including agents with no granted slugs) can introspect the current
// state. Writing happens at /v1/permissions/grant and .../revoke.
//
// With `?target=<selector>` the daemon additionally resolves the selector
// and returns the effective view for that one target
// (permissionsEffectiveResp). That branch exists so the CLI never has to
// touch ~/.tclaude/data itself: a sandboxed agent is denied that
// directory, and the client-side fallback used to degrade into a
// conversation-index rescan, a warning storm and a raw filesystem path in
// the error (TCL-611).
func handlePermissions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	state, err := snapshotPermissions()
	if err != nil {
		// The underlying error can carry private DB paths; keep those
		// server-side and hand the caller a generic typed failure.
		slog.Error("permissions: snapshot failed", "error", err)
		writeError(w, http.StatusInternalServerError, "server", "permission state unavailable")
		return
	}
	if target := strings.TrimSpace(r.URL.Query().Get("target")); target != "" {
		writeEffectivePermissions(w, r, state, target)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// writeEffectivePermissions resolves target and writes the effective
// permission view for it. Unknown selectors get a concise typed
// `not_found`; ambiguous ones a typed `ambiguous` with candidates, the
// same envelope /v1/lookup and /v1/messages already use.
func writeEffectivePermissions(w http.ResponseWriter, r *http.Request, state permissionsState, target string) {
	if target == targetSentinelDefault {
		defs := append([]string{}, state.Defaults...)
		sort.Strings(defs)
		writeJSON(w, http.StatusOK, permissionsEffectiveResp{
			Resolved:     true,
			Target:       targetSentinelDefault,
			Effective:    defs,
			Source:       "defaults",
			OwnerImplied: []string{},
		})
		return
	}
	// `.` / `-` mean "the conversation invoking this command". The CLI used
	// to expand them from its own process before resolving; now that the
	// selector travels to the daemon, they must be resolved from the
	// AUTHENTICATED PEER instead — letting agentwire.ResolveSelector see them
	// here would inspect the daemon's own process identity and answer for
	// the wrong conversation (or nothing at all).
	selector := target
	if selector == "." || selector == "-" {
		callerConv, isHuman, ok := authedCaller(w, r)
		if !ok {
			return // authedCaller already wrote the refusal
		}
		if isHuman || callerConv == "" {
			writeError(w, http.StatusNotFound, "not_found",
				fmt.Sprintf("%q means the calling conversation; this invocation has none — pass a conv selector, or %q for the defaults list",
					target, targetSentinelDefault))
			return
		}
		selector = callerConv
	}
	res, matches, err := agentwire.ResolveSelector(selector)
	if errors.Is(err, agentwire.ErrAmbiguous) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":      fmt.Sprintf("selector %q matches multiple conversations", target),
			"code":       "ambiguous",
			"candidates": peerEntriesFromResolved(matches),
		})
		return
	}
	if err != nil {
		// err may wrap an internal DB/filesystem error; log it with context
		// and answer with the domain fact the caller is entitled to.
		slog.Warn("permissions: selector did not resolve", "target", target, "error", err)
		writeError(w, http.StatusNotFound, "not_found",
			fmt.Sprintf("no conversation or agent matches %q", target))
		return
	}
	resp := permissionsEffectiveResp{
		Resolved:  true,
		Target:    target,
		TargetKey: res.ConvID,
		AgentID:   res.AgentID,
	}
	if res.Row != nil {
		resp.Title = agentwire.DisplayTitle(res.Row)
	}
	owner := ownerImpliedSlugsFor(res.ConvID)
	effective, ownerAdded, provenance, source := effectivePermsFor(state, res.ConvID, owner)
	resp.Sources = permissionSourcesFor(state, res.ConvID, owner)
	if retired, _ := agentIsRetired(&resolvedTarget{Key: res.ConvID}); retired {
		// Nothing counts for it now; its denies stand when it is reinstated.
		for _, slug := range standingDenies(res.ConvID) {
			resp.Sources[slug] = []permissionSource{{Source: string(permSourceOverride), Effect: db.PermEffectDeny}}
		}
	}
	sort.Strings(effective)
	sort.Strings(ownerAdded)
	resp.Effective = effective
	resp.OwnerImplied = ownerAdded
	resp.Provenance = provenance
	resp.Source = source
	if resp.Effective == nil {
		resp.Effective = []string{}
	}
	if resp.OwnerImplied == nil {
		resp.OwnerImplied = []string{}
	}
	if resp.Provenance == nil {
		resp.Provenance = map[string]string{}
	}
	resp.OwnedGroups = ownedGroupNamesFor(res.ConvID)
	writeJSON(w, http.StatusOK, resp)
}

// ownerImpliedSlugsFor returns the owner-conferred tier for convID —
// non-empty only when the conv owns at least one group. Ownership is a
// derived grant (PermSlug.OwnerImplied), so an owner effectively holds these
// without an explicit assignment, CONFINED by each owned group's own
// owner-scope map (TCL-1071). A DB error degrades to "not an owner": owner
// perms go un-annotated rather than failing the whole listing.
func ownerImpliedSlugsFor(convID string) ownerImpliedTier {
	return ownerImpliedTierFor(convID)
}

// ownedGroupNamesFor returns the names of the ACTIVE groups convID owns,
// sorted. It is what lets a client say WHERE an owner-conferred slug
// applies ("via ownership of: dev, qa") instead of the bare "via
// ownership", which reads as fleet-wide authority the gate never grants.
// An archived group is skipped: its endpoints reject mutation, so naming
// it would promise reach the owner does not have.
func ownedGroupNamesFor(convID string) []string {
	owned, err := db.ListGroupsOwnedBy(convID)
	if err != nil {
		slog.Warn("permissions: owned-group lookup failed", "conv", convID, "error", err)
		return nil
	}
	var names []string
	for _, id := range owned {
		g, err := db.GetAgentGroupByID(id)
		if err != nil || g == nil || g.IsArchived() {
			continue
		}
		names = append(names, g.Name)
	}
	sort.Strings(names)
	return names
}

// effectivePermsFor answers "what would the gate decide for this agent",
// slug by slug, by asking the gate's own resolver
// (resolvePermissionVerdict) about every candidate slug and applying the
// owner-derived grant exactly where requirePermissionEx applies it: at the
// permUndecided gap, never over an explicit deny.
//
// It deliberately does NOT re-derive the precedence from `state`. The
// listing used to union (defaults ∪ per-conv grants ∪ owner-implied) and
// subtract denies, which silently omitted the resolver's other two
// sources — group-granted slugs and active sudo elevations — so an agent
// could hold human.notify through its group while `permissions ls`
// reported it absent. Routing both readers through one resolver means a
// source added there cannot drift out of the listing.
//
// `state` now contributes only the defaults list (the resolver takes the
// default as a parameter, as the request path does) and the candidate
// enumeration; ownerImplied is empty for a non-owner.
//
// ownerAdded reports the subset held SOLELY via an owner-derived grant, so the
// caller can annotate those rows "(via ownership)". provenance maps every
// effective slug to the source that granted it ("sudo", "override",
// "group", "default", "owner").
//
// The returned label names the matched sources ("defaults",
// "defaults+grants:<conv>", "+group", "+sudo", "+owner", with " −denies"
// appended when any deny override applies).
func effectivePermsFor(state permissionsState, convID string, ownerImplied ownerImpliedTier) (effective, ownerAdded []string, provenance map[string]string, source string) {
	defaults := map[string]bool{}
	for _, s := range state.Defaults {
		defaults[s] = true
	}
	provenance = map[string]string{}
	matched := map[permSource]bool{}
	anyDeny := false
	// One read of the agent's standing sources, then the SAME precedence
	// the gate applies, per candidate slug. Loading once is what keeps the
	// dashboard roster (this runs per agent, per snapshot poll) from
	// issuing a query per slug per agent.
	src := loadPermSources(convID)
	for _, slug := range candidatePermissionSlugs(state, convID, ownerImplied, src) {
		v := resolveEffectivePermissionVerdictFrom(src, slug,
			defaults[slug], defaults[permissionUmbrellaFor(slug)])
		// A link's member visibility (federation_link_visibility.go) is
		// structural, like ownership: it adds to a grant and yields to a deny.
		var links []*db.FederationGroupLink
		if slug == PermAgentsStatusRead {
			links = linkDerivedStatusReads(convID)
		}
		switch v.Resolution {
		case permAllow:
			effective = append(effective, slug)
			for _, tier := range v.tiers() {
				matched[tier.Source] = tier.Resolution == permAllow || matched[tier.Source]
			}
			// A sudo grant adds to what the agent holds without it, so both show.
			standing, held := v.standing(), ""
			entry, owns := ownerImplied[slug]
			owns = owns && entry.confers()
			switch {
			case standing.Resolution == permDeny:
				anyDeny = true
			case standing.Resolution == permAllow:
				// A grant that adds has what it adds to below it.
				narrowed := true
				var parts []string
				for _, tier := range standing.tiers() {
					parts = append(parts, permissionProvenance(tier.Source, tier.ScopeJSON))
					narrowed = narrowed && permissionVerdictIsNarrowed(tier)
				}
				held = strings.Join(parts, " OR ")
				// A scoped higher-tier grant and owner-derived group scopes are
				// additive at the action gate. Preserve both in the effective view;
				// otherwise an owner with explicit B + owned A would be shown only B.
				if owns && narrowed {
					held += " OR " + ownerProvenance(slug, entry)
					matched[permSourceOwner] = true
				}
			case owns:
				held = ownerProvenance(slug, entry)
				matched[permSourceOwner] = true
			case memberImpliedForAgent(convID, slug):
				held = "member:group"
				matched[permSourceMember] = true
			}
			if len(links) > 0 && standing.Resolution != permDeny {
				if held != "" {
					held += " OR "
				}
				held += linkProvenance(links)
				matched[permSourceLink] = true
			}
			provenance[slug] = sudoProvenance(held, v)
		case core.PermUndecided:
			// The owner-derived grant fills exactly this gap — see
			// requirePermissionEx, where it is consulted only for
			// permUndecided so an explicit deny stays authoritative.
			// entry.confers() rather than mere presence: a DEGRADED entry
			// (a group whose narrowing could not be read) authorizes nothing
			// at the gate, so reporting the slug as effective here would be
			// exactly the listing-vs-gate drift the shared resolver exists to
			// prevent.
			if entry, ok := ownerImplied[slug]; ok && entry.confers() {
				effective = append(effective, slug)
				ownerAdded = append(ownerAdded, slug)
				// Carry the SCOPE, not just "owner": a reader told only
				// that ownership confers the slug will assume it reaches
				// the whole fleet, when the gate confines most of these
				// to owned groups or their members — and, since TCL-1071,
				// possibly to a narrowed slice of one owned group.
				provenance[slug] = ownerProvenance(slug, entry)
				matched[permSourceOwner] = true
			} else if memberImpliedForAgent(convID, slug) {
				effective = append(effective, slug)
				provenance[slug] = "member:group"
				matched[permSourceMember] = true
			}
		case permDeny:
			anyDeny = true
		}
		if v.Resolution == core.PermUndecided {
			if len(links) > 0 {
				if _, held := provenance[slug]; held {
					provenance[slug] += " OR " + linkProvenance(links)
				} else {
					effective = append(effective, slug)
					provenance[slug] = linkProvenance(links)
				}
				matched[permSourceLink] = true
			}
		}
	}
	source = "defaults"
	if matched[permSourceOverride] {
		source += "+grants:" + convID
	}
	if matched[permSourceGroup] {
		source += "+group"
	}
	if matched[permSourceSudo] {
		source += "+sudo"
	}
	if matched[permSourceOwner] {
		source += "+owner"
	}
	if matched[permSourceMember] {
		source += "+member"
	}
	if matched[permSourceLink] {
		source += "+link"
	}
	if anyDeny {
		source += " −denies"
	}
	return effective, ownerAdded, provenance, source
}

func permissionVerdictIsNarrowed(v permVerdict) bool {
	if len(v.ScopeJSON) == 0 {
		return false
	}
	for _, scope := range v.ScopeJSON {
		if strings.TrimSpace(scope) == "" {
			return false
		}
	}
	return true
}

func memberImpliedForAgent(convID, slug string) bool {
	if !IsMemberImpliedSlug(slug) {
		return false
	}
	groups, err := db.ListGroupsForConv(convID)
	if err != nil {
		return false
	}
	for _, g := range groups {
		if !g.IsArchived() {
			return true
		}
	}
	return false
}

// ownerProvenance renders the provenance value for a slug held via the
// owner bypass: "owner:<scope>", so a client can phrase the reach
// ("of: dev, qa" vs "members only" vs unscoped) without its own copy of
// the registry. A slug with no registered scope degrades to plain
// "owner", which older clients already render as "(via ownership)".
//
// A per-group NARROWING (TCL-1071) is appended in the same bracketed form
// grant scopes use — "owner:group [spawn_profile=p1]" — so the listing states
// the reach the gate will actually allow instead of the unrestricted bypass
// the bare source name implies. Unrestricted ownership renders exactly as
// before, so no existing client output changes.
func ownerProvenance(_ string, entry ownerTierEntry) string {
	return string(permSourceOwner) + ownerScopeDisplay(entry)
}

// candidatePermissionSlugs enumerates every slug worth asking the
// resolver about for this agent: the known registry, plus any slug some
// source mentions. The extra sources matter because the daemon stores
// forward-compat slugs a given build's registry may not know yet, and a
// slug that is genuinely in force must be listed even then.
func candidatePermissionSlugs(state permissionsState, convID string, ownerImplied ownerImpliedTier, src permSources) []string {
	seen := map[string]bool{}
	var out []string
	add := func(slugs ...string) {
		for _, s := range slugs {
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	for _, s := range permissionRegistry {
		add(s.Slug)
	}
	add(state.Defaults...)
	add(state.Grants[convID]...)
	for slug := range state.Overrides[convID] {
		add(slug)
	}
	add(ownerImplied.slugs()...)
	// The agent's own sources, already read — these are what carry a slug
	// this build's registry may not know.
	for slug := range src.group {
		add(slug)
	}
	for slug := range src.groupAdds {
		add(slug)
	}
	for slug := range src.sudo {
		add(slug)
	}
	for slug := range src.override {
		add(slug)
	}
	sort.Strings(out)
	return out
}

// handlePermissionsSlugs returns the registry of known slugs +
// descriptions. Open to anyone — same shape as the agent-coord skill's
// docs, just queryable.
func handlePermissionsSlugs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	out := visiblePermissionRegistry(proxyVisibilityForRequest(r))
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	writeJSON(w, http.StatusOK, out)
}

type permissionsMutateReq struct {
	Target string          `json:"target"`
	Slug   string          `json:"slug"`
	Scope  json.RawMessage `json:"scope,omitempty"`
	// Rule is a db.GrantRule for a grant with a scope: "adds" to what the
	// agent's groups and the defaults give, or "instead" of it. Without one, a
	// grant with a scope that is there keeps its rule, and a new one holds back.
	Rule string `json:"rule,omitempty"`
}

type permissionsMutateResp struct {
	Target    string          `json:"target"`
	TargetKey string          `json:"target_key,omitempty"` // resolved conv-id when target != "default"
	AgentID   string          `json:"agent_id,omitempty"`   // stable agent_id behind TargetKey, for leading the "who" (JOH-325)
	Title     string          `json:"title,omitempty"`      // display title of the resolved conv, when known
	Slug      string          `json:"slug"`
	Effect    string          `json:"effect,omitempty"` // post-mutation override effect: "grant", "deny", or "default" (cleared)
	Scope     PermissionScope `json:"scope,omitempty"`
	Rule      db.GrantRule    `json:"rule,omitempty"` // the stored rule, for a grant with a scope
	Effective []string        `json:"effective"`      // post-mutation GRANTED slug list for that target
	// Notes say what a grant with a scope does beside the agent's other sources.
	Notes []string `json:"notes,omitempty"`
	// Warnings call out what the grant reaches that its slug may not say,
	// such as a peer-scoped grant that ends sessions on a peer.
	Warnings []string `json:"warnings,omitempty"`
}

func decodeMutateReq(w http.ResponseWriter, r *http.Request) (*permissionsMutateReq, bool) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method", "POST only")
		return nil, false
	}
	var body permissionsMutateReq
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
		return nil, false
	}
	body.Target = strings.TrimSpace(body.Target)
	body.Slug = strings.TrimSpace(body.Slug)
	if body.Target == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			fmt.Sprintf("target is required (use %q for the default-permissions list, or a conv selector)", targetSentinelDefault))
		return nil, false
	}
	if body.Slug == "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "slug is required")
		return nil, false
	}
	return &body, true
}

// granterLabel describes who is granting / revoking. For humans we
// record "<human>"; for agents we use their conv-id. Logged into
// agent_permissions.granted_by for audit.
func granterLabel(granterConvID string) string {
	if granterConvID == "" {
		return "<human>"
	}
	return granterConvID
}

// requesterLabel is granterLabel for what the operator of a linked machine (peer, "" for none) may
// have asked for.
func requesterLabel(granterConvID, peer string) string {
	if granterConvID == "" && peer != "" {
		return "peer:" + peer
	}
	return granterLabel(granterConvID)
}

// auditedCaller composes the granted_by audit string for a permission-
// gated mutate, annotating sudo-elevated calls so forensic queries
// can tell normal ops apart from elevated ones.
//
// Returns:
//   - "" when callerConvID is empty (human path; sites that label
//     humans differently — e.g. granterLabel — keep doing so).
//   - "<conv>:via-sudo:grant-id=<n>" when the call only passed because
//     of an active sudo grant for perm. The grant-id ties the audit
//     string to a specific row in agent_sudo_grants, so a
//     post-incident query like "what did agent X do during grant
//     42's window?" is a single LIKE.
//   - "<conv>" otherwise — the agent had a non-sudo source for the
//     permission (a per-conv grant override or the default-permissions
//     list). Annotating those with via-sudo would be misleading.
//
// Only used at the audit-write layer, not in the hot read path —
// re-checking config + DB here is fine.
func auditedCaller(callerConvID, perm string) string {
	return auditedCallerWithSudoGrant(callerConvID, perm, 0)
}

func auditedCallerWithSudoGrant(callerConvID, perm string, decisionGrantID int64) string {
	if callerConvID == "" {
		return ""
	}
	if decisionGrantID > 0 {
		return fmt.Sprintf("%s:via-sudo:grant-id=%d", callerConvID, decisionGrantID)
	}
	cfg, _ := config.LoadShared()
	src := loadPermSources(callerConvID)
	// First resolve without the sudo tier. If standing authority (including a
	// group grant or the groups.admin umbrella) suffices, sudo was not
	// load-bearing and must not be stamped onto the operation.
	withoutSudo := src
	withoutSudo.sudo = nil
	standing := resolveEffectivePermissionVerdictFrom(withoutSudo, perm,
		cfg.HasDefaultPermission(perm), cfg.HasDefaultPermission(permissionUmbrellaFor(perm)))
	if contextFreeResolution(standing) == permAllow {
		return callerConvID
	}
	// Re-resolve with sudo. The winning effective verdict may be either the
	// exact operation slug or groups.admin; carrying SudoGrantID from that
	// verdict preserves the umbrella elevation's forensic provenance.
	effective := resolveEffectivePermissionVerdictFrom(src, perm,
		cfg.HasDefaultPermission(perm), cfg.HasDefaultPermission(permissionUmbrellaFor(perm)))
	eval := evalPermissionScope(effective, callerConvID, ActionContext{})
	if contextFreeResolution(effective) != permAllow || eval.SudoGrantID == 0 {
		return callerConvID
	}
	return fmt.Sprintf("%s:via-sudo:grant-id=%d", callerConvID, eval.SudoGrantID)
}

// handlePermissionsGrant adds slug to either the DefaultPermissions list
// (target=="default", in config.json) or to agent_permissions(conv_id,
// slug) in SQLite. Idempotent.
//
// Refuses unknown slugs with a 400 listing the registered ones. The registry
// is the sole vocabulary shared by grants, dashboard controls, sudo, imports,
// and authorization gates.
func handlePermissionsGrant(w http.ResponseWriter, r *http.Request) {
	granter, ok := requirePermission(w, r, PermPermissionsGrant)
	if !ok {
		return
	}
	body, ok := decodeMutateReq(w, r)
	if !ok {
		return
	}
	if !IsKnownPermSlug(body.Slug) {
		writeError(w, http.StatusBadRequest, "unknown_slug",
			fmt.Sprintf("unknown permission slug %q. Known slugs: %s.",
				body.Slug, strings.Join(knownSlugs(), ", ")))
		return
	}
	scope, _, err := parsePermissionScope(body.Scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	if err := validatePermissionScopeForSlug(body.Slug, scope); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	scopeJSON, err := normalizePeerScopeForSlug(body.Slug, scope)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	rule, err := parseGrantRule(body.Rule)
	if err != nil || rule != db.GrantRuleUnset && scopeJSON == "" {
		msg := "a rule needs a scope: without one the grant covers everything"
		if err != nil {
			msg = err.Error()
		}
		writeError(w, http.StatusBadRequest, "invalid_rule", msg)
		return
	}
	target, err := resolveTarget(body.Target)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if approvedOtherTarget(w, r, target) {
		return
	}
	if refusal := refuseExternalStewardGrant(target.Key, body.Slug); refusal != "" {
		writeError(w, http.StatusConflict, externalStewardCeilingCode, refusal)
		return
	}
	if refusal := refuseExternalStewardSpawnGrant(target.Key, body.Slug, scope); refusal != "" {
		writeError(w, http.StatusConflict, externalStewardCeilingCode, refusal)
		return
	}
	// Attenuation-only delegation: an AGENT granter hands out only what it has, with a
	// scope no wider than its own for this slug, unless the operator approves this grant.
	// granter is "" for the human operator, who is unconstrained. Selector-bearing target_agent scopes additionally
	// require this resolved conferee to be the granter or one of its
	// descendants. This also covers the sentinel "default" target below:
	// adding a slug there confers it UNSCOPED to every agent, which a scoped
	// granter can never cover.
	if approvedOtherRow(w, r, target, body.Slug) {
		return
	}
	conferee := grantConferee{agentID: target.AgentID}
	var own db.PermissionOverride
	grant := db.PermissionOverride{Effect: db.PermEffectGrant, Scope: scopeJSON}
	var opens []conferredGrant
	if !target.Sentinel {
		stored, err := agentPermissionOverrides(target.Key)
		if err == nil {
			own = stored[body.Slug]
			grant.Rule = ruleAfter(own, scopeJSON, rule)
			opens, err = heldBackGrants(target.Key, body.Slug, &grant)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
	}
	if shown := shownRightsOf(r); shown.row != nil && len(opens) > 0 && shown.opens != sayGrants(opens) {
		refuseChanged(w)
		return
	}
	refusal := checkGrantAttenuation(granter, conferee, []conferredGrant{{Slug: body.Slug, Scope: scopeJSON}})
	if refusal == nil {
		refusal = checkHeldBack(granter, conferee, opens)
	}
	if !mayHandOut(w, r, granter, PermPermissionsGrant, refusal, sayHeldBack(sayGrant(body.Slug, scope, target), opens)) {
		return
	}
	if granter != "" && changedMeanwhile(w, target, body.Slug, own, &grant, opens) {
		return
	}
	if selfNumberShedRefused(w, granter, target, body.Slug, scope) {
		return
	}
	resp := permissionsMutateResp{Target: body.Target, Slug: body.Slug, Effect: db.PermEffectGrant, Scope: scope, Rule: grant.Rule}
	if len(scope[ScopeDimPeer]) != 0 && agentPeerViewDestructive(body.Slug) {
		resp.Warnings = append(resp.Warnings, agentPeerViewDestructiveWarning(body.Slug, strings.Join(scope[ScopeDimPeer], ", ")))
	}
	if target.Sentinel {
		if len(scope) != 0 {
			writeError(w, http.StatusBadRequest, "invalid_scope", "scoped grants are not supported on the default-permissions list")
			return
		}
		if err := addDefaultPermission(body.Slug); err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		state, _ := snapshotPermissions()
		resp.Effective = append(resp.Effective, state.Defaults...)
	} else {
		if err := db.SetAgentPermission(target.Key, body.Slug, grant, granterLabel(granter)); err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		resp.TargetKey = target.Key
		resp.AgentID = target.AgentID
		resp.Title = target.ConvTitle
		slugs, _ := db.ListAgentPermissionsForConv(target.Key)
		resp.Effective = slugs
		if own.Effect == db.PermEffectGrant && own.Rule.HoldsBack(own.Scope) && !grant.Rule.HoldsBack(grant.Scope) {
			resp.Notes = append(resp.Notes, "Until now its own grant held it to a scope, in place of what its groups and the defaults give.")
		}
		if says := grantLimitNote(target, body.Slug, grant); says != "" {
			resp.Notes = append(resp.Notes, says+limitHoldHint(target, scope))
		} else {
			resp.Notes = append(resp.Notes, grantRuleNotes(target.Key, body.Slug, grant)...)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handlePermissionsDeny writes a per-conv DENY override into
// agent_permissions(conv_id, slug, effect='deny'). A deny suppresses an
// otherwise default-granted slug for one specific agent — the
// subtractive half of the override model that the additive grant path
// alone could not express.
//
// Unlike grant, deny rejects the "default" sentinel target: there is
// nothing below the defaults list to deny. To remove a slug for every
// agent, revoke it from the defaults list instead.
//
// Gated on permissions.grant — writing a permission override (grant or
// deny) is the same management capability; permissions.revoke only
// covers clearing an override back to the inherited default. Humans
// (and the cookie-authed dashboard) bypass.
func handlePermissionsDeny(w http.ResponseWriter, r *http.Request) {
	granter, ok := requirePermission(w, r, PermPermissionsGrant)
	if !ok {
		return
	}
	body, ok := decodeMutateReq(w, r)
	if !ok {
		return
	}
	if scope, _, err := parsePermissionScope(body.Scope); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	} else if len(scope) != 0 {
		writeError(w, http.StatusBadRequest, "invalid_scope", "deny overrides cannot carry a scope")
		return
	}
	if !IsKnownPermSlug(body.Slug) {
		writeError(w, http.StatusBadRequest, "unknown_slug",
			fmt.Sprintf("unknown permission slug %q. Known slugs: %s.",
				body.Slug, strings.Join(knownSlugs(), ", ")))
		return
	}
	if body.Target == targetSentinelDefault {
		writeError(w, http.StatusBadRequest, "invalid_arg",
			"cannot deny on the \"default\" target — deny is a per-conv override. "+
				"To remove a slug for every agent, revoke it from the defaults list instead.")
		return
	}
	target, err := resolveTarget(body.Target)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if approvedOtherTarget(w, r, target) {
		return
	}
	replaced, err := ownRow(target, body.Slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	if err := db.SetAgentPermissionOverride(target.Key, body.Slug, db.PermEffectDeny, granterLabel(granter)); err != nil {
		writeError(w, http.StatusInternalServerError, "io", err.Error())
		return
	}
	endStoredStewardPermission(r, target.Key, body.Slug)
	slugs, _ := db.ListAgentPermissionsForConv(target.Key)
	writeJSON(w, http.StatusOK, permissionsMutateResp{
		Target:    body.Target,
		TargetKey: target.Key,
		AgentID:   target.AgentID,
		Title:     target.ConvTitle,
		Slug:      body.Slug,
		Effect:    db.PermEffectDeny,
		Effective: slugs,
		Notes:     denyNotes(replaced),
	})
}

// handlePermissionsRevoke removes slug from either DefaultPermissions
// (config.json) or agent_permissions for the resolved conv. For a
// per-conv target it clears whichever override (grant or deny) is
// present, returning the slug to its inherited default. Idempotent.
func handlePermissionsRevoke(w http.ResponseWriter, r *http.Request) {
	caller, ok := requirePermission(w, r, PermPermissionsRevoke)
	if !ok {
		return
	}
	body, ok := decodeMutateReq(w, r)
	if !ok {
		return
	}
	if scope, _, err := parsePermissionScope(body.Scope); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	} else if len(scope) != 0 {
		writeError(w, http.StatusBadRequest, "invalid_scope", "revoke does not accept a scope")
		return
	}
	target, err := resolveTarget(body.Target)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if approvedOtherTarget(w, r, target) {
		return
	}
	if approvedOtherRow(w, r, target, body.Slug) {
		return
	}
	// When the operator has just allowed this very call, it is their doing.
	if !hasHumanApprovalContinuation(r, PermPermissionsRevoke, caller) && selfScopeShedRefused(w, caller, target, body.Slug) {
		return
	}
	if !target.Sentinel && caller != "" {
		// What the agent will have when it is reinstated isn't known now.
		if retired, err := agentIsRetired(target); err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		} else if retired {
			writeError(w, http.StatusConflict, "retired", retiredKeepsDenies)
			return
		}
		own, err := ownRow(target, body.Slug)
		var opens []conferredGrant
		if err == nil {
			opens, err = heldBackGrants(target.Key, body.Slug, nil)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		if shown := shownRightsOf(r); shown.row != nil && len(opens) > 0 && shown.opens != sayGrants(opens) {
			refuseChanged(w)
			return
		}
		if !mayHandOut(w, r, caller, PermPermissionsRevoke, checkHeldBack(caller, grantConferee{agentID: target.AgentID}, opens),
			sayHeldBack(fmt.Sprintf("Takes away the own %s of %s from agent %s", map[bool]string{true: "deny", false: "grant"}[own.Effect == db.PermEffectDeny], body.Slug, sayAgent(target.AgentID, target.ConvTitle)), opens)) {
			return
		}
		if changedMeanwhile(w, target, body.Slug, own, nil, opens) {
			return
		}
	}
	resp := permissionsMutateResp{Target: body.Target, Slug: body.Slug, Effect: "default"}
	if target.Sentinel {
		if err := removeDefaultPermission(body.Slug); err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		state, _ := snapshotPermissions()
		resp.Effective = append(resp.Effective, state.Defaults...)
	} else {
		if _, err := db.RevokeAgentPermission(target.Key, body.Slug); err != nil {
			writeError(w, http.StatusInternalServerError, "io", err.Error())
			return
		}
		endStoredStewardPermission(r, target.Key, body.Slug)
		resp.TargetKey = target.Key
		resp.AgentID = target.AgentID
		resp.Title = target.ConvTitle
		slugs, _ := db.ListAgentPermissionsForConv(target.Key)
		resp.Effective = slugs
	}
	writeJSON(w, http.StatusOK, resp)
}

func knownSlugs() []string {
	out := make([]string, len(permissionRegistry))
	for i, p := range permissionRegistry {
		out[i] = p.Slug
	}
	sort.Strings(out)
	return out
}
