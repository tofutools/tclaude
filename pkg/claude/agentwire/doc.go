// Package agentwire is what the CLI (pkg/claude/agent) and the daemon
// (pkg/claude/agentd) share: requests and answers, the client that sends them,
// and how agents, names and ids are found and shown. Neither imports the other.
//
// A change here compiles both again, so put here only what both use.
package agentwire
