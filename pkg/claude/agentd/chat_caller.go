package agentd

import (
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// chatCallerKind says whose a chat request is. Without one it is nobody's: nothing takes the
// absence of an agent for the operator.
type chatCallerKind uint8

const (
	chatNobody chatCallerKind = iota
	// chatOperatorHere is this machine's operator, at the dashboard, a phone or the CLI.
	chatOperatorHere
	// chatAgentHere is a live agent of this machine.
	chatAgentHere
	// chatAgentElsewhere and chatOperatorElsewhere are of a linked machine. The chat is closed
	// to them.
	chatAgentElsewhere
	chatOperatorElsewhere
)

func (k chatCallerKind) String() string {
	return [...]string{"nobody", "the operator", "an agent", "an agent of a linked machine", "the operator of a linked machine"}[k]
}

// chatCaller is who a chat request comes from, or for whom tclaude asks or posts by itself.
// theOperator, theOperatorAt, operatorElsewhere, agentElsewhere, agentHere and chatCallerOf alone make one (servePeerChat adds the name).
type chatCaller struct {
	kind chatCallerKind
	// Conv is the conversation of an agent here, "" for everybody else.
	Conv string
	// ID is the participant. One of a linked machine is a peerPrincipal.
	ID string
	// Name is what an agent of a linked machine is called there, "" for everybody else.
	Name string
	// At is the linked machine at which this machine's operator sits, "" for here.
	At string
	// atMachine is its instance id.
	atMachine string
}

func (c chatCaller) operator() bool { return c.kind == chatOperatorHere }

// agent reports whether it is an agent of this machine.
func (c chatCaller) agent() bool { return c.kind == chatAgentHere }

// here reports whether it is of this machine.
func (c chatCaller) here() bool { return c.operator() || c.agent() }

func theOperator() chatCaller { return chatCaller{kind: chatOperatorHere, ID: db.ChatOperator} }

// theOperatorAt is this machine's operator, who answers from another one (peer_human_chat.go).
func theOperatorAt(machine, name string) chatCaller {
	by := theOperator()
	by.At, by.atMachine = name, machine
	return by
}

// operatorElsewhere is the operator of the linked machine with this instance id.
func operatorElsewhere(machine string) chatCaller {
	return chatCaller{kind: chatOperatorElsewhere, ID: peerPrincipal(nil, machine)}
}

// agentElsewhere is the agent with this id on the linked machine, and with this name there, or
// nobody when that cannot be the id of one.
func agentElsewhere(machine, id, name string) chatCaller {
	who := db.ChatElsewhere{Machine: machine, Agent: id}.String()
	if is, ok := db.ParseChatElsewhere(who); !ok || is.Agent == "" {
		return chatCaller{}
	}
	return chatCaller{kind: chatAgentElsewhere, ID: who, Name: name}
}

// agentHere is the agent with this conversation and id, or nobody when one is missing.
func agentHere(conv, id string) chatCaller {
	if conv == "" || id == "" {
		return chatCaller{}
	}
	return chatCaller{kind: chatAgentHere, Conv: conv, ID: id}
}

// agentHereByConv is the enrolled agent that has the conversation, or nobody.
func agentHereByConv(conv string) (chatCaller, error) {
	if conv == "" {
		return chatCaller{}, nil
	}
	id, err := db.AgentIDForConv(conv)
	if err != nil {
		return chatCaller{}, err
	}
	return agentHere(conv, id), nil
}

// agentHereByID is the agent of this machine that a participant is, or nobody: the operator,
// one that is gone, one of another machine.
func agentHereByID(participant string) (chatCaller, error) {
	if !strings.HasPrefix(participant, db.AgentIDPrefix) {
		return chatCaller{}, nil
	}
	conv, err := db.CurrentConvForAgent(participant)
	if err != nil {
		return chatCaller{}, err
	}
	return agentHere(conv, participant), nil
}

// chatCallerOf finds out whose the request is.
func chatCallerOf(r *http.Request) (chatCaller, error) {
	if requestFromPeerNode(r) || taskboardPeerAuthor(r) != "" {
		c := chatCaller{kind: chatOperatorElsewhere}
		if a := peerGrantFromRequest(r); a != nil {
			if c.ID = a.principal; strings.Contains(c.ID, "/agent:") {
				c.kind = chatAgentElsewhere
			}
		}
		return c, nil
	}
	if callerIsHuman(r) {
		return theOperator(), nil
	}
	return agentHereByConv(confirmedAgentConv(r))
}
