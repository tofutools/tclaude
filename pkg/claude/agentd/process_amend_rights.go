package agentd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/executor"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
	"github.com/tofutools/tclaude/pkg/claude/process/strictjson"
)

// The worker that a run spawns for a step gets what the run's owner may give. For a step that
// was amended it is what the one who amended it may give, or whatever the operator approved.

// processStepAuthor is who a step's worker is spawned for: whoever applied the newest amendment
// that decided on that worker, else the run's owner.
func processStepAuthor(runID, nodeID, owner string) (string, error) {
	applied, err := db.ListAppliedProcessRunAmendments(runID)
	if err != nil {
		return "", err
	}
	for _, a := range applied {
		var summary engine.AmendSummary
		if err := json.Unmarshal(a.SummaryJSON, &summary); err != nil {
			return "", fmt.Errorf("amendment %d of run %s cannot be read: %w", a.ID, runID, err)
		}
		if slices.Contains(summary.Workers, nodeID) {
			return a.DecidedBy, nil
		}
	}
	return owner, nil
}

// amendedWorkers says what the workers get that an amendment decides on when the operator
// applies it, and why caller ("" for the operator) may not have them spawned itself, nil when
// it may.
func amendedWorkers(caller, runID string, definition *engine.Definition, summary engine.AmendSummary) (says string, refusal, fail *spawnFailure) {
	scope, err := core.ProcessRunScopeOf(runID)
	if err != nil {
		return "", nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	if core.ProcessOwnerIsPeer(scope.Owner) {
		return "", nil, nil // no worker is ever spawned
	}
	var g *db.AgentGroup
	if scope.Kind == core.ProcessScopeGroup {
		if g, err = db.GetAgentGroupByID(scope.GroupID); err != nil {
			return "", nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
		}
	}
	steps := definition.SpawnProfiles()
	var lines []string
	for _, id := range summary.Workers {
		who := "A worker for the step " + strconv.Quote(id)
		name := steps[id]
		if g == nil {
			lines = append(lines, who+": the run has no group now to spawn it into")
			continue
		}
		if name == "" {
			name = g.DefaultProfile
		}
		who += " in the group " + g.Name + ", by the profile " + strconv.Quote(name)
		profile, err := db.ResolveSpawnProfile(name)
		if err != nil {
			return "", nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
		}
		if profile == nil {
			lines = append(lines, who+": there is no such profile now. With one of that name, it gets what that one gives")
			continue
		}
		identity, unusable := workerIdentity(g, profile, "")
		if unusable != nil {
			if unusable.Status >= http.StatusInternalServerError {
				return "", nil, unusable
			}
			lines = append(lines, who+": it cannot be used now ("+unusable.Msg+"). Once it can, the worker gets what it gives then")
			continue
		}
		lines = append(lines, sayBirth(who, identity.IsOwner, identity.Overrides))
		if refusal != nil || caller == "" {
			continue
		}
		if _, why := workerIdentity(g, profile, caller); why != nil {
			if why.Status >= http.StatusInternalServerError {
				return "", nil, why
			}
			refusal = &spawnFailure{Status: http.StatusForbidden, Kind: why.Kind, Msg: fmt.Sprintf("the step %s can have a worker spawned with the profile %s: %s",
				strconv.Quote(id), strconv.Quote(profile.Name), strings.Replace(why.Msg, "owner lacks", "you lack", 1))}
		}
	}
	return strings.Join(lines, "\n"), refusal, nil
}

// workerIdentity is what a worker with profile gets in g when it is spawned for owner ("" for
// the operator), or why it is not.
func workerIdentity(g *db.AgentGroup, profile *db.SpawnProfile, owner string) (core.LaunchIdentity, *spawnFailure) {
	if fail := managedProfileRefusal(g, profile, owner, true); fail != nil {
		return core.LaunchIdentity{}, fail
	}
	if _, _, fail := managedSpawnAuthority(g, profile, owner); fail != nil {
		return core.LaunchIdentity{}, fail
	}
	return resolveLaunchIdentity(launchIdentityRequest{group: g, harness: harnessOrDefault(profile.Harness), spawner: owner,
		tiers: defaultLaunchTiers(g, profile, profileSource(profile, agentwire.ProvCLIProfileSource))})
}

// mayAmendSpawns lets an amendment through that applies at once, when the workers of its steps
// get no more than caller may give, or the operator approves them (approved).
func mayAmendSpawns(w http.ResponseWriter, r *http.Request, caller, runID string, definition *engine.Definition, summary engine.AmendSummary) (approved, ok bool) {
	if caller == "" {
		return false, true
	}
	says, refusal, fail := amendedWorkers(caller, runID, definition, summary)
	if fail != nil {
		writeSpawnFailure(w, fail)
		return false, false
	}
	if refusal == nil {
		return false, true
	}
	refusal.Msg += "; the step can wait for a member instead, with the fallback {action: wait}"
	ok = askToHandOut(w, r, caller, PermPermissionsGrant, refusal,
		"Amending the run "+runID+". Its workers start as if you had written their steps\n"+says)
	return ok, ok
}

// sayProposedWorkers is what the operator gives by applying a proposed amendment, "" when it
// decides on no worker.
func sayProposedWorkers(a db.ProcessRunAmendment, summary engine.AmendSummary) string {
	if len(summary.Workers) == 0 {
		return ""
	}
	unread := func(err error) string {
		return "It decides on the workers of the steps " + strings.Join(summary.Workers, ", ") +
			", and what they get could not be read: " + err.Error()
	}
	run, err := executor.LoadRun(a.RunID)
	if err != nil {
		return unread(err)
	}
	var amended model.Template
	if err := strictjson.Decode(a.TemplateJSON, &amended); err != nil {
		return unread(err)
	}
	_, definition, _, err := executor.PlanAmendment(run, &amended)
	if err != nil {
		return unread(err)
	}
	says, _, fail := amendedWorkers("", a.RunID, definition, summary)
	if fail != nil {
		return unread(errors.New(fail.Msg))
	}
	if says == "" {
		return ""
	}
	return "Workers that its steps can have spawned:\n" + says
}
