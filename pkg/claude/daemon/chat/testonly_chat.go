package chat

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chatseam"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// onlyInTests ends a program that isn't a test program.
func onlyInTests() {
	if !testing.Testing() {
		panic("chat: this is only for tests")
	}
}

// PeerChatRoutePatterns are the patterns of the chat's routes for linked machines.
func PeerChatRoutePatterns() []string {
	onlyInTests()
	var out []string
	for pattern := range peerChatRoutes {
		out = append(out, pattern)
	}
	return out
}

// ChatReadsAtOnceForTest has what is read on another machine for a notice read by who asks for it.
func ChatReadsAtOnceForTest() (restore func()) {
	onlyInTests()
	was := chatReadLater
	chatReadLater = func(f func()) { f() }
	return func() { chatReadLater = was }
}

// ChatNoticesThereReadyForTest hands an agent's waiting messages through what a delivery does with
// them first, and returns how many can be given to it now.
func ChatNoticesThereReadyForTest(agentID string) int {
	onlyInTests()
	msgs, err := db.ListUndeliveredForAgent(agentID)
	if err != nil {
		panic(err)
	}
	return len(withoutChatUnread(agentID, msgs, func() bool { return true }))
}

// SetChatSharedForTest sets how long what the operator read on another machine is given again.
func SetChatSharedForTest(d time.Duration) func() {
	onlyInTests()
	prev := chatSharedFor
	chatSharedFor = d
	return func() { chatSharedFor = prev }
}

// ChatSharedUncountedForTest starts the operator's readings on another machine so that
// WaitForBackgroundForTest doesn't wait for them: for a test whose other machine waits itself.
func ChatSharedUncountedForTest() func() {
	onlyInTests()
	prev := chatSharedRun
	chatSharedRun = func(f func()) { go f() }
	return func() { chatSharedRun = prev }
}

// ResetChatTheresForTest forgets the posts that were read on other machines.
func ResetChatTheresForTest() {
	onlyInTests()
	core.ChatTheresRead.Lock()
	defer core.ChatTheresRead.Unlock()
	clear(core.ChatTheresRead.Texts)
	clear(core.ChatTheresRead.Reading)
	chatOperatorTexts.Lock()
	defer chatOperatorTexts.Unlock()
	clear(chatOperatorTexts.texts)
}

// SetChatSendingRunForTest has run start what sends a post with files to another machine.
func SetChatSendingRunForTest(run func(func())) func() {
	onlyInTests()
	was := chatSendingRun
	chatSendingRun = run
	return func() { chatSendingRun = was }
}

func TidyChatFilesOnTheWayForTest() {
	onlyInTests()
	core.TidyChatFilesOnTheWay()
}

// SetChatPieceFreedForTest hears of each piece of a file that has gone out and freed its place.
func SetChatPieceFreedForTest(freed func()) func() {
	onlyInTests()
	chatGivenFiles.mu.Lock()
	defer chatGivenFiles.mu.Unlock()
	before := chatGivenFiles.freed
	chatGivenFiles.freed = freed
	return func() { SetChatPieceFreedForTest(before) }
}

// SetChatLineClockForTest is the clock by which pieces of files between machines are fast or slow.
func SetChatLineClockForTest(now func() time.Time) func() {
	onlyInTests()
	before := chatLineNow
	chatLineNow = now
	return func() { chatLineNow = before }
}

func TidyChatFilesThereForTest() {
	onlyInTests()
	tidyChatFilesThere()
}

// ChatRoutePatterns are the patterns of all chat routes.
func ChatRoutePatterns() []string {
	onlyInTests()
	var out []string
	for _, route := range chatRoutes {
		out = append(out, route.pattern)
	}
	return out
}

// ForgetChatPRsAskedForTest has threads ask for their pull requests again at once.
func ForgetChatPRsAskedForTest() {
	onlyInTests()
	chatPRsAsked.Lock()
	defer chatPRsAsked.Unlock()
	chatPRsAsked.at = nil
}

// TellOfPeerHumanChatForTest is what it does then too.
func TellOfPeerHumanChatForTest() error {
	onlyInTests()
	return tellOfPeerHumanChat()
}

// CountChatUnreadForTest counts how often what is new for the operator is worked out.
func CountChatUnreadForTest() (count func() int64, restore func()) {
	onlyInTests()
	var n atomic.Int64
	old := chatUnreadOfOperator
	chatUnreadOfOperator = func() (map[string]*db.ChatUnread, error) { n.Add(1); return old() }
	return n.Load, func() { chatUnreadOfOperator = old }
}

// ChatFetchForTest is a file of another machine by its content, to open without that machine.
type ChatFetchForTest struct {
	Machine, Hash string
	Size          int64
}

type ChatFetchReaderForTest struct{ *chatFetchReader }

func (r ChatFetchReaderForTest) Begin() error {
	onlyInTests()
	return r.begin()
}

func (k ChatFetchForTest) Open(ctx context.Context, piece func(at, length int64) ([]byte, error)) ChatFetchReaderForTest {
	onlyInTests()
	return ChatFetchReaderForTest{&chatFetchReader{ctx: ctx, key: chatFetchKey{k.Machine, k.Hash, k.Size},
		piece: func(_ context.Context, at, length int64) (chatFilePieceJSON, error) {
			data, err := piece(at, length)
			return chatFilePieceJSON{Size: k.Size, Offset: at, Data: data}, err
		}}}
}

// ForgetHumanChatShownForTest is a restart, for what the machines were shown.
func ForgetHumanChatShownForTest() {
	onlyInTests()
	peerHumanChatShown.Lock()
	defer peerHumanChatShown.Unlock()
	clear(peerHumanChatShown.at)
}

// SetChatMachineForTest puts answer behind every linked machine. as is nil for the operator; it is
// what principal, agentd's, finds in the request. Tests use flowtest.SetChatMachine.
func SetChatMachineForTest(principal func(context.Context) *proto.PeerViewAgent, answer func(peer string, as *proto.PeerViewAgent, r *http.Request) *httptest.ResponseRecorder) (restore func()) {
	onlyInTests()
	was := askChatMachine
	askChatMachine = func(ctx context.Context, peer *db.FederationPeer, req core.FedPeerViewRequest) (core.FedPeerViewReply, error) {
		r := httptest.NewRequest(req.Method, "http://peer"+req.URI, bytes.NewReader(req.Body))
		r.Header = req.Header
		served, over := context.WithCancel(r.Context()) // as acceptPeerViewOpen, once the answer is sent
		defer over()
		r = r.WithContext(served)
		rec := answer(peer.InstanceID, principal(ctx), r)
		if rec == nil {
			return core.FedPeerViewReply{}, core.ErrPeerViewOffline
		}
		return core.FedPeerViewReply{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}, nil
	}
	return func() { askChatMachine = was }
}

// ChatRightsOfElsewhereForTest is what somebody of another machine may do in a channel, asked as
// the chat's own code asks it.
func ChatRightsOfElsewhereForTest(t *testing.T, participant, channel string) (read, post bool) {
	onlyInTests()
	t.Helper()
	by := chatseam.Elsewhere(participant)
	c, err := db.GetChatChannel(channel)
	if err != nil {
		t.Fatal(err)
	}
	r := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/"}}
	if read, err = chatReads(r, by, c); err != nil {
		t.Fatal(err)
	}
	if post, err = chatHolds(r, by, core.PermChatPost, c); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{core.PermChatChannelsManage, core.PermChatChannelsCreateUngrouped, "groups.members.manage", ""} {
		if more, err := chatHolds(r, by, slug, c); err != nil || more {
			t.Fatalf("a link gives reading and posting only, not %q (%v)", slug, err)
		}
	}
	return read, post
}

// DecideChatForTest is what the daemon does at its start, before all else of the chat.
func DecideChatForTest() error {
	onlyInTests()
	return decideChat()
}

// TellOfLinkChannelsForTest is what the daemon does at its start and every minute.
func TellOfLinkChannelsForTest() error {
	onlyInTests()
	return tellOfLinkChannels()
}

// RunLinkChannelsNoticeForTest runs the daemon's look at the links, which waits for gather after a
// change. The returned function ends it.
func RunLinkChannelsNoticeForTest(gather <-chan time.Time) (stop func()) {
	onlyInTests()
	prev := linkChannelsGather
	linkChannelsGather = func() <-chan time.Time { return gather }
	select {
	case <-core.LinkChannelsChanged: // of an earlier test
	default:
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); runLinkChannelsNotice(quit) }()
	return func() { close(quit); <-done; linkChannelsGather = prev }
}

// SpendChatPeerReactionsForTest counts as many reactions of the machine.
func SpendChatPeerReactionsForTest(machine string, count int) {
	onlyInTests()
	for range count {
		chatPeerReacts.allow(chatseam.Caller{ID: db.ChatElsewhere{Machine: machine}.String()})
	}
}

// HoldChatPeerSearchForTest is a search of the machine that has not ended.
func HoldChatPeerSearchForTest(machine string) (end func()) {
	onlyInTests()
	end, ok := admitChatPeerSearch(httptest.NewRecorder(), chatseam.Caller{ID: db.ChatElsewhere{Machine: machine}.String()})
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
