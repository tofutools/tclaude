// Package core is what the daemon's parts share: how an answer is written, the audit's fields, names
// and addresses, limits, the shapes of messages, and the names of permissions.
//
// It stands below pkg/claude/agentd and the parts beside it, and knows none of them. It decides
// nothing about rights, can't say who a request comes from, and keeps no list that lets somebody
// have a file: all that is agentd's. A change here compiles all of the daemon's parts again, so what
// only one part uses belongs there.
package core
