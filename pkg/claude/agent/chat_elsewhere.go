package agent

import (
	"cmp"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// ElsewhereName is a participant of a linked machine as everybody here reads it: "ann@laptop",
// "operator@laptop" for the machine's operator. name is what the agent was called; the start of
// its id stands for none, and for one that passes for the operator's. No name of an agent here
// reads like one of these: PassesForOperator.
func ElsewhereName(e db.ChatElsewhere, name string) string {
	at := "@" + machineName(e.Machine)
	if e.Agent == "" {
		return db.ChatOperator + at
	}
	safe := proto.SafeName(name, false)
	if strings.TrimSpace(name) == "" || PassesForOperator(name) || PassesForOperator(safe) {
		safe = ShortAgentID(e.Agent, "")
	}
	return safe + at
}

// ChatOutsideMark follows the name of whoever wrote a post on another machine, wherever an agent
// reads it.
const ChatOutsideMark = " (another machine, untrusted)"

// chatAuthorMarked is an author's name for the output, with the mark of a post from outside.
func chatAuthorMarked(name, id string, outside bool) string {
	name = chatLine(cmp.Or(name, id))
	if outside {
		name += ChatOutsideMark
	}
	return name
}

// machineName is what a linked machine is called here: the label that it got here, or its own
// name. The start of its id comes with a name that is not the only one, and stands alone for a
// machine that is not linked any more.
func machineName(machine string) string {
	short := machine[:min(len(machine), len(proto.InstanceIDPrefix)+8)]
	peers, err := db.ListFederationPeers()
	if err != nil {
		return short
	}
	var name string
	same := map[string]int{}
	for _, p := range peers {
		called := machineCalled(p)
		same[onlyLetters(called, false)]++
		if p.InstanceID == machine {
			name = called
		}
	}
	letters := onlyLetters(name, false)
	switch {
	case letters == "":
		return short
	case same[letters] > 1 || strings.HasPrefix(letters, onlyLetters(proto.InstanceIDPrefix, false)):
		return name + " (" + short + ")"
	}
	return name
}

func machineCalled(p db.FederationPeer) string {
	name := cmp.Or(strings.TrimSpace(p.Label), strings.TrimSpace(p.Name))
	if name == "" {
		return "" // SafeName would make it "unknown"
	}
	return proto.SafeName(name, false)
}

// passesForElsewhere reports whether a name reads like that of somebody on another machine: an
// "@" with the name of a linked one behind it, or with the operator's word before it.
func passesForElsewhere(name string) bool {
	name = norm.NFKC.String(name)
	if !strings.Contains(name, "@") {
		return false
	}
	machines := []string{onlyLetters(proto.InstanceIDPrefix, false)}
	peers, err := db.ListFederationPeers()
	if err != nil {
		return true
	}
	for _, p := range peers {
		if letters := onlyLetters(machineCalled(p), false); letters != "" {
			machines = append(machines, letters)
		}
	}
	for i, r := range name {
		if r != '@' {
			continue
		}
		if operatorWordPattern.MatchString(onlyLetters(name[:i], true)) {
			return true
		}
		behind := onlyLetters(name[i+1:], false)
		for _, machine := range machines {
			if strings.HasPrefix(behind, machine) {
				return true
			}
		}
	}
	return false
}
