package agentd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/daemon/processseam"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// Process runs over the peer view (S6, tcl-e6v1t9). A restricted peer reads
// this node's runs under the instance grant process.runs.read, and starts a
// run under process.runs.start in a group it sees, or under
// groups.members.process for one agent held in every group the agent is in.
// Unrestricted trust runs these routes as this node's operator does.
//
// A run a peer starts is owned by the peer ("peer:<instance>", or
// "peer:<instance>/agent:<id>" for one of its agents), never by this node's
// operator: the owner is an authority source. Such a run tasks only the
// members inside its own scope, spawns no performer, and runs no program,
// and every node prompt it delivers names the peer and marks its text as
// remote and untrusted.

// processPeerOwner is the run owner for a run the peer's principal starts.
func processPeerOwner(instance string, agent *proto.PeerViewAgent) string {
	if agent != nil {
		return core.ProcessOwnerPeerPrefix + instance + "/agent:" + agent.ID
	}
	return core.ProcessOwnerPeerPrefix + instance
}

// servePeerAsLocalOperator runs the request through this node's own
// dashboard handlers, as this node's operator: unrestricted trust.
func servePeerAsLocalOperator(w http.ResponseWriter, r *http.Request) {
	peerDashboardMux().ServeHTTP(w, r.Clone(context.WithValue(r.Context(), remoteAuthedCtxKey{}, true)))
}

// servePeerProcessRuns serves GET (the run list) and POST (a run start) of
// /v1/process/runs.
func servePeerProcessRuns(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
	if v.unrestricted() {
		servePeerAsLocalOperator(w, r)
		return
	}
	if r.Method == http.MethodPost {
		servePeerProcessRunStart(w, r, v)
		return
	}
	if !v.allows(rule, 0) {
		writeError(w, http.StatusForbidden, "permission", "requires "+rule.requires)
		return
	}
	rec := httptest.NewRecorder()
	servePeerAsLocalOperator(rec, r)
	core.WriteRedacted(w, rec, func(list map[string]any) {
		// Which other machine set a run up here, and what it is called, stays here.
		runs, _ := list["runs"].([]any)
		for _, run := range runs {
			if view, ok := run.(map[string]any); ok {
				delete(view, "madeBy")
			}
		}
	})
}

// servePeerProcessRunRead serves one run's view or its events, redacted.
func servePeerProcessRunRead(w http.ResponseWriter, r *http.Request, v *peerView, rule peerViewRule) {
	if v.unrestricted() {
		servePeerAsLocalOperator(w, r)
		return
	}
	if !v.allows(rule, 0) {
		writeError(w, http.StatusForbidden, "permission", "requires "+rule.requires)
		return
	}
	writeRedactedPeerRun(w, r, strings.HasSuffix(r.URL.Path, "/events"))
}

// writeRedactedPeerRun runs the local read and writes its answer with what
// only this node's operator sees removed.
func writeRedactedPeerRun(w http.ResponseWriter, r *http.Request, events bool) {
	rec := httptest.NewRecorder()
	servePeerAsLocalOperator(rec, r)
	redact := theProcesses.Machine.Redact
	if events {
		redact = theProcesses.Machine.RedactEvents
	}
	core.WriteRedacted(w, rec, redact)
}

// servePeerProcessRunStart starts a group- or agent-scoped run that the
// peer owns.
func servePeerProcessRunStart(w http.ResponseWriter, r *http.Request, v *peerView) {
	var request processseam.RunRequest
	if err := theProcesses.Runs.Decode(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "process_run_request", err.Error())
		return
	}
	switch {
	case len(request.AuthorizeProgramProfiles) > 0:
		writeError(w, http.StatusForbidden, "process_run_programs", "a linked node cannot authorize program profiles: a run it starts runs no program")
		return
	case strings.TrimSpace(request.TemplateRef) != "":
		writeError(w, http.StatusForbidden, "process_run_version", "only the operator can start an older version of a template")
		return
	case strings.TrimSpace(request.ID) != "":
		writeError(w, http.StatusBadRequest, "process_run_request", "a linked node cannot choose a run id")
		return
	}
	groupRef, agentRef := strings.TrimSpace(request.Group), strings.TrimSpace(request.Agent)
	peer := v.peer.InstanceID
	var scope db.ProcessRunScope
	switch {
	case groupRef != "" && agentRef != "":
		writeError(w, http.StatusBadRequest, "process_run_scope", "a run is scoped to a group or an agent, not both")
		return
	case groupRef != "":
		g, err := db.GetAgentGroupByName(groupRef)
		if err != nil || g == nil || g.IsArchived() || !fedPeerGroupVisible(peer, g.ID) {
			writeError(w, http.StatusNotFound, "not_found", "object not found")
			return
		}
		v.groupName = g.Name
		if !fedPeerAllows(peer, g.ID, PermProcessRunsStart) {
			writeError(w, http.StatusForbidden, "permission", fmt.Sprintf("requires %s for group:%s", PermProcessRunsStart, g.Name))
			return
		}
		scope = db.ProcessRunScope{Kind: db.ProcessRunScopeGroup, GroupID: g.ID}
	case agentRef != "":
		target, ok := v.visibleAgent(agentRef)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "object not found")
			return
		}
		if !peerAgentActionAllowed(peer, target.CurrentConvID, PermGroupsMembersProcess) {
			writeError(w, http.StatusForbidden, "permission", fmt.Sprintf("requires %s for every affected group", PermGroupsMembersProcess))
			return
		}
		v.targetConv = target.CurrentConvID
		request.Agent = target.AgentID
		scope = db.ProcessRunScope{Kind: db.ProcessRunScopeAgent, AgentID: target.AgentID}
	default:
		writeError(w, http.StatusForbidden, "process_run_scope", "a linked node starts a run scoped to a group or an agent")
		return
	}
	v.auditDetail = "template: " + core.StripControl(strings.TrimSpace(request.TemplateID))
	rec := httptest.NewRecorder()
	// A linked node does not pick who oversees a run here: the run takes the
	// default (the group's lead, else the run's owner).
	request.Overseer = ""
	theProcesses.Runs.StartOwned(rec, r, request, processPeerOwner(peer, v.agent), scope)
	core.WriteRedacted(w, rec, theProcesses.Machine.Redact)
}
