// Package flowtest holds what the daemon's flow tests share: Main for their TestMain, NewFlow, and the
// helpers of several groups of tests. The tests are in packages of their own below
// pkg/claude/daemon/flowtest, one for each part of the daemon (chat, processes, taskboard), and in pkg/claude/agentd.
//
// Only tests import it. A package of flow tests has no code besides its tests, and all of them in the
// outer package (chat_test): with a file of the inner one, Go would compile agentd again for them.
package flowtest
