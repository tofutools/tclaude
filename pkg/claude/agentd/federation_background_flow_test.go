package agentd_test

import (
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// What federation starts and leaves running uses the database, so the end of
// a test has to wait for it before its folder is deleted. It waits for what
// goBackground started. Each test here holds such a goroutine where it can't
// go on, and reads from its stack who started it.

// requireHeldInBackground waits for a goroutine whose stack names all of
// marks, and requires that goBackground started it.
func requireHeldInBackground(t *testing.T, marks ...string) {
	t.Helper()
	var held string
	fedEventually(t, "a goroutine in "+strings.Join(marks, ", "), func() bool {
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		for n == len(buf) {
			buf = make([]byte, 2*len(buf))
			n = runtime.Stack(buf, true)
		}
	next:
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			for _, mark := range marks {
				if !strings.Contains(stack, mark) {
					continue next
				}
			}
			held = stack
			return true
		}
		return false
	})
	require.Contains(t, held, "core.GoBackground", "the end of a test does not wait for this goroutine")
}

func TestFederation_CatalogRequestAfterEnrollmentIsBackgroundWork(t *testing.T) {
	fh := newFedHarness(t)
	in, tok := fedEnrollPreviewed(t, fh, db.FederationTrustRestricted)
	in["confirm_fingerprint"], in["unrestricted"] = proto.Fingerprint(fh.Peer.Id.Pub), true

	hold := make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(agentd.SetControlSendHookForTest(func(kind string) {
		if kind == proto.KindCatalogReq {
			<-hold
		}
	}))
	t.Cleanup(release)

	rec := fedEnrollAnswered(t, fh, "/v1/federation/become-node", in, tok)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	requireHeldInBackground(t, "sendControl", "handleFederationEnroll")
}

func TestFederation_AwayForwardingIsBackgroundWork(t *testing.T) {
	fh := newFedHarness(t)
	release := sync.OnceFunc(agentd.HoldPendingApprovalsForTest())
	t.Cleanup(release)

	rec := fedHuman(t, fh.F, http.MethodPost, "/v1/federation/away", map[string]any{"cover": "bob"})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	requireHeldInBackground(t, "forwardPendingAwayApprovals")
}

func TestFederation_ReloadAfterPeerRotationIsBackgroundWork(t *testing.T) {
	fh := newFedHarness(t)
	next, err := proto.NewIdentity()
	require.NoError(t, err)
	issued := time.Now().Add(-time.Minute)
	rotation, err := proto.NewRotation(fh.Peer.Id, next, "", 1, issued, time.Second)
	require.NoError(t, err)

	release := sync.OnceFunc(agentd.HoldFederationLifecycleForTest())
	t.Cleanup(release)
	_, err = db.ObserveFederationRotation(rotation, issued, time.Second)
	require.NoError(t, err)
	requireHeldInBackground(t, "reloadFederationAfterRotation")
}
