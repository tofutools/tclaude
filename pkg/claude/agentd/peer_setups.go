package agentd

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// What a fully trusted machine sets up here goes on by itself, so it is paused when the trust in
// that machine is lowered or ends (common/db/peer_setups.go). This file says who asks for a
// change, keeps anything from starting in between, and tells the operator what stopped.

// changeByOf is who asks for the change that r makes: a linked machine, this node's operator, or
// neither of them, which is an agent.
func changeByOf(r *http.Request) db.ChangeBy {
	if r == nil {
		return db.ChangeBy{}
	}
	if node, _ := r.Context().Value(peerNodeKey{}).(peerNode); node.id != "" {
		return db.ChangeBy{Peer: node.id, Full: node.full}
	}
	return db.ChangeBy{Operator: classify(peerFromContext(r.Context())) == classHuman}
}

// dashboardChangeBy is changeByOf behind the dashboard's own login, where there are no agents.
func dashboardChangeBy(r *http.Request) db.ChangeBy {
	by := changeByOf(r)
	by.Operator = by.Peer == ""
	return by
}

// writePeerTrustError answers a change that the end of the trust in a machine forbids.
func writePeerTrustError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, db.ErrPeerTrustEnded):
		writeError(w, http.StatusForbidden, "peer_trust_ended", db.ErrPeerTrustEnded.Error())
	case errors.Is(err, db.ErrTrustPause):
		writeError(w, http.StatusForbidden, "paused_with_trust", db.ErrTrustPause.Error())
	default:
		return false
	}
	return true
}

// peerStops is what stops with the trust in a machine. Older: something goes on here that is
// from before it was kept which machine set it up.
type peerStops struct {
	Items []db.PeerSetup `json:"items"`
	Older bool           `json:"older"`
}

func whatStops(peer string, unlinked bool) (peerStops, error) {
	items, err := db.ListPeerSetups(peer, unlinked)
	if err != nil {
		return peerStops{}, err
	}
	older, err := db.OlderSetupsGoOn()
	return peerStops{Items: items, Older: older}, err
}

// endPeerSetups runs change, which may lower or end (unlinked) the trust in a machine and pauses
// in the same transaction what that machine set up here. Nothing fires meanwhile: what is under
// way is done first, and what comes after sees the pause. When something stopped, the operator
// gets a message with the list.
func endPeerSetups(machine db.FederationPeer, unlinked bool, change func() ([]db.PeerSetup, error)) ([]db.PeerSetup, error) {
	waited := queuedSpawnsOfPeer(machine.InstanceID)
	waves, err := db.ListWaveChoreographies()
	if err != nil {
		return nil, err
	}
	stopped, err := func() ([]db.PeerSetup, error) {
		triggerAuthorityMu.Lock()
		defer triggerAuthorityMu.Unlock()
		cronAuthorityMu.Lock()
		defer cronAuthorityMu.Unlock()
		processRunPauseGate.Lock()
		defer processRunPauseGate.Unlock()
		return change()
	}()
	if err != nil {
		return nil, err
	}
	if len(stopped) == 0 {
		return []db.PeerSetup{}, nil
	}
	tellSpawnsEndedWithTrust(waited)
	for _, s := range stopped {
		switch s.Kind {
		case db.PeerSetupRun:
			// Its undelivered steps now wait with a visible reason.
			kickProcessAgentDispatch(s.ID)
		case db.PeerSetupWaves:
			for _, c := range waves {
				if fmt.Sprint(c.GroupID) == s.ID {
					cleanupDirWriteProofMarkers(c.ProofToken, c.ProofDirs)
				}
			}
		}
	}
	older, err := db.OlderSetupsGoOn()
	if err != nil {
		slog.Warn("federation: look for older automations", "error", err)
		older = true
	}
	label := machine.Label
	if label == "" {
		label = machine.InstanceID
	}
	subject, body := peerSetupsMessage(label, unlinked, peerStops{Items: stopped, Older: older})
	if _, err := db.InsertHumanMessage(&db.HumanMessage{FromTitle: "Federation", Subject: subject, Body: body}); err != nil {
		slog.Warn("federation: tell the operator what was paused", "peer", machine.InstanceID, "error", err)
	}
	return stopped, nil
}

const (
	peerSetupsShown    = 50
	peerSetupNameBytes = 120
)

var peerSetupHeads = []struct{ kind, head string }{
	{db.PeerSetupSchedule, "Schedules, paused"},
	{db.PeerSetupTrigger, "Triggers, paused"},
	{db.PeerSetupStandingOrder, "Standing orders, paused"},
	{db.PeerSetupRun, "Process runs, paused"},
	{db.PeerSetupSpawn, "Agents that waited in the queue, not started"},
	{db.PeerSetupWaves, "Groups whose later agents don't start"},
}

func peerSetupsMessage(label string, unlinked bool, stops peerStops) (subject, body string) {
	var b strings.Builder
	why := "is no longer fully trusted here"
	if unlinked {
		why = "is no longer trusted here"
	}
	fmt.Fprintf(&b, "%s %s, so what it set up on this machine has stopped.\n", label, why)
	shown := 0
	for _, h := range peerSetupHeads {
		headed := false
		for _, s := range stops.Items {
			if s.Kind != h.kind || shown == peerSetupsShown {
				continue
			}
			if !headed {
				fmt.Fprintf(&b, "\n%s:\n", h.head)
				headed = true
			}
			shown++
			fmt.Fprintf(&b, "- %s\n", peerSetupLine(s, label))
		}
	}
	if more := len(stops.Items) - shown; more > 0 {
		fmt.Fprintf(&b, "\nAnd %d more.\n", more)
	}
	b.WriteString("\nNothing was deleted, and agents that already run go on. Switch on what should go on: it is yours from then on. Trusting the machine again switches nothing on.")
	if stops.Older {
		b.WriteString("\n\nWhat was set up before tclaude kept this names no machine. Look through your automations and runs yourself.")
	}
	return "Paused: what " + label + " set up here", b.String()
}

// peerSetupLine names one thing. The machine chose the name, so it is quoted.
func peerSetupLine(s db.PeerSetup, label string) string {
	name := s.Name
	if s.Kind == db.PeerSetupRun {
		name, _, _ = strings.Cut(name, "@sha256")
	}
	name = fmt.Sprintf("%q", core.TruncateBytes(strings.TrimSpace(name), peerSetupNameBytes))
	if s.Kind == db.PeerSetupRun || s.Name == "" {
		name += " (" + s.ID + ")"
	}
	switch s.Act {
	case db.PeerActChanged:
		name += ", changed by " + label
	case db.PeerActEnabled:
		name += ", switched on by " + label
	}
	if s.Off {
		name += " (off already)"
	}
	return name
}
