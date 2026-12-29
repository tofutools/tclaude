// Package chatseam is what the chat and agentd know of each other: who a chat request comes from,
// and the two lists of what each has from the other (lists.go). It has no logic of either. Only
// those two and pkg/claude/daemon, which fills the lists, may import it.
package chatseam

import (
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// callerKind says whose a chat request is. Without one it is nobody's: nothing takes the
// absence of an agent for the operator.
type callerKind uint8

const (
	nobody callerKind = iota
	// operatorHere is this machine's operator, at the dashboard, a phone or the CLI.
	operatorHere
	// agentHere is a live agent of this machine.
	agentHere
	// agentElsewhere and operatorElsewhere are of a linked machine. The chat is closed
	// to them.
	agentElsewhere
	operatorElsewhere
)

// Caller is who a chat request comes from, or for whom tclaude asks or posts by itself.
// The functions below alone make one (agentd's servePeerChat adds the name).
type Caller struct {
	kind callerKind
	// Conv is the conversation of an agent here, "" for everybody else.
	Conv string
	// ID is the participant. One of a linked machine is a principal (agentd's peerPrincipal).
	ID string
	// Name is what an agent of a linked machine is called there, "" for everybody else.
	Name string
	// At is the linked machine at which this machine's operator sits, "" for here.
	At string
	// atMachine is its instance id.
	atMachine string
}

// Operator reports whether it is this machine's operator.
func (c Caller) Operator() bool { return c.kind == operatorHere }

// Agent reports whether it is an agent of this machine.
func (c Caller) Agent() bool { return c.kind == agentHere }

// Here reports whether it is of this machine.
func (c Caller) Here() bool { return c.Operator() || c.Agent() }

// Nobody reports whether nobody knows whose the request is.
func (c Caller) Nobody() bool { return c.kind == nobody }

// AgentElsewhere reports whether it is an agent of a linked machine.
func (c Caller) AgentElsewhere() bool { return c.kind == agentElsewhere }

// OperatorElsewhere reports whether it is the operator of a linked machine.
func (c Caller) OperatorElsewhere() bool { return c.kind == operatorElsewhere }

// AtMachine is the instance id of the machine that At names.
func (c Caller) AtMachine() string { return c.atMachine }

// Kind says in words who it is, for the log.
func (c Caller) Kind() string {
	return [...]string{"nobody", "the operator", "an agent", "an agent of a linked machine", "the operator of a linked machine"}[c.kind]
}

func TheOperator() Caller { return Caller{kind: operatorHere, ID: db.ChatOperator} }

// TheOperatorAt is this machine's operator, who answers from another one (agentd's servePeerHumanChat).
func TheOperatorAt(machine, name string) Caller {
	by := TheOperator()
	by.At, by.atMachine = name, machine
	return by
}

// Elsewhere is whoever the principal of a linked machine is: one of its agents, or its operator.
func Elsewhere(principal string) Caller {
	c := Caller{kind: operatorElsewhere, ID: principal}
	if strings.Contains(c.ID, "/agent:") {
		c.kind = agentElsewhere
	}
	return c
}

// AgentElsewhere is the agent with this id on the linked machine, and with this name there, or
// nobody when that cannot be the id of one.
func AgentElsewhere(machine, id, name string) Caller {
	who := db.ChatElsewhere{Machine: machine, Agent: id}.String()
	if is, ok := db.ParseChatElsewhere(who); !ok || is.Agent == "" {
		return Caller{}
	}
	return Caller{kind: agentElsewhere, ID: who, Name: name}
}

// AgentHere is the agent with this conversation and id, or nobody when one is missing.
func AgentHere(conv, id string) Caller {
	if conv == "" || id == "" {
		return Caller{}
	}
	return Caller{kind: agentHere, Conv: conv, ID: id}
}

// AgentHereByConv is the enrolled agent that has the conversation, or nobody.
func AgentHereByConv(conv string) (Caller, error) {
	if conv == "" {
		return Caller{}, nil
	}
	id, err := db.AgentIDForConv(conv)
	if err != nil {
		return Caller{}, err
	}
	return AgentHere(conv, id), nil
}

// AgentHereByID is the agent of this machine that a participant is, or nobody: the operator,
// one that is gone, one of another machine.
func AgentHereByID(participant string) (Caller, error) {
	if !strings.HasPrefix(participant, db.AgentIDPrefix) {
		return Caller{}, nil
	}
	conv, err := db.CurrentConvForAgent(participant)
	if err != nil {
		return Caller{}, err
	}
	return AgentHere(conv, participant), nil
}
