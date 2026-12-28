package agentd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
)

// LinkCarriesForTest is what a link carries as the operator is told, and beside it whether it
// really lets mail and chat through: into the group here, or, for one that leads away, out of it
// for the operator.
func LinkCarriesForTest(t *testing.T, l *db.FederationGroupLink) (toldMail, toldChannels bool, why string, mail, channels bool) {
	onlyInTests()
	t.Helper()
	fail := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	told, err := linkCarries(l)
	fail(err)
	if l.Direction == "in" {
		mail, channels, err = linkIntoGroupLetsThrough(l)
		fail(err)
	} else {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		peer, err := db.GetFederationPeer(l.Peer)
		fail(err)
		mail = peer != nil && groupLinkSenderAllowed(r, "", *l)
		out, err := chatLinkToMachine(r, "", PermChatRead, l.Peer, l.RemoteGroupID)
		fail(err)
		channels = out != nil
	}
	return told.Messages, told.Channels, told.Why, mail, channels
}

// ShowFileLinksAtOnceForTest leaves out the wait before posts are shown with their links.
func ShowFileLinksAtOnceForTest() (restore func()) {
	onlyInTests()
	prev := showFileLinksAfter
	showFileLinksAfter = 0
	return func() { showFileLinksAfter = prev }
}

// FederationCatalogForTest is what this machine says of itself to a linked one.
func FederationCatalogForTest(peer string) (string, error) {
	onlyInTests()
	cat, err := buildFederationCatalog(peer)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(cat)
	return string(raw), err
}

// FederationPublicKeyForTest is the key behind FederationInstanceIDForTest.
func FederationPublicKeyForTest() []byte {
	onlyInTests()
	id, err := federationIdentity()
	if err != nil {
		panic(err)
	}
	return id.Pub
}

// ResetFederationForTest stops any running federation runtime and drops the
// cached instance identity, so the next scenario's HOME gets a fresh key.
func ResetFederationForTest() {
	onlyInTests()
	stopFederation()
	fedIdentityMu.Lock()
	fedIdentity = nil
	fedIdentityMu.Unlock()
}

// FederationInstanceIDForTest returns this daemon's federation instance id.
func FederationInstanceIDForTest() string {
	onlyInTests()
	id, err := federationIdentity()
	if err != nil {
		panic(err)
	}
	return id.ID()
}

// HoldFederationOutboxForTest runs fn while no outbox pass can run: it holds
// the lock flushOutbox takes for its whole pass. A fixture that seeds an
// outbox row and then settles it does both inside fn, so the loop never sees
// the row in between (a placeholder's junk sealed bytes would otherwise get it
// refused as corrupt first, and the settle would then match nothing).
func HoldFederationOutboxForTest(fn func()) {
	onlyInTests()
	rt := currentFederation()
	if rt == nil {
		fn()
		return
	}
	rt.outboxMu.Lock()
	defer rt.outboxMu.Unlock()
	fn()
}

// FlushFederationOutboxForTest runs one outbox pass now.
func FlushFederationOutboxForTest() {
	onlyInTests()
	if rt := currentFederation(); rt != nil {
		rt.flushOutbox(context.Background())
	}
}

// SetFederationPollIntervalForTest changes only polling cadence. Call before
// starting runtimes, and restore after stopping them; deadlines stay unchanged.
func SetFederationPollIntervalForTest(interval time.Duration) func() {
	onlyInTests()
	oldOutbox, oldSessions, oldCompletion := fedOutboxTick, fedSessionsTick, fedCompletionTick
	fedOutboxTick, fedSessionsTick, fedCompletionTick = interval, interval, interval
	return func() { fedOutboxTick, fedSessionsTick, fedCompletionTick = oldOutbox, oldSessions, oldCompletion }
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
