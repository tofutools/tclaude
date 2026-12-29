package agentd

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// handleGroupClone clones an entire group: snapshots source members +
// owners, creates a new group, clones each member into the new group
// using the same spawn machinery as `agent clone`, then optionally
// copies owners (same conv-id, no clone) onto the new group.
//
// Permission slug: groups.clone (default human-only). Same dispatcher
// as the other groups.* verbs.
//
// Failure handling: best-effort per member. If the new group is created
// successfully but a member-clone fails partway, the new group is left
// in place with the members that succeeded so far + their per-member
// status surfaced in the response. The human can retry the failed ones
// with `agent clone --target <new-group>`. We deliberately do NOT
// auto-rollback — partial success is recoverable, full rollback would
// destroy the work that did land.
func handleGroupClone(w http.ResponseWriter, r *http.Request, src *db.AgentGroup) {
	caller, ok := requirePermission(w, r, PermGroupsClone)
	if !ok {
		return
	}
	if !requireGroupActive(w, src) {
		return
	}
	var body struct {
		NewName    string `json:"new_name,omitempty"`
		NoCopyConv bool   `json:"no_copy_conv,omitempty"`
		// NoCloneMembers skips the per-member clone loop entirely: the new
		// group is created with every source setting but no member agents.
		// The "clone the group config, not the workers" mode. Default false
		// = clone members (the original behaviour).
		NoCloneMembers bool `json:"no_clone_members,omitempty"`
		// CopyOwners is pointer-valued for compatibility: omitted preserves
		// the historical API/CLI default of copying owner rows, while the
		// dashboard can explicitly opt out when it clones settings only.
		CopyOwners *bool `json:"copy_owners,omitempty"`
		// Parent optionally chooses the clone's tree scope. Omitted preserves
		// the source parent; an explicit empty string makes the clone top-level.
		Parent *string `json:"parent,omitempty"`
		// Omitted fields inherit the source; explicit empty/zero values clear it.
		Descr           *string                           `json:"descr,omitempty"`
		DefaultCwd      *string                           `json:"default_cwd,omitempty"`
		DefaultContext  *string                           `json:"default_context,omitempty"`
		Environment     *[]sandboxpolicy.EnvironmentEntry `json:"environment,omitempty"`
		AttachmentURL   *string                           `json:"attachment_url,omitempty"`
		AttachmentLabel *string                           `json:"attachment_label,omitempty"`
		MaxMembers      *int                              `json:"max_members,omitempty"`
		RepositoryClone *groupRepositoryClone             `json:"repository_clone,omitempty"`
		// NoBoardOptions leaves the source board's setup (options, custom
		// columns) out; by default the clone has it.
		NoBoardOptions bool `json:"no_board_options,omitempty"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
	}
	newName := body.NewName
	if newName == "" {
		newName = nextGroupCloneName(src.Name)
	} else {
		if err := validateGroupName(newName); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
	}
	if existing, _ := db.GetAgentGroupByName(newName); existing != nil {
		writeError(w, http.StatusConflict, "exists",
			"a group named \""+newName+"\" already exists")
		return
	}
	copyOwners := true
	if body.CopyOwners != nil {
		copyOwners = *body.CopyOwners
	}

	// Snapshot source state. Read-only — partial reads here just mean
	// the response under-reports, never writes the wrong thing.
	srcMembers, err := db.ListAgentGroupMembers(src.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io",
			"snapshot members: "+err.Error())
		return
	}
	srcOwners, err := db.ListAgentGroupOwners(src.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io",
			"snapshot owners: "+err.Error())
		return
	}
	// Clone EVERY configurable setting onto the new group — default cwd,
	// startup context, default profile, max-members cap and the notify
	// switch — not just the description. A clone is meant to come up
	// configured identically to its source.
	//
	// normalizeGroupDescr again on the cloned-over descr: the source
	// value was stored before this fold existed, so re-applying it
	// keeps the one-line header invariant on the clone too.
	srcSettings := *src
	srcSettings.Descr = normalizeGroupDescr(src.Descr)
	if body.Descr != nil {
		srcSettings.Descr = normalizeGroupDescr(*body.Descr)
	}
	if body.DefaultCwd != nil {
		cwd, err := resolveGroupDefaultCwd(*body.DefaultCwd)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_cwd", err.Error())
			return
		}
		srcSettings.DefaultCwd = cwd
	}
	if body.DefaultContext != nil {
		context, err := normalizeGroupContext(*body.DefaultContext)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
		srcSettings.DefaultContext = context
	}
	if body.Environment != nil {
		environment, err := sandboxpolicy.NormalizeEnvironment(*body.Environment)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_environment", err.Error())
			return
		}
		srcSettings.Environment = environment
	}
	if body.AttachmentURL != nil || body.AttachmentLabel != nil {
		attachmentURL := srcSettings.AttachmentURL
		attachmentLabel := srcSettings.AttachmentLabel
		if body.AttachmentURL != nil {
			attachmentURL = *body.AttachmentURL
		}
		if body.AttachmentLabel != nil {
			attachmentLabel = *body.AttachmentLabel
		}
		attachmentURL, attachmentLabel, err = normalizeGroupAttachment(attachmentURL, attachmentLabel)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_attachment", err.Error())
			return
		}
		srcSettings.AttachmentURL = attachmentURL
		srcSettings.AttachmentLabel = attachmentLabel
	}
	if body.MaxMembers != nil {
		if *body.MaxMembers < 0 {
			writeError(w, http.StatusBadRequest, "invalid_arg", "max members must be non-negative")
			return
		}
		srcSettings.MaxMembers = *body.MaxMembers
		if !body.NoCloneMembers && *body.MaxMembers > 0 {
			liveMembers := 0
			for _, member := range srcMembers {
				if pickAliveSession(member.ConvID) != nil {
					liveMembers++
				}
			}
			if liveMembers > *body.MaxMembers {
				writeError(w, http.StatusBadRequest, "invalid_arg", "max members is smaller than the number of source agents to clone")
				return
			}
		}
	}
	if body.RepositoryClone != nil && caller != "" {
		writeError(w, http.StatusForbidden, "human_required", "repository cloning during group creation is available only to the dashboard human")
		return
	}
	repositoryPlan, err := prepareGroupRepositoryClone(body.RepositoryClone)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_repository", err.Error())
		return
	}
	if repositoryPlan != nil {
		if body.DefaultCwd != nil && srcSettings.DefaultCwd != "" && srcSettings.DefaultCwd != repositoryPlan.Destination {
			writeError(w, http.StatusBadRequest, "invalid_cwd", "default_cwd must match the repository clone destination")
			return
		}
		srcSettings.DefaultCwd = repositoryPlan.Destination
		if body.RepositoryClone.Attach {
			srcSettings.AttachmentURL = repositoryPlan.WebURL
			srcSettings.AttachmentLabel = repositoryPlan.Label
		}
	}
	if body.Parent != nil {
		parentName := strings.TrimSpace(*body.Parent)
		srcSettings.ParentGroupID = nil
		if parentName != "" {
			parent, parentErr := db.GetAgentGroupByName(parentName)
			if parentErr != nil {
				writeError(w, http.StatusInternalServerError, "io", "load clone parent: "+parentErr.Error())
				return
			}
			if parent == nil || parent.IsArchived() {
				writeError(w, http.StatusBadRequest, "invalid_arg", "clone parent group not found or inactive: "+parentName)
				return
			}
			parentID := parent.ID
			srcSettings.ParentGroupID = &parentID
		}
	}
	cloned, owning := srcMembers, srcOwners
	if body.NoCloneMembers {
		cloned = nil
	}
	if !copyOwners {
		owning = nil
	}
	judged, ok := mayCloneGroup(w, r, caller, newName, src, cloned, owning)
	if !ok {
		return
	}
	if err := cloneGroupRepository(repositoryPlan); err != nil {
		writeError(w, http.StatusBadGateway, "clone_failed", err.Error())
		return
	}
	newGroupID, err := db.CreateAgentGroupFrom(newName, srcSettings)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io",
			"create new group: "+err.Error())
		return
	}
	// Cross-harness spawn edges are group settings too. Preserve explicit
	// overrides exactly; inherited edges remain absent and continue to follow
	// the global matrix in the clone.
	spawnRules, err := db.ListSpawnHarnessRules(src.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "snapshot spawn harness policy: "+err.Error())
		return
	}
	if err := db.ReplaceSpawnHarnessRules(newGroupID, spawnRules); err != nil {
		writeError(w, http.StatusInternalServerError, "io", "copy spawn harness policy: "+err.Error())
		return
	}
	newGroup, err := db.GetAgentGroupByID(newGroupID)
	if err != nil || newGroup == nil {
		if err == nil {
			err = fmt.Errorf("new group %d disappeared", newGroupID)
		}
		writeError(w, http.StatusInternalServerError, "io", "load cloned group policy: "+err.Error())
		return
	}
	var routeHelperGroupIDs []int64
	if runtime.GOOS == "linux" {
		routeEnabled, routeErr := db.IsAgentGroupRouteEnabled(newGroupID, PermRoutesPublish, PermRoutesConsume)
		if routeErr != nil {
			writeError(w, http.StatusInternalServerError, "route_authority", "resolve cloned group route capability: "+routeErr.Error())
			return
		}
		if routeEnabled {
			routeHelperGroupIDs = []int64{newGroupID}
		}
	}

	granter := "system:groups.clone"
	if caller != "" {
		granter = "system:groups.clone:by=" + auditedCaller(caller, PermGroupsClone)
	}

	// Per-member clone results. Each row carries the source conv-id
	// (so the human can correlate) plus the new conv-id (when it
	// succeeded) or an error message (when it didn't).
	type memberResult struct {
		SrcConv string `json:"src_conv"`
		NewConv string `json:"new_conv,omitempty"`
		Title   string `json:"title,omitempty"`
		Label   string `json:"label,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	results := make([]memberResult, 0, len(srcMembers))
	var launchClaims []func()
	defer func() {
		for _, release := range launchClaims {
			release()
		}
	}()

	// "Without agents" mode skips the per-member clone loop — the new
	// group keeps the source settings but gets no member agents. results
	// stays an empty slice, surfacing as 0 members in the response.
	membersToClone := srcMembers
	if body.NoCloneMembers {
		membersToClone = nil
	}
	for _, m := range membersToClone {
		// Source member must be alive — cloneSpawnOnce reads the cwd
		// from a live tmux session. Surface a clear "skipped — offline"
		// status instead of failing the whole group clone.
		oldSess := pickAliveSession(m.ConvID)
		if oldSess == nil {
			results = append(results, memberResult{
				SrcConv: m.ConvID,
				Error:   "skipped: source has no live tmux session (cwd unknown)",
			})
			continue
		}
		relaunch, relaunchErr := durableRelaunchConfigForConv(m.ConvID)
		if relaunchErr != nil {
			results = append(results, memberResult{SrcConv: m.ConvID, Error: "relaunch profile: " + relaunchErr.Error()})
			continue
		}
		if fail := spawnHarnessPolicyFailure(newGroup, caller, relaunch.Harness); fail != nil {
			results = append(results, memberResult{SrcConv: m.ConvID, Error: fail.Msg})
			continue
		}
		cwd, change, cwdErr := liveStartFolder(m.ConvID, relaunch, oldSess.TmuxSession, startFolderAnswer{Person: startedByOperator(r, caller)}, startFolderNotCloned)
		if cwdErr != nil {
			results = append(results, memberResult{
				SrcConv: m.ConvID,
				Error:   "spawn: " + cwdErr.Error(),
			})
			continue
		}
		if change != nil {
			reason := startFolderFailure(change).Msg
			if change.Decide {
				reason += "; stop the agent and wake it to decide"
			}
			results = append(results, memberResult{SrcConv: m.ConvID, Error: reason})
			continue
		}
		// Each clone runs its source agent's durable model + effort; "" falls
		// back to the harness default.
		effort, model := relaunch.Effort, relaunch.Model
		// The clone's title is derived from the source member's title as
		// `<base>-c-<N>` — exactly the per-conv `agent clone` naming scheme.
		// Membership rows carry no name of their own. Computed BEFORE the spawn
		// so it can ride the launch argv when the clone is launch-enrolled.
		newTitle := uniqueCloneTitle(agentwire.FreshTitle(m.ConvID))
		spawned, spawnErr := cloneSpawnOnce(cloneSpawnParams{
			ManagedGroups: []*db.AgentGroup{newGroup},
			Arrival:       true,
			ArrivalGroup:  newName,
			// The clone runs with the new group's sandbox from its first
			// launch, the provenance persisted below.
			SandboxGroupID:      newGroupID,
			HandoffFrom:         caller,
			HandoffGroupID:      newGroupID,
			SourceConv:          m.ConvID,
			Cwd:                 cwd,
			NoCopyConv:          body.NoCopyConv,
			Effort:              effort,
			Model:               model,
			Title:               newTitle,
			RouteHelperGroupIDs: routeHelperGroupIDs,
		})
		if spawnErr != nil {
			results = append(results, memberResult{
				SrcConv: m.ConvID,
				Error:   "spawn: " + spawnErr.Msg,
			})
			continue
		}
		if !body.NoCopyConv {
			recordConvLosses(spawned.NewConv, core.StoredConvLosses(m.ConvID), nil)
		}
		// Each clone's launch claim is held until this handler returns, by
		// which time every member has been enrolled — see
		// cloneSpawnResult.ReleaseLaunchClaim. Released as a batch rather than
		// per iteration: a `defer` inside the loop would do the same thing
		// less obviously, and releasing early would reopen the window.
		launchClaims = append(launchClaims, spawned.ReleaseLaunchClaim)
		newConv, label := spawned.NewConv, spawned.Label
		if spawned.Warn != "" {
			slog.Warn("groups clone: spawn-warn", "src", m.ConvID, "new_conv", newConv, "warning", spawned.Warn)
		}
		// Add ONLY to the new group — the source group is left
		// untouched. Per-conv permissions are copied so the clone
		// inherits its source's slugs (mirrors runCloneOrchestration).
		newMember := &db.AgentGroupMember{
			GroupID: newGroupID,
			ConvID:  newConv,
			Role:    m.Role,
			Descr:   m.Descr,
		}
		if err := db.AddAgentGroupMember(newMember); err != nil {
			slog.Warn("groups clone: add new member failed",
				"group", newName, "conv", newConv, "error", err)
			results = append(results, memberResult{
				SrcConv: m.ConvID,
				NewConv: newConv,
				Title:   newTitle,
				Label:   label,
				Error:   "add to new group: " + err.Error(),
			})
			continue
		}
		if err := inheritEffectiveSandboxSnapshotForGroup(m.ConvID, newConv, newGroupID); err != nil {
			results = append(results, memberResult{SrcConv: m.ConvID, NewConv: newConv, Title: newTitle, Label: label, Error: "persist sandbox snapshot: " + err.Error()})
			continue
		}
		if err := inheritLaunchRecord(m.ConvID, newConv, newGroupID, 0); err != nil {
			results = append(results, memberResult{SrcConv: m.ConvID, NewConv: newConv, Title: newTitle, Label: label, Error: "persist launch record: " + err.Error()})
			continue
		}
		// Rename the clone to its computed title, materialising the
		// .jsonl — same post-init the per-conv clone path runs. A group clone
		// carries no follow-up, so it is never launch-enrolled (a name-only
		// launch writes no transcript); the branch is kept honest anyway so a
		// future follow-up-bearing group clone doesn't double its greeting.
		srcConv := m.ConvID
		if !spawned.LaunchEnrolled {
			goBackground(func() { runClonePostInit(newConv, newTitle, srcConv, caller) })
		}
		// Per-conv perms — grant AND deny overrides, best-effort, mirror
		// runCloneOrchestration.
		// Scopes ride along: a cloned member must not come out holding a
		// wider grant than the member it was cloned from.
		perms, err := judged[m.ConvID], error(nil)
		if judged == nil {
			perms, err = db.ListAgentPermissionOverrideRowsForConv(m.ConvID)
		}
		if err == nil {
			for _, perm := range perms {
				if err := db.SetAgentPermission(newConv, perm.Slug, perm.Override(), granter); err != nil {
					slog.Warn("groups clone: copy perm failed",
						"group", newName, "conv", newConv, "slug", perm.Slug, "effect", perm.Effect, "error", err)
				}
			}
		}
		results = append(results, memberResult{
			SrcConv: m.ConvID,
			NewConv: newConv,
			Title:   newTitle,
			Label:   label,
		})
	}

	// Owners stay as the same conv-id — they're separate from members.
	// Same conv-id, same granted_by audit semantics as a manual grant.
	ownersCopied := 0
	if copyOwners {
		for _, o := range srcOwners {
			if err := db.AddAgentGroupOwner(newGroupID, o.ConvID, granter); err != nil {
				slog.Warn("groups clone: add owner failed",
					"group", newName, "owner", o.ConvID, "error", err)
				continue
			}
			ownersCopied++
		}
	}

	// The board's setup: options and custom columns, never its tasks.
	var boardWarnings []string
	boardCopied := false
	// It is the source board's options: an agent copies it only when it
	// reads them.
	if !body.NoBoardOptions && theTaskboard.Access.CarriesSetup(r, src) {
		if g, err := db.GetAgentGroupByID(newGroupID); err == nil && g != nil {
			if boardWarnings, err = theTaskboard.Setup.Copy(src, g, "clone"); err != nil {
				slog.Warn("groups clone: copy board setup failed", "group", newName, "error", err)
				boardWarnings = append(boardWarnings, "board options not copied: "+err.Error())
			} else if tb, _ := db.GroupTaskboardSetup(newGroupID); tb != nil {
				boardCopied = true
			}
		}
	}

	out := map[string]any{
		"group":         newName,
		"src_group":     src.Name,
		"members":       results,
		"owners_copied": ownersCopied,
		"board_copied":  boardCopied,
	}
	if len(boardWarnings) > 0 {
		out["board_warnings"] = boardWarnings
	}
	writeJSON(w, http.StatusOK, out)
}

// nextGroupCloneName picks the smallest free `<base>-c-<N>` slot
// in the agent_groups namespace. base is srcName with any trailing
// `-c-<digits>` stripped, so a clone-of-a-clone bumps N rather than
// nesting (`team-c-2` clones to `team-c-3`, not `team-c-2-c-1`).
// Reuses the same regex as the per-conv clone-title logic for symmetry.
//
// Lookup error → fall back to `<base>-c-1`. The caller will hit the
// 409 collision check next, so a corrupt DB still fails loudly
// rather than silently picking a colliding name.
func nextGroupCloneName(srcName string) string {
	base := srcName
	if m := cloneSuffixRegex.FindStringSubmatch(base); m != nil {
		base = m[1]
	}
	prefix := base + "-c-"
	used := scanGroupCloneSuffixes(prefix)
	for n := 1; ; n++ {
		if !used[n] {
			return prefix + strconv.Itoa(n)
		}
	}
}

// scanGroupCloneSuffixes walks every group and returns the set of
// integers N where some name equals `<prefix><N>`. Used by
// nextGroupCloneName to pick the smallest free N. Sibling of
// scanCloneSuffixes but scoped to group names rather than conv
// titles.
func scanGroupCloneSuffixes(prefix string) map[int]bool {
	used := map[int]bool{}
	groups, err := db.ListAgentGroups()
	if err != nil {
		return used
	}
	for _, g := range groups {
		if !strings.HasPrefix(g.Name, prefix) {
			continue
		}
		suffix := strings.TrimPrefix(g.Name, prefix)
		n, err := strconv.Atoi(suffix)
		if err != nil {
			continue
		}
		used[n] = true
	}
	return used
}
