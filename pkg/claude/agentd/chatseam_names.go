package agentd

import "github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"

// Short names for what chatseam has, for the chat's files and the rest alike.

type chatCaller = chatseam.Caller

func theOperator() chatCaller { return chatseam.TheOperator() }
func theOperatorAt(machine, name string) chatCaller {
	return chatseam.TheOperatorAt(machine, name)
}
func agentElsewhere(machine, id, name string) chatCaller {
	return chatseam.AgentElsewhere(machine, id, name)
}
func agentHere(conv, id string) chatCaller            { return chatseam.AgentHere(conv, id) }
func agentHereByConv(conv string) (chatCaller, error) { return chatseam.AgentHereByConv(conv) }
func agentHereByID(participant string) (chatCaller, error) {
	return chatseam.AgentHereByID(participant)
}
