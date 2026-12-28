package taskboard

import (
	"net/http"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/boardopts"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// The board and linked machines: who is behind a request, and the boards that a machine sees. Which
// ones it may see is agentd's to say (peer_taskboard.go).

// taskboardCommentAuthor is who a comment's authorship and key belong to:
// a linked node's actor by stable ids, a local caller as taskboardActor.
func taskboardCommentAuthor(r *http.Request) string {
	if p := need.Who.Machine(r).Principal; p != "" {
		return p
	}
	return taskboardActor(r)
}

// peerPrincipalName reads a linked node's actor (Machine.Principal) for people, the node by its
// current name; "" for any other actor.
func peerPrincipalName(actor string) string {
	rest, ok := strings.CutPrefix(actor, "peer:")
	if !ok || strings.HasPrefix(rest, " ") || rest == "" {
		return ""
	}
	node, agentID, isAgent := strings.Cut(rest, "/agent:")
	if isAgent {
		return "agent " + proto.SafeName(agentID, false) + " of " + core.PeerRequesterLabel(node)
	}
	return "the operator of " + core.PeerRequesterLabel(node)
}

// taskboardPeerNode names the linked node behind a request as this node
// lists it, or "" for a local caller.
func taskboardPeerNode(r *http.Request) string {
	id := need.Who.Machine(r).ID
	if id == "" {
		return ""
	}
	if p, err := db.GetFederationPeer(id); err == nil && p != nil {
		return proto.SafeName(core.PeerDisplay(p), false)
	}
	return id
}

// taskboardPeerAuthor names the linked node behind a request, or "" for a
// local caller.
func taskboardPeerAuthor(r *http.Request) string { return need.Who.Machine(r).Author }

// writeTaskboardContextFor answers with the boards that reads lets through, with the options where
// options does, and without the questions to this node's operator.
func writeTaskboardContextFor(w http.ResponseWriter, r *http.Request, reads, options func(group int64) bool) {
	if !taskboardEnabled(w) {
		return
	}
	all, err := db.ListAgentGroups()
	if err != nil {
		core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	now := time.Now()
	globals := taskboardOptionsGlobals()
	view := taskboardContextView{Groups: []taskboardGroupContext{}}
	for _, g := range all {
		if g.IsArchived() || !reads(g.ID) {
			continue
		}
		var opts *boardopts.Globals
		if options(g.ID) {
			opts = &globals
		}
		entry, err := buildTaskboardGroupContext(r, g, now, opts)
		if err != nil {
			core.WriteError(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		view.Groups = append(view.Groups, entry)
	}
	rw := newRedactMirroredWriter(w)
	core.WriteJSON(rw, http.StatusOK, view)
	rw.finish()
}

// sumTaskboardCounts sums the counts of the active groups' boards that reads lets through. Nil while
// the board is off or no board is read.
func sumTaskboardCounts(reads func(group int64) bool) *core.TaskboardCounts {
	if cfg, _ := config.Load(); !cfg.TaskboardEnabled() {
		return nil
	}
	groups, err := db.ListAgentGroups()
	if err != nil {
		return nil
	}
	var sum *core.TaskboardCounts
	now := time.Now()
	for _, g := range groups {
		if g.IsArchived() || !reads(g.ID) {
			continue
		}
		entry, err := buildTaskboardGroupContext(nil, g, now, nil)
		if err != nil {
			return nil
		}
		if sum == nil {
			sum = &core.TaskboardCounts{}
		}
		c := entry.Counts
		sum.Live += c.Live
		sum.NeedsYou += c.NeedsYou
		sum.InProgress += c.InProgress
		sum.Next += c.Next
		sum.Ideas += c.Ideas
		sum.Backlog += c.Backlog
		sum.Blocked += c.Blocked
		sum.Stalled += c.Stalled
		sum.WaitingOnYou += c.WaitingOnYou
		sum.IdeasForYou += c.IdeasForYou
		sum.Queued += c.Queued
		sum.DoneThisWeek += c.DoneThisWeek
		sum.Dropped += c.Dropped
		sum.InColumns += c.InColumns
	}
	return sum
}
