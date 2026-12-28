package agentd

import (
	"context"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// PeerChatRoutePatterns are the patterns of the chat's routes for linked machines.
func PeerChatRoutePatterns() []string {
	var out []string
	for pattern := range peerChatRoutes {
		out = append(out, pattern)
	}
	return out
}

// ChatReadsAtOnceForTest has what is read on another machine for a notice read by who asks for it.
func ChatReadsAtOnceForTest() (restore func()) {
	was := chatReadLater
	chatReadLater = func(f func()) { f() }
	return func() { chatReadLater = was }
}

// ChatNoticesThereReadyForTest hands an agent's waiting messages through what a delivery does with
// them first, and returns how many can be given to it now.
func ChatNoticesThereReadyForTest(agentID string) int {
	msgs, err := db.ListUndeliveredForAgent(agentID)
	if err != nil {
		panic(err)
	}
	return len(withoutChatUnread(agentID, msgs, func() bool { return true }))
}

// SetChatSharedForTest sets how long what the operator read on another machine is given again.
func SetChatSharedForTest(d time.Duration) func() {
	prev := chatSharedFor
	chatSharedFor = d
	return func() { chatSharedFor = prev }
}

// ChatSharedUncountedForTest starts the operator's readings on another machine so that
// WaitForBackgroundForTest doesn't wait for them: for a test whose other machine waits itself.
func ChatSharedUncountedForTest() func() {
	prev := chatSharedRun
	chatSharedRun = func(f func()) { go f() }
	return func() { chatSharedRun = prev }
}

// ResetChatTheresForTest forgets the posts that were read on other machines.
func ResetChatTheresForTest() {
	chatTheresRead.Lock()
	defer chatTheresRead.Unlock()
	clear(chatTheresRead.texts)
	clear(chatTheresRead.reading)
	chatOperatorTexts.Lock()
	defer chatOperatorTexts.Unlock()
	clear(chatOperatorTexts.texts)
}

// SetChatSendingRunForTest has run start what sends a post with files to another machine.
func SetChatSendingRunForTest(run func(func())) func() {
	was := chatSendingRun
	chatSendingRun = run
	return func() { chatSendingRun = was }
}

func TidyChatFilesOnTheWayForTest() { tidyChatFilesOnTheWay() }

// SetChatPieceFreedForTest hears of each piece of a file that has gone out and freed its place.
func SetChatPieceFreedForTest(freed func()) func() {
	chatGivenFiles.mu.Lock()
	defer chatGivenFiles.mu.Unlock()
	before := chatGivenFiles.freed
	chatGivenFiles.freed = freed
	return func() { SetChatPieceFreedForTest(before) }
}

// ChatLineNowForTest is the time by that clock.
func ChatLineNowForTest() time.Time { return chatLineNow() }

// SetChatLineClockForTest is the clock by which pieces of files between machines are fast or slow.
func SetChatLineClockForTest(now func() time.Time) func() {
	before := chatLineNow
	chatLineNow = now
	return func() { chatLineNow = before }
}

func TidyChatFilesThereForTest() { tidyChatFilesThere() }

// ChatRoutePatterns are the patterns of all chat routes.
func ChatRoutePatterns() []string {
	var out []string
	for _, route := range chatRoutes {
		out = append(out, route.pattern)
	}
	return out
}

// ForgetChatPRsAskedForTest has threads ask for their pull requests again at once.
func ForgetChatPRsAskedForTest() {
	chatPRsAsked.Lock()
	defer chatPRsAsked.Unlock()
	chatPRsAsked.at = nil
}

// TellOfPeerHumanChatForTest is what it does then too.
func TellOfPeerHumanChatForTest() error { return tellOfPeerHumanChat() }

// CountChatUnreadForTest counts how often what is new for the operator is worked out.
func CountChatUnreadForTest() (count func() int64, restore func()) {
	var n atomic.Int64
	old := chatUnreadOfOperator
	chatUnreadOfOperator = func() (map[string]*db.ChatUnread, error) { n.Add(1); return old() }
	return n.Load, func() { chatUnreadOfOperator = old }
}

// ChatLinkToMachineForTest reports whether a link lets an agent here, or the operator with conv
// "", use the open channels of a group on another machine.
func ChatLinkToMachineForTest(t *testing.T, conv, slug, peer, remoteGroupID string) bool {
	t.Helper()
	link, err := chatLinkToMachine(&http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/"}}, conv, slug, peer, remoteGroupID)
	if err != nil {
		t.Fatal(err)
	}
	return link != nil
}

// ChatFetchForTest is a file of another machine by its content, to open without that machine.
type ChatFetchForTest struct {
	Machine, Hash string
	Size          int64
}

type ChatFetchReaderForTest struct{ *chatFetchReader }

func (r ChatFetchReaderForTest) Begin() error { return r.begin() }

func (k ChatFetchForTest) Open(ctx context.Context, piece func(at, length int64) ([]byte, error)) ChatFetchReaderForTest {
	return ChatFetchReaderForTest{&chatFetchReader{ctx: ctx, key: chatFetchKey{k.Machine, k.Hash, k.Size},
		piece: func(_ context.Context, at, length int64) (chatFilePieceJSON, error) {
			data, err := piece(at, length)
			return chatFilePieceJSON{Size: k.Size, Offset: at, Data: data}, err
		}}}
}

// ForgetHumanChatShownForTest is a restart, for what the machines were shown.
func ForgetHumanChatShownForTest() {
	peerHumanChatShown.Lock()
	defer peerHumanChatShown.Unlock()
	clear(peerHumanChatShown.at)
}
