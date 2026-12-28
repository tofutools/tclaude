package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Shell completion helpers for `tclaude agent ...`. Read-only and
// fast: completions fire on every <tab> keystroke, so they bypass
// the daemon and read SQLite directly. The "must go through
// daemon" rule from PR #47 applies to mutations and identity-bearing
// operations; completions are neither.
//
// Each helper has the signature boa's SetAlternativesFunc expects:
// func(*cobra.Command, []string, string) []string. Boa wraps these
// into ShellCompDirectiveDefault internally, so file-completion may
// kick in for empty results — that's acceptable for our case
// (groups/agents always have completable values when they exist).

// completeGroupNames returns every known group name, prefix-filtered.
// Includes archived groups so completion works for verbs that operate
// on them (e.g. `groups unarchive`); the standard listing surface
// filters archived groups out separately.
func completeGroupNames(_ *cobra.Command, _ []string, toComplete string) []string {
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil
	}
	out := []string{}
	for _, g := range groups {
		if strings.HasPrefix(g.Name, toComplete) {
			out = append(out, g.Name)
		}
	}
	return out
}

// completeReachableGroupNames suggests the group names usable with
// `agent ls --group`. Like completeConvSelectors it reads the shared SQLite
// directly when it can — fast, and the human operator at a shell is entitled
// to every group — and falls back to the caller-scoped daemon peer list when
// SQLite is unreadable. A sandboxed agent is denied ~/.tclaude/data by design
// (TCL-611), so /v1/peers is its only view of which groups it can reach; the
// daemon fallback keeps completion working there instead of offering nothing.
// The daemon view is narrower than the local index (it omits empty groups),
// which is the right trade for a completion path.
func completeReachableGroupNames(_ *cobra.Command, _ []string, toComplete string) []string {
	groups, err := db.ListAgentGroups()
	if err != nil {
		return groupNamesFromDaemon(toComplete)
	}
	out := []string{}
	for _, g := range groups {
		if strings.HasPrefix(g.Name, toComplete) {
			out = append(out, g.Name)
		}
	}
	return out
}

// groupNamesFromDaemon derives the caller-reachable group names from the
// daemon peer list — the union of every visible peer's Groups — prefix
// filtered. Used only when this process cannot read the shared SQLite itself.
func groupNamesFromDaemon(toComplete string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, p := range fetchPeersFromDaemon() {
		for _, g := range p.Groups {
			if g == "" || seen[g] || !strings.HasPrefix(g, toComplete) {
				continue
			}
			seen[g] = true
			out = append(out, g)
		}
	}
	return out
}

// completeSpawnProfileNames returns every spawn-profile name (JOH-210),
// prefix-filtered — for the profile-name argument of
// `groups set-default-profile`.
func completeSpawnProfileNames(_ *cobra.Command, _ []string, toComplete string) []string {
	profiles, err := db.ListSpawnProfiles()
	if err != nil {
		return nil
	}
	out := []string{}
	for _, p := range profiles {
		if strings.HasPrefix(p.Name, toComplete) {
			out = append(out, p.Name)
		}
		for _, alias := range p.Aliases {
			if strings.HasPrefix(alias, toComplete) {
				out = append(out, alias)
			}
		}
	}
	return out
}

// completeTemplateNames returns every group-template name,
// prefix-filtered — for the template-name argument of
// `templates instantiate` (and a model for other template verbs).
func completeTemplateNames(_ *cobra.Command, _ []string, toComplete string) []string {
	templates, err := db.ListGroupTemplates()
	if err != nil {
		return nil
	}
	out := []string{}
	for _, t := range templates {
		if strings.HasPrefix(t.Name, toComplete) {
			out = append(out, t.Name)
		}
	}
	return out
}

// completeRoleNames returns every role-library name, prefix-filtered —
// for the role-name argument of `roles show / edit / rm`.
func completeRoleNames(_ *cobra.Command, _ []string, toComplete string) []string {
	roles, err := db.ListRoles()
	if err != nil {
		return nil
	}
	out := []string{}
	for _, rl := range roles {
		if strings.HasPrefix(rl.Name, toComplete) {
			out = append(out, rl.Name)
		}
	}
	return out
}

// completeArchivedGroupNames returns ONLY archived group names —
// useful for `groups unarchive` where active groups are no-ops and
// shouldn't be tab-suggested.
func completeArchivedGroupNames(_ *cobra.Command, _ []string, toComplete string) []string {
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil
	}
	out := []string{}
	for _, g := range groups {
		if !g.IsArchived() {
			continue
		}
		if strings.HasPrefix(g.Name, toComplete) {
			out = append(out, g.Name)
		}
	}
	return out
}

// completeConvSelectors returns the 8-char prefix of every known
// conv-id, decorated with `\t<title>` so shells with descriptions
// (zsh, fish) can show context. We don't suggest titles directly
// because they often contain spaces / shell-unfriendly chars; the
// resolver still accepts those at run time.
func completeConvSelectors(_ *cobra.Command, _ []string, toComplete string) []string {
	rows, err := db.ListAllConvIndex()
	if err != nil {
		// The shared SQLite is unreadable from here — the normal case for a
		// sandboxed agent, which is denied ~/.tclaude/data by design. Ask
		// the daemon instead of completing nothing (TCL-611). The daemon
		// view is caller-scoped (peers), so it is narrower than the local
		// index; that is the right trade for a completion path.
		return convSelectorsFromDaemon(toComplete)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, r := range rows {
		if len(r.ConvID) < 8 {
			continue
		}
		short := r.ConvID[:8]
		if seen[short] {
			continue
		}
		if !strings.HasPrefix(short, toComplete) {
			continue
		}
		seen[short] = true
		desc := r.CustomTitle
		if desc == "" {
			desc = r.Summary
		}
		if desc == "" {
			desc = r.FirstPrompt
		}
		desc = sanitizeDesc(desc)
		if desc != "" {
			out = append(out, short+"\t"+desc)
		} else {
			out = append(out, short)
		}
	}
	return out
}

// convSelectorsFromDaemon renders the daemon's peer list as conv-selector
// completions, in the same `<prefix>\t<title>` shape as the local path.
func convSelectorsFromDaemon(toComplete string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range fetchPeersFromDaemon() {
		if len(p.ConvID) < 8 {
			continue
		}
		short := p.ConvID[:8]
		if seen[short] || !strings.HasPrefix(short, toComplete) {
			continue
		}
		seen[short] = true
		if desc := sanitizeDesc(p.Title); desc != "" {
			out = append(out, short+"\t"+desc)
		} else {
			out = append(out, short)
		}
	}
	return out
}

// completeRoles returns the distinct non-empty role values across all
// group memberships, prefix-filtered. Used by `agent message --role`.
// The membership table is small (humans curate it), so the per-group
// scan is cheap enough for a completion path.
func completeRoles(_ *cobra.Command, _ []string, toComplete string) []string {
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil
	}
	// Match the case-insensitive delivery semantics — a lowercase
	// `--role po` must still complete a stored role `PO`.
	needle := strings.ToLower(strings.TrimSpace(toComplete))
	seen := map[string]bool{}
	out := []string{}
	for _, g := range groups {
		members, err := db.ListAgentGroupMembers(g.ID)
		if err != nil {
			continue
		}
		for _, m := range members {
			role := strings.TrimSpace(m.Role)
			key := strings.ToLower(role)
			if role == "" || seen[key] || !strings.HasPrefix(key, needle) {
				continue
			}
			seen[key] = true
			out = append(out, role)
		}
	}
	return out
}

// completeMessageTargets is `completeConvSelectors` plus the
// `group:<name>` multicast prefix. Used for `agent message <peer>`.
func completeMessageTargets(cmd *cobra.Command, args []string, toComplete string) []string {
	out := []string{}
	groups, _ := db.ListAgentGroups()
	if strings.HasPrefix(toComplete, "group:") {
		// User typed the multicast prefix already — only offer groups.
		groupPart := strings.TrimPrefix(toComplete, "group:")
		for _, g := range groups {
			if strings.HasPrefix(g.Name, groupPart) {
				out = append(out, "group:"+g.Name)
			}
		}
		return out
	}
	// Empty / partial: offer the prefix scaffolding plus conv-ids.
	if strings.HasPrefix("group:", toComplete) {
		for _, g := range groups {
			out = append(out, "group:"+g.Name)
		}
	}
	out = append(out, completeConvSelectors(cmd, args, toComplete)...)
	return out
}

// completePermissionSlugs returns the slug registry. Tries the
// daemon first (so future builds that add slugs surface immediately
// without a CLI rebuild), falls back to the in-process list.
func completePermissionSlugs(_ *cobra.Command, _ []string, toComplete string) []string {
	slugs := fetchSlugsFromDaemon()
	if len(slugs) == 0 {
		// Keep in sync with pkg/claude/agentd/permissions.go's registry.
		slugs = []slugEntry{
			{"self.rename", "Rename own conversation"},
			{"self.compact", "Compact own conversation"},
			{"self.interrupt", "Interrupt own active Codex turn"},
			{"self.clone", "Fork self into a sibling"},
			{"self.remote-control", "Toggle own Claude Code Remote Access"},
			{"self.task", "Set/clear own task-reference link"},
			{"self.about", "Change own picture, about text and status"},
			{"self.introspect", "Read own full setup (whoami --full)"},
			{"self.pr", "Present own PR to the operator dashboard"},
			{"self.tags", "Set own agent tags"},
			{"self.dir-repair", "Recreate own recorded startup directory"},
			{"self.process", "Start a process run bound to self"},
			{"self.page", "Show the operator a live page of own port or files"},
			{"self.taskboard", "Deprecated alias of taskboard.own"},
			{"groups.pages.read", "Read a live page another member of its group showed"},
			{"groups.pages.patch", "Live-patch a page another member of its group showed"},
			{"groups.pages.manage", "Eval in or close a page another member of its group showed"},
			{"groups.resources.read", "Read the drawing boards of a group, as its member"},
			{"groups.resources.write", "Change the drawing boards of a group, as its member"},
			{"groups.resources.lock", "Lock and unlock a group's resources, and change them while locked"},
			{"chat.read", "Read a group's open chat channels"},
			{"chat.post", "Post in a group's open chat channels"},
			{"chat.channels.create", "Make a chat channel in a group"},
			{"chat.channels.create_ungrouped", "Make a chat channel in no group"},
			{"chat.mention.all", "Name everybody in a chat channel with @channel"},
			{"chat.channels.manage", "Rename, describe and archive a group's chat channels"},
			{"taskboard.read", "Read a group's task board"},
			{"taskboard.write", "Change a group's task board"},
			{"taskboard.own", "Track own work on own group's task board"},
			{"taskboard.assign", "Assign a group's tasks to other agents and take them back"},
			{"taskboard.manage", "Manage a group's task board: its writer lock, columns and options"},
			{"taskboard.columns", "Manage a group's task board columns"},
			{"taskboard.options.read", "Read a group's task board options"},
			{"taskboard.options.write", "Change a group's task board options"},
			{"taskboard.options.own.read", "Read own group's task board options"},
			{"taskboard.options.own.write", "Change own group's task board options"},
			{"taskboard.transfer", "Move or clone tasks into a group's board from another group"},
			{"auto-permit.enter-worktree", "Let tclaude answer Claude Code's EnterWorktree prompt"},
			{"agent.reincarnate", "Reincarnate ANOTHER agent"},
			{"agent.compact", "Compact ANOTHER agent"},
			{"agent.interrupt", "Interrupt ANOTHER agent's active Codex turn"},
			{"agent.rename", "Rename ANOTHER agent"},
			{"agent.clone", "Clone ANOTHER agent"},
			{"agent.context-info", "Read ANOTHER agent's context-window state"},
			{"agent.debug-export", "Export ANOTHER agent's launch and sandbox configuration"},
			{"agent.task", "Set/clear ANOTHER agent's task-reference link"},
			{"agent.pr", "Present/handle ANOTHER agent's PR"},
			{"agent.tags", "Set ANOTHER agent's tags"},
			{"groups.admin", "Administer groups (umbrella permission)"},
			{"groups.create", "Create new groups"},
			{"groups.delete", "Delete groups"},
			{"groups.clone", "Clone a group and its selected configuration"},
			{"groups.rename", "Rename groups"},
			{"groups.settings.description", "Set group descriptions"},
			{"groups.settings.default-dir", "Set group default spawn directories"},
			{"groups.settings.default-context", "Set group startup context"},
			{"groups.context.read", "Read a group's startup context (groups show)"},
			{"groups.settings.read", "Read a group's settings (groups show)"},
			{"groups.settings.default-spawn-target", "Set the default spawn group"},
			{"groups.settings.default-profile", "Set group default spawn profiles"},
			{"groups.settings.max-members", "Set group member caps"},
			{"groups.settings.notifications", "Set group notification policy"},
			{"groups.settings.remote-control-policy", "Set group remote-control policy"},
			{"groups.settings.task-channel", "Set the channel for new agents' tasks"},
			{"groups.settings.member-permissions", "Set live group permission grants"},
			{"groups.settings.owner-scopes", "Set group owner-bypass scopes"},
			{"groups.members.spawn", "Spawn a new agent into a group"},
			{"groups.members.stop", "Stop a group's running members"},
			{"groups.members.resume", "Resume a group's offline members"},
			{"groups.members.retire", "Retire a group's other members (bulk)"},
			{"groups.members.debug-export", "Export a group member's launch and sandbox configuration"},
			{"groups.members.add", "Add members to a group"},
			{"groups.members.remove", "Remove members from a group"},
			{"groups.members.update", "Edit role/descr on group members"},
			{"groups.owners.manage", "Grant or revoke group ownership"},
			{"groups.archive", "Archive or unarchive groups"},
			{"groups.nest", "Set or clear a parent group"},
			{"groups.attachment", "Set or clear a group's external reference"},
			{"groups.link.add", "Create inter-group messaging links"},
			{"groups.link.remove", "Remove inter-group messaging links"},
			{"groups.export", "Export a group archive"},
			{"groups.import", "Import a group archive"},
			{"permissions.grant", "Grant agent permissions"},
			{"permissions.revoke", "Revoke agent permissions"},
			{"proxy.git.read", "Read from a Git remote through the daemon's credentials"},
			{"proxy.git.push", "Push to a Git remote through the daemon's credentials"},
			{"proxy.github.read", "Read GitHub PRs/issues through the daemon's gh credentials"},
			{"proxy.github.write", "Create/comment on GitHub PRs/issues as the operator"},
			{"proxy.github.merge", "Merge GitHub PRs as the operator (not implied by proxy.github.write)"},
			{"proxy.gitlab.read", "Read GitLab MRs/issues/pipelines through the daemon's GitLab token"},
			{"proxy.gitlab.write", "Create/comment on GitLab MRs/issues as the token's owner"},
			{"proxy.gitlab.merge", "Merge GitLab MRs as the token's owner (not implied by proxy.gitlab.write)"},
			{"proxy.linear.read", "Read Linear issues/comments through the daemon's Linear key"},
			{"proxy.linear.write", "Create/update/comment on and link Linear issues as the operator"},
			{"proxy.http", "Send requests through a named HTTP proxy"},
			{"proxy.awb.read", "Read AWB issues, comments and activity through the daemon's AWB account"},
			{"proxy.awb.write", "Create/update/claim/close/comment on/delete AWB issues as the operator"},
		}
	}
	out := []string{}
	for _, s := range slugs {
		if !strings.HasPrefix(s.Slug, toComplete) {
			continue
		}
		if s.Description != "" {
			out = append(out, s.Slug+"\t"+sanitizeDesc(s.Description))
		} else {
			out = append(out, s.Slug)
		}
	}
	return out
}

// completePermissionTargets returns "default" + every conv selector,
// matching the shape `permissions grant|revoke` accepts.
func completePermissionTargets(cmd *cobra.Command, args []string, toComplete string) []string {
	out := []string{}
	if strings.HasPrefix("default", toComplete) {
		out = append(out, "default\tmodify the global defaults list")
	}
	out = append(out, completeConvSelectors(cmd, args, toComplete)...)
	return out
}

// completeInboxMessageIDs returns the most-recent N message IDs in
// the caller's inbox, with sender + subject as the description. Used
// by `inbox read <id>` and `reply <id>`.
//
// The caller's conv-id is resolved the same way every CLI command resolves
// it: CC's per-pid session file first, then a bounded agentd peer-identity
// lookup, then $TCLAUDE_SESSION_ID as a compatibility fallback. Fails
// silently to no-completion if none is available — this is a completion
// path, not a control flow error.
func completeInboxMessageIDs(_ *cobra.Command, _ []string, toComplete string) []string {
	myID, err := agentwire.CurrentConvID()
	if err != nil || myID == "" {
		return nil
	}
	// Complete IDs from the whole agent inbox — across every generation — so
	// completion keeps working after a reincarnate / /clear (JOH-317), the
	// same actor-keyed view /v1/inbox serves. A conv with no actor row resolves
	// its agent to "" and is matched by conv alone.
	agentID, _ := db.AgentIDForConv(myID)
	msgs, err := db.ListInboxForActor(myID, agentID, 50)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, m := range msgs {
		idStr := strconv.FormatInt(m.ID, 10)
		if !strings.HasPrefix(idStr, toComplete) {
			continue
		}
		desc := "from " + agentwire.ShortAgentID("", m.FromConv)
		if m.Subject != "" {
			desc += " — " + m.Subject
		}
		desc = sanitizeDesc(desc)
		out = append(out, idStr+"\t"+desc)
	}
	return out
}

// completeAskHumanDurations offers a few common values for the
// --ask-human flag. The flag accepts any duration string, so this
// is just a convenience hint — boa won't validate against this list
// since we never call SetStrictAlts.
// CompleteAskHumanDurations is completeAskHumanDurations under an exported
// name, so sibling command packages (pkg/claude/proxy) offer the same
// --ask-human suggestions. Wrapper rather than rename: ~50 call sites here.
func CompleteAskHumanDurations(cmd *cobra.Command, args []string, toComplete string) []string {
	return completeAskHumanDurations(cmd, args, toComplete)
}

func completeAskHumanDurations(_ *cobra.Command, _ []string, toComplete string) []string {
	suggestions := []string{"15s", "30s", "60s", "2m", "5m"}
	out := []string{}
	for _, s := range suggestions {
		if strings.HasPrefix(s, toComplete) {
			out = append(out, s)
		}
	}
	return out
}

// slugEntry mirrors /v1/permissions/slugs's response shape.
type slugEntry struct {
	Slug        string `json:"slug"`
	Description string `json:"description"`
}

// fetchSlugsFromDaemon does a 250ms GET on /v1/permissions/slugs.
// Returns nil on any failure so callers fall back to a static list.
func fetchSlugsFromDaemon() []slugEntry {
	var out []slugEntry
	if !completionGet("/v1/permissions/slugs", &out) {
		return nil
	}
	return out
}

// peerCompletionEntry is the slice of /v1/peers completion needs.
type peerCompletionEntry struct {
	ConvID string   `json:"conv_id"`
	Title  string   `json:"title"`
	Groups []string `json:"groups"`
}

// fetchPeersFromDaemon does a 250ms GET on /v1/peers — the daemon-side
// source for conv selectors when this process cannot read the shared
// SQLite itself (a sandboxed agent is denied ~/.tclaude/data by design,
// TCL-611). Returns nil on any failure, keeping completion silent.
func fetchPeersFromDaemon() []peerCompletionEntry {
	var out []peerCompletionEntry
	if !completionGet("/v1/peers", &out) {
		return nil
	}
	return out
}

// completionGet is the shared short-timeout daemon GET used by completion
// helpers. It bypasses the normal daemon-required gate so completion stays
// silent when the daemon isn't running, and reports whether out was
// populated from a 200.
func completionGet(path string, out any) bool {
	sock := agentwire.SocketPath()
	if sock == "" {
		return false
	}
	client := &http.Client{
		Timeout: 250 * time.Millisecond,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		},
	}
	resp, err := client.Get("http://_" + path)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return json.NewDecoder(resp.Body).Decode(out) == nil
}

// sanitizeDesc keeps descriptions on a single line and bounds their
// length so long titles don't blow out the completion column.
func sanitizeDesc(s string) string {
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", "")
	if len(s) > 60 {
		s = s[:57] + "..."
	}
	return s
}
