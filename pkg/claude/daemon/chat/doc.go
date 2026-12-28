// Package chat is the group's chat in the daemon: its routes, what it tells whom, and what it has with
// linked machines. It stands beside agentd, and neither imports the other: chatseam has the two
// lists of what each has from the other, and pkg/claude/daemon hands them in. Who may do what is
// asked of agentd's checks (need.Rights).
package chat
