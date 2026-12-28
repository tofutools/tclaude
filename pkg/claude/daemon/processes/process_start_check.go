package processes

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
)

// What of a run could not start as things are.

// processStartWarnings says which steps of a run that owner starts could have no
// worker spawned as things are. refused is one that names its spawn profile and
// that no member of the group could take now, which would wait for good.
func processStartWarnings(definition *engine.Definition, scope db.ProcessRunScope, owner string) (warnings []string, refused *core.Unstartable, _ error) {
	if scope.Kind != core.ProcessScopeGroup || core.ProcessOwnerIsPeer(owner) {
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
	members, found := processGroupCandidates(g.ID), map[string]*core.Unstartable{}
	for _, id := range ids {
		_, named := steps[id].Fallback()
		profile := cmp.Or(named, g.DefaultProfile)
		if profile == "" {
			continue // the step waits, and says why
		}
		why, checked := found[profile]
		if !checked {
			var fail *core.SpawnFailure
			if why, fail = need.Workers.Unstartable(g, profile, ownerConv); fail != nil {
				return nil, nil, fmt.Errorf("check the workers of step %s: %s", id, fail.Msg)
			}
			found[profile] = why
		}
		if why == nil {
			continue
		}
		says := fmt.Sprintf("the step %s can have no worker spawned as things are (spawn profile %s): %s",
			strconv.Quote(id), strconv.Quote(profile), why.Detail)
		warnings = append(warnings, says)
		if refused == nil && named != "" && !processStepHasMember(members, steps[id]) {
			refused = &core.Unstartable{Kind: why.Kind, Detail: says}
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
