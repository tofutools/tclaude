package processes

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
	"github.com/tofutools/tclaude/pkg/claude/process/engine"
	"github.com/tofutools/tclaude/pkg/claude/process/model"
)

// POST /v1/process/resolve-preview — "who it will use now" (tcl-52p3cq).
//
// Given a template (saved or not) and a group, it answers for every agent
// work step — keyed by node id, and a compound task's plan, check and review
// stages by their stage ids — who would take it if the run started now: a member, a spawn of
// some profile, a wait, or a failure. It is a dry run of the group rules in
// resolveProcessPerformer and has no effects: no spawn is authorized and no
// rate budget is spent, so a previewed spawn can still be refused at run
// time. Each step is previewed on its own; two steps may name the same idle
// member.

type processResolvePreviewRequest struct {
	processTemplateEditView
	Group string `json:"group"`
}

type processResolvePreviewNode struct {
	AgentID      string `json:"agentId,omitempty"`
	Name         string `json:"name,omitempty"`
	Reason       string `json:"reason"`
	SpawnProfile string `json:"spawnProfile,omitempty"`
	Waits        bool   `json:"waits,omitempty"`
	Fails        bool   `json:"fails,omitempty"`
}

func handleProcessResolvePreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := need.Rights.Require(w, r, core.PermProcessTemplatesRead, processseam.About{}); !ok {
		return
	}
	visible, ok := processContextVisibility(w, r)
	if !ok {
		return
	}
	body := &processResolvePreviewRequest{}
	present, err := decodeProcessEditBody(w, r, body)
	if err != nil {
		core.WriteError(w, http.StatusBadRequest, "json", err.Error())
		return
	}
	body.layoutPresent = present
	if strings.TrimSpace(body.Group) == "" {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "group is required")
		return
	}
	group, err := db.GetAgentGroupByName(strings.TrimSpace(body.Group))
	if err != nil || group == nil || group.IsArchived() || (!visible.all && !visible.groups[group.ID]) {
		core.WriteError(w, http.StatusNotFound, "not_found", "no such group")
		return
	}
	if body.Template == nil && strings.TrimSpace(body.Source) == "" {
		core.WriteError(w, http.StatusBadRequest, "invalid_arg", "template or source is required")
		return
	}
	parsed, err := parseProcessEditView(&body.processTemplateEditView)
	if err != nil {
		writeProcessEditParseError(w, err)
		return
	}
	nodes := map[string]processResolvePreviewNode{}
	if parsed.Template != nil {
		members := processGroupCandidates(group.ID)
		ids := make([]string, 0, len(parsed.Template.Nodes))
		for id := range parsed.Template.Nodes {
			ids = append(ids, id)
		}
		// A step constrained by another (sameAs, differentFrom) is previewed
		// after the steps it names.
		constrained := func(id string) bool {
			p := parsed.Template.Nodes[id].Performer
			return p != nil && (p.SameAs != "" || len(p.DifferentFrom) > 0)
		}
		sort.SliceStable(ids, func(i, j int) bool {
			if ci, cj := constrained(ids[i]), constrained(ids[j]); ci != cj {
				return cj
			}
			return ids[i] < ids[j]
		})
		for _, id := range ids {
			node := parsed.Template.Nodes[id]
			if node.Type != model.NodeTypeTask {
				continue
			}
			preview := func(key string, performer *model.Performer) {
				if performer == nil || performer.Kind != model.PerformerAgent {
					return
				}
				if same := strings.TrimSpace(performer.SameAs); same != "" {
					if other, ok := nodes[same]; ok && other.AgentID != "" {
						other.Reason = fmt.Sprintf("the agent that performs %q", same)
						nodes[key] = other
						return
					}
				}
				eligible := members
				if len(performer.DifferentFrom) > 0 {
					eligible = slices.DeleteFunc(slices.Clone(members), func(c processPerformerCandidate) bool {
						return slices.ContainsFunc(performer.DifferentFrom, func(ref string) bool {
							return nodes[strings.TrimSpace(ref)].AgentID == c.AgentID
						})
					})
				}
				spec := engine.AgentCommandFor(*performer, parsed.Template.Fallback)
				spec.DifferentFrom = performer.DifferentFrom
				nodes[key] = previewProcessPerformer(group, eligible, spec)
			}
			preview(id, node.Performer)
			// A compound task's plan, check and review stages are agent steps
			// of their own, keyed as the run reports them.
			for _, stage := range model.ExpandNode(id, node) {
				if stage.Stage != model.StageDo {
					preview(stage.ChildID, stage.Performer)
				}
			}
		}
	}
	writeProcessJSON(w, http.StatusOK, map[string]any{"group": group.Name, "nodes": nodes})
}

// previewProcessPerformer is the effect-free mirror of the group branch of
// resolveProcessPerformer for a first attempt.
func previewProcessPerformer(group *db.AgentGroup, members []processPerformerCandidate, spec *engine.AgentCommand) processResolvePreviewNode {
	if spec.Assignee != "" {
		for i := range members {
			if processCandidateMatches(members[i], spec.Assignee) {
				return processResolvePreviewNode{AgentID: members[i].AgentID, Name: members[i].Name, Reason: "the named agent"}
			}
		}
	}
	matching, _ := processMatchingMembers(members, spec)
	if len(matching) > 0 {
		sortProcessCandidates(matching)
		reason := "a member with the step's role"
		switch {
		case spec.Anyone:
			reason = "anyone in the group"
		case spec.Lead:
			reason = "the group's lead"
		case spec.Role != "":
			reason = fmt.Sprintf("a member with role %q", spec.Role)
		}
		if matching[0].rank == 0 {
			reason += ", idle now"
		}
		return processResolvePreviewNode{AgentID: matching[0].AgentID, Name: matching[0].Name, Reason: reason}
	}
	nobody := processNoMemberReason(spec)
	if spec.Assignee != "" {
		nobody = fmt.Sprintf("assignee %q is not a member of the group", spec.Assignee)
	}
	switch action, profile := spec.Fallback(); action {
	case model.FallbackSpawn:
		if profile == "" {
			profile = group.DefaultProfile
		}
		if profile == "" {
			return processResolvePreviewNode{Waits: true,
				Reason: nobody + "; the fallback spawns the group's default spawn profile, and the group has none"}
		}
		return processResolvePreviewNode{SpawnProfile: profile, Reason: nobody + "; spawns one with profile " + profile}
	case model.FallbackFail:
		return processResolvePreviewNode{Fails: true, Reason: nobody + "; the step's fallback fails it"}
	default:
		return processResolvePreviewNode{Waits: true, Reason: nobody}
	}
}
