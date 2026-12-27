package federationcmd

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// peerStops is what a machine set up here and what stops with the trust in it. Older: something
// goes on that is from before it was kept which machine set it up.
type peerStops struct {
	Items []db.PeerSetup `json:"items"`
	Older bool           `json:"older"`
}

var peerStopKinds = map[string]string{
	db.PeerSetupSchedule:      "schedule",
	db.PeerSetupTrigger:       "trigger",
	db.PeerSetupStandingOrder: "standing order",
	db.PeerSetupRun:           "process run",
	db.PeerSetupSpawn:         "agent that waits in the queue",
	db.PeerSetupWaves:         "later agents of the group",
}

func peerStopLine(s db.PeerSetup) string {
	name := s.Name
	if s.Kind == db.PeerSetupRun {
		name, _, _ = strings.Cut(name, "@sha256")
	}
	line := fmt.Sprintf("%s %q", peerStopKinds[s.Kind], name)
	if s.Kind == db.PeerSetupRun || s.Name == "" {
		line += " (" + s.ID + ")"
	}
	switch s.Act {
	case db.PeerActChanged:
		line += ", which it changed"
	case db.PeerActEnabled:
		line += ", which it switched on"
	}
	if s.Off {
		line += " (off already)"
	}
	return line
}

// printPeerStops says, before the trust in a machine is lowered or ends, what stops with it.
func printPeerStops(w io.Writer, stops peerStops) {
	if len(stops.Items) > 0 {
		fmt.Fprintln(w, "This stops what it set up here:")
		for _, s := range stops.Items {
			fmt.Fprintln(w, "  "+peerStopLine(s))
		}
		fmt.Fprintln(w, "It is paused, not deleted; agents that wait to start don't start any more. Agents that already run go on.")
	} else {
		fmt.Fprintln(w, "Nothing that goes on here is known to be set up by it.")
	}
	if stops.Older {
		fmt.Fprintln(w, "What was set up before tclaude kept this names no machine. Look through your automations and runs yourself.")
	}
}

// printPeerStopped says what did stop.
func printPeerStopped(w io.Writer, stopped []db.PeerSetup) {
	if len(stopped) == 0 {
		return
	}
	fmt.Fprintln(w, "Stopped what it set up here:")
	for _, s := range stopped {
		fmt.Fprintln(w, "  "+peerStopLine(s))
	}
	fmt.Fprintln(w, "Switch on in the dashboard what should go on; it is yours from then on. The list is in Messages too.")
}

// confirmPeerStops shows what stops, and asks if somebody is there to answer. Without a terminal
// it goes on: taking trust away must not wait for anybody.
func confirmPeerStops(stops peerStops, yes bool, question string) error {
	printPeerStops(cliStderr, stops)
	if yes || len(stops.Items) == 0 || !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	return confirmYes(question)
}
