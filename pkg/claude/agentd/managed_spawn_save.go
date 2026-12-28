package agentd

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
)

// A schedule, a trigger or a process that starts agents is checked when it is
// made, changed or switched on, by what each of its starts asks too. An agent
// is refused what could not start as things are, unless the operator says that
// it is saved all the same. The operator may save anything, and is told.

// unstartable is why something that starts agents could not as things are.
type unstartable struct{ kind, detail string }

func (u *unstartable) warning() string {
	return "it can't start agents as things are, and each run is refused until that changes: " + u.detail
}

// approvedWarning is the answer to an agent whose operator let it be saved.
func (u *unstartable) approvedWarning() string {
	return "the operator let this be saved, not run: " + u.warning() + " " + operatorOwnsIt
}

const operatorOwnsIt = "To have it run as it is, the operator has to own it."

// cronSpawnUnstartable is why the schedule job could start nothing now, owned
// by ownerConv ("" is the operator); nil when it could, and for one that starts
// no agents.
func cronSpawnUnstartable(job *db.AgentCronJob, ownerConv string) (*unstartable, *spawnFailure) {
	if job.ActionKind != db.CronActionSpawn {
		return nil, nil
	}
	g, err := db.GetAgentGroupByID(job.GroupID)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	if g == nil || g.IsArchived() {
		return &unstartable{"invalid_group", "its group is not there or is archived"}, nil
	}
	if ownerConv != "" {
		allowed, err := durableOwnerAllows("cron", ownerConv, PermGroupsMessagesSchedule,
			ActionContext{Group: g.Name, structuralGroup: g.Name})
		if err != nil {
			return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
		}
		if !allowed {
			return &unstartable{"permission_denied", fmt.Sprintf("owner lacks %s for group %s", PermGroupsMessagesSchedule, g.Name)}, nil
		}
	}
	return spawnUnstartable(g, job.SpawnProfile, job.SpawnRoleRefs, ownerConv)
}

func spawnUnstartable(g *db.AgentGroup, profile string, roles []string, ownerConv string) (*unstartable, *spawnFailure) {
	kind, detail := managedSpawnRefusal(g, profile, roles, ownerConv)
	switch kind {
	case "":
		return nil, nil
	case "io":
		return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: detail}
	}
	return &unstartable{kind, detail}, nil
}

type saveUnstartableKey struct{}

// savesUnstartable says whether this request may save what could not start: the
// operator's own, or one that the operator let through
// after being told that it can't start.
func savesUnstartable(r *http.Request) bool {
	p := peerFromContext(r.Context())
	if classify(p) != classAgent {
		return true
	}
	approved, _ := r.Context().Value(saveUnstartableKey{}).(bool)
	return approved
}

// asksToSaveUnstartable refuses an agent what could not start, or asks the
// operator whether it is done all the same. With a yes the request it gives
// back may; that one carries no approval of anything else. what names what the
// agent wants to do.
func asksToSaveUnstartable(w http.ResponseWriter, r *http.Request, u *unstartable, what string) (*http.Request, bool) {
	caller := peerFromContext(r.Context()).ConvID
	asking := r.Clone(r.Context())
	if !askOperatorFor(w, asking, caller, PermGroupsMembersSpawn, &spawnFailure{Status: http.StatusForbidden, Kind: u.kind, Msg: u.detail},
		what+"\nIt can't start agents as things are. If you approve, it goes through, but it still starts none: "+
			"each run is refused until the reason below is gone. "+operatorOwnsIt,
		"Why it can't start: ") {
		return nil, false
	}
	return r.WithContext(context.WithValue(r.Context(), saveUnstartableKey{}, true)), true
}

// unstartableSave is a change that found that its schedule could not start.
type unstartableSave struct {
	*unstartable
	what string
}

// withStartCheck runs a change of a schedule, and once more when that found
// that the schedule could not start and the operator lets it be saved. change
// has written nothing then, neither to w nor to the database. The operator is
// asked in between, as change holds the lock of all schedules.
func withStartCheck(w http.ResponseWriter, r *http.Request, change func(r *http.Request) *unstartableSave) {
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_arg", err.Error())
			return
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	found := change(r)
	if found == nil {
		return
	}
	again, ok := asksToSaveUnstartable(w, r, found.unstartable, found.what)
	if !ok {
		return
	}
	again.Body = io.NopCloser(bytes.NewReader(body))
	if change(again) != nil {
		writeError(w, http.StatusInternalServerError, "io", "the schedule was not saved")
	}
}

// checkCronStart is the check of a changed schedule: what the operator is told,
// or why an agent may not save it. ok is false when it answered with an error.
func checkCronStart(w http.ResponseWriter, r *http.Request, job *db.AgentCronJob, ownerConv string) (warnings []string, refused *unstartableSave, ok bool) {
	found, fail := cronSpawnUnstartable(job, ownerConv)
	switch {
	case fail != nil:
		writeSpawnFailure(w, fail)
		return nil, nil, false
	case found == nil:
		return nil, nil, true
	case savesUnstartable(r):
		if classify(peerFromContext(r.Context())) == classAgent {
			return []string{found.approvedWarning()}, nil, true
		}
		return []string{found.warning()}, nil, true
	}
	name := "The schedule " + strconv.Quote(job.Name)
	if job.ID != 0 {
		name += " (#" + strconv.FormatInt(job.ID, 10) + ")"
	}
	return nil, &unstartableSave{found, fmt.Sprintf("%s starts agents with the spawn profile %s in the group %s.",
		name, strconv.Quote(job.SpawnProfile), groupNameByID(job.GroupID))}, true
}

func groupNameByID(id int64) string {
	if g, _ := db.GetAgentGroupByID(id); g != nil {
		return g.Name
	}
	return "#" + strconv.FormatInt(id, 10)
}

// triggerStartWarnings says for each start of rule that it could not happen as
// things are. A trigger of no group starts agents in the group of its event,
// which isn't known before.
func triggerStartWarnings(rule *db.TriggerRule) []string {
	if rule.GroupID <= 0 {
		return nil
	}
	g, err := db.GetAgentGroupByID(rule.GroupID)
	if err != nil || g == nil {
		return nil
	}
	var warnings []string
	for _, action := range rule.Actions {
		if action.Type != db.TriggerActionSpawn || action.Spawn == nil {
			continue
		}
		ownerConv, err := triggerOwnerConv(rule)
		found := (*unstartable)(nil)
		if err != nil {
			found = &unstartable{"permission_denied", err.Error()}
		} else {
			found, _ = spawnUnstartable(g, action.Spawn.Profile, action.Spawn.RoleRefs, ownerConv)
		}
		if found != nil && !slices.Contains(warnings, found.warning()) {
			warnings = append(warnings, found.warning())
		}
	}
	return warnings
}

// processUnstartableError is a run that can't have a worker spawned that it needs.
type processUnstartableError struct{ *unstartable }

func (e *processUnstartableError) Error() string { return e.detail }

// processStartWarnings says which steps of a run that owner starts could have no
// worker spawned as things are. refused is one that names its spawn profile and
// that no member of the group could take now, which would wait for good.
func processStartWarnings(definition *engine.Definition, scope db.ProcessRunScope, owner string) (warnings []string, refused *unstartable, _ error) {
	if scope.Kind != processScopeGroup || processOwnerIsPeer(owner) {
		return nil, nil, nil
	}
	g, err := db.GetAgentGroupByID(scope.GroupID)
	if err != nil || g == nil {
		return nil, nil, err
	}
	ownerConv := ""
	if agentID, ok := strings.CutPrefix(owner, "agent:"); ok {
		if ownerConv, err = db.CurrentConvForAgent(agentID); err != nil {
			return nil, nil, err
		}
	}
	steps := definition.SpawningSteps()
	ids := make([]string, 0, len(steps))
	for id := range steps {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	members, found := processGroupCandidates(g.ID), map[string]*unstartable{}
	for _, id := range ids {
		_, named := steps[id].Fallback()
		profile := cmp.Or(named, g.DefaultProfile)
		if profile == "" {
			continue // the step waits, and says why
		}
		why, checked := found[profile]
		if !checked {
			var fail *spawnFailure
			if why, fail = spawnUnstartable(g, profile, nil, ownerConv); fail != nil {
				return nil, nil, fmt.Errorf("check the workers of step %s: %s", id, fail.Msg)
			}
			found[profile] = why
		}
		if why == nil {
			continue
		}
		says := fmt.Sprintf("the step %s can have no worker spawned as things are (spawn profile %s): %s",
			strconv.Quote(id), strconv.Quote(profile), why.detail)
		warnings = append(warnings, says)
		if refused == nil && named != "" && !processStepHasMember(members, steps[id]) {
			refused = &unstartable{why.kind, says}
		}
	}
	return warnings, refused, nil
}

// processStepHasMember says whether a member could take the step now.
func processStepHasMember(members []processPerformerCandidate, step *engine.AgentCommand) bool {
	if step.Assignee != "" && slices.ContainsFunc(members, func(m processPerformerCandidate) bool { return processCandidateMatches(m, step.Assignee) }) {
		return true
	}
	matching, _ := processMatchingMembers(members, step)
	return len(matching) > 0
}
