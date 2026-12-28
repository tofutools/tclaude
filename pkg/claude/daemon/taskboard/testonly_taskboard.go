package taskboard

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// onlyInTests ends a program that isn't a test program.
func onlyInTests() {
	if !testing.Testing() {
		panic("taskboard: this is only for tests")
	}
}

// SweepTaskboardForTest runs one task board sweep as of now.
func SweepTaskboardForTest(now time.Time) {
	onlyInTests()
	sweepTaskboard(now)
}

// SweepTaskboardIdleForTest runs one idle-without-report sweep as of now.
func SweepTaskboardIdleForTest(now time.Time) {
	onlyInTests()
	sweepTaskboardIdle(now)
}

// CollectTaskBlobsForTest runs one collection of unreferenced task files as
// of now.
func CollectTaskBlobsForTest(now time.Time) {
	onlyInTests()
	collectTaskBlobs(now)
}

// TaskboardFilesDirForTest is where task files are stored.
func TaskboardFilesDirForTest() string {
	onlyInTests()
	return taskboardFilesDir()
}

// SweepTaskboardQueuesForTest runs one work-in-progress queue sweep.
func SweepTaskboardQueuesForTest() {
	onlyInTests()
	sweepTaskboardQueues()
}

// SaveTaskRefTrackerForTest keeps what a lookup of a GitHub ref found, at resolvedURL.
func SaveTaskRefTrackerForTest(refURL, resolvedURL, title string) {
	onlyInTests()
	saveTaskRefTracker("github", refURL, resolvedURL, "", title, "open")
}

// SetAWBCLIStatusForTest swaps the `awb status --json` run that tells the
// board the awb CLI's server (taskboard_reflinks.go), and forgets what the
// last one said. Returns a restore function for t.Cleanup.
func SetAWBCLIStatusForTest(fn func(context.Context) ([]byte, error)) func() {
	onlyInTests()
	prev := setAWBCLIProbe(fn)
	return func() { setAWBCLIProbe(prev) }
}

// SweepMirroredApprovalsForTest runs the daemon start's sweep of the board
// questions of the last run's ask-human requests.
func SweepMirroredApprovalsForTest() {
	onlyInTests()
	sweepMirroredApprovals()
}

// RedactMirroredForTest redacts a decoded taskboard response as a linked
// node with restricted trust gets it.
func RedactMirroredForTest(doc any) {
	onlyInTests()
	redactMirrored(doc)
}

// OwnsTaskboardForTest reports whether the agent holds taskboard.own on the group.
func OwnsTaskboardForTest(r *http.Request, conv string, g *db.AgentGroup) bool {
	onlyInTests()
	return agentOwnsTaskboard(r, conv, g)
}

// ReadsTaskboardOptionsForTest reports whether the agent reads the options of the group's board.
func ReadsTaskboardOptionsForTest(r *http.Request, conv string, g *db.AgentGroup) bool {
	onlyInTests()
	return agentReadsTaskboardOptions(r, conv, g)
}
