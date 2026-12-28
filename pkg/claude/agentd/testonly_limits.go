package agentd

import (
	"context"
	"net/http/httptest"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// SpendChatPeerReactionsForTest counts as many reactions of the machine.
func SpendChatPeerReactionsForTest(machine string, count int) {
	onlyInTests()
	for range count {
		chatPeerReacts.allow(chatCaller{ID: db.ChatElsewhere{Machine: machine}.String()})
	}
}

// HoldChatPeerSearchForTest is a search of the machine that has not ended.
func HoldChatPeerSearchForTest(machine string) (end func()) {
	onlyInTests()
	end, ok := admitChatPeerSearch(httptest.NewRecorder(), chatCaller{ID: db.ChatElsewhere{Machine: machine}.String()})
	if !ok {
		panic("too many searches")
	}
	return end
}

// SetChatPeerSearchTimeForTest is how long a search over a link may take.
func SetChatPeerSearchTimeForTest(d time.Duration) (restore func()) {
	onlyInTests()
	was := chatPeerSearchTime
	chatPeerSearchTime = d
	return func() { chatPeerSearchTime = was }
}

// SpendInboundMailForTest uses up n of what a linked machine can send agents here in a minute.
func SpendInboundMailForTest(instanceID string, n int) bool {
	onlyInTests()
	return currentFederation().allowInboundN(instanceID, n)
}

// PeerViewBodyLimitForTest is how large a request of a linked machine to path may be.
func PeerViewBodyLimitForTest(path string) int {
	onlyInTests()
	return peerViewBodyLimit(path)
}

// ResetChatPeerLimitsForTest forgets what linked machines asked for.
func ResetChatPeerLimitsForTest() {
	onlyInTests()
	chatPeerReacts.mu.Lock()
	clear(chatPeerReacts.days)
	chatPeerReacts.mu.Unlock()
	for _, l := range []*chatPeerLimiter{chatPeerReads, chatPeerPosts, chatPeerPieces, chatPeerSentPieces} {
		l.mu.Lock()
		clear(l.at)
		l.mu.Unlock()
	}
	for _, g := range []*chatGiven{chatGivenFiles, chatTakenFiles} {
		g.mu.Lock()
		clear(g.hours)
		g.mu.Unlock()
	}
}

// SetChatFilesTakenForTest sets how much of a machine's files is kept here, and taken in a day.
func SetChatFilesTakenForTest(kept, perDay int64) func() {
	onlyInTests()
	chatTakenFiles.mu.Lock()
	defer chatTakenFiles.mu.Unlock()
	wasKept, wasDay := chatPeerKeptMost, chatTakenFiles.perDay
	chatPeerKeptMost, chatTakenFiles.perDay = kept, perDay
	return func() { chatPeerKeptMost, chatTakenFiles.perDay = wasKept, wasDay }
}

// HoldPeerViewTimeForTest takes the time limit off what peers ask here: a slow machine then only
// makes a test slow. Hold it before the federation starts.
func HoldPeerViewTimeForTest() func() {
	onlyInTests()
	before := fedPeerViewServing
	fedPeerViewServing = context.WithCancel
	return func() { fedPeerViewServing = before }
}

// SetChatGivenPerDayForTest sets how much of the files here a machine gets in a day.
func SetChatGivenPerDayForTest(bytes int64) func() {
	onlyInTests()
	chatGivenFiles.mu.Lock()
	defer chatGivenFiles.mu.Unlock()
	before := chatGivenFiles.perDay
	chatGivenFiles.perDay = bytes
	return func() { SetChatGivenPerDayForTest(before) }
}

// SetChatFilesThereForTest sets how much is kept of other machines' files, and has no pause before
// a piece is asked for again.
func SetChatFilesThereForTest(bytes int64) func() {
	onlyInTests()
	most, pause := chatFilesThereMostBytes, chatFetchPause
	chatFilesThereMostBytes, chatFetchPause = bytes, 0
	return func() { chatFilesThereMostBytes, chatFetchPause = most, pause }
}

// HoldPerMinuteForTest stops the clock of what a machine may do in a minute: on a slow computer a
// test needs longer than that to use it up.
func HoldPerMinuteForTest() func() {
	onlyInTests()
	prev, now := core.PerMinuteNow, time.Now()
	core.PerMinuteNow = func() time.Time { return now }
	return func() { core.PerMinuteNow = prev }
}

// SetAttachmentLimitsForTest limits the bytes of stored files, and returns the
// restore.
func SetAttachmentLimitsForTest(perAgent, total int64) func() {
	onlyInTests()
	previous := humanMessageAttachmentLimits
	humanMessageAttachmentLimits[attachmentBytesPerAgent] = perAgent
	humanMessageAttachmentLimits[attachmentBytesTotal] = total
	return func() { humanMessageAttachmentLimits = previous }
}
