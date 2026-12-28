package agentd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/client"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

func TestFederationIdentitySignedNoticeRebindsOnlyAfterWindow(t *testing.T) {
	fh := newFedHarness(t)
	_, err := config.Update(func(c *config.Config, e error) error {
		if e != nil {
			return e
		}
		c.Federation.IdentityRotationSeconds = 1
		return nil
	})
	require.NoError(t, err)
	next, err := proto.NewIdentity()
	require.NoError(t, err)
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: fh.Peer.Id.ID(), Slug: "node.read"}))
	r, err := proto.NewRotation(fh.Peer.Id, next, "", 1, time.Now(), time.Second)
	require.NoError(t, err)
	fh.Peer.Send(fh.Peer.Envelope(proto.KindIdentityRotation, proto.Endpoint{}, r))
	fedEventually(t, "rotation visible", func() bool {
		rec := fedHuman(t, fh.F, http.MethodGet, "/v1/federation/identity/rotations", nil)
		return rec.Code == 200 && strings.Contains(rec.Body.String(), "pending")
	})
	old, err := db.GetFederationPeer(fh.Peer.Id.ID())
	require.NoError(t, err)
	require.NotNil(t, old)
	fedEventually(t, "successor trusted", func() bool { p, _ := db.GetFederationPeer(next.ID()); return p != nil })
	grants, err := db.ListFederationPeerGrants(next.ID())
	require.NoError(t, err)
	require.Len(t, grants, 1)
	old, err = db.GetFederationPeer(fh.Peer.Id.ID())
	require.NoError(t, err)
	require.Nil(t, old)
	// The acceptance commits before its audit row is written, so the
	// successor can be trusted a moment before the audit shows it.
	fedEventually(t, "acceptance audited", func() bool {
		rec := fedHuman(t, fh.F, http.MethodGet, "/v1/federation/audit?peer="+next.ID(), nil)
		return rec.Code == 200 && strings.Contains(rec.Body.String(), "identity.accepted")
	})
}

func TestFederationIdentityOperatorOnlyPreviewAndLocalKeyLossRecovery(t *testing.T) {
	fh := newFedHarness(t)
	fh.F.HaveConvWithTitle("identity-reader", "reader")
	for _, path := range []string{"rotate", "recover-local", "recover", "revoke"} {
		rec := testharness.Serve(fh.F.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/federation/identity/"+path, map[string]any{}), "identity-reader"))
		require.Equal(t, 403, rec.Code, rec.Body.String())
	}
	old := fedStatus(t, fh.F).InstanceID
	rec := fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/rotate", map[string]any{})
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), old)
	require.Equal(t, old, fedStatus(t, fh.F).InstanceID, "preview must not rotate")
	// A previously known local identity must not silently become a new node
	// when the key disappears. Recovery is an explicit operator action.
	agentd.ResetFederationForTest()
	require.NoError(t, os.Remove(agentd.FederationKeyPath()))
	rec = fedHuman(t, fh.F, http.MethodGet, "/v1/federation/status", nil)
	require.NotEqual(t, 200, rec.Code)
	rec = fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/recover-local", map[string]any{})
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), old)
	rec = fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/recover-local", map[string]any{"apply": true})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "re_pair_required")
	status := fedStatus(t, fh.F)
	require.NotEqual(t, old, status.InstanceID)
	peer, err := db.GetFederationPeer(fh.Peer.Id.ID())
	require.NoError(t, err)
	require.NotNil(t, peer, "remote authority records remain for explicit re-pairing")
}

func TestFederationIdentityLocalRotationAndRetiredKeyRefusal(t *testing.T) {
	fh := newFedHarness(t)
	_, err := config.Update(func(c *config.Config, e error) error {
		if e != nil {
			return e
		}
		c.Federation.IdentityRotationSeconds = 1
		return nil
	})
	require.NoError(t, err)
	old := fedStatus(t, fh.F).InstanceID
	rec := fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/rotate", map[string]any{"apply": true})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	fedEventually(t, "new local identity", func() bool {
		r := fedHuman(t, fh.F, http.MethodGet, "/v1/federation/status", nil)
		var status fedStatusView
		return r.Code == 200 && json.Unmarshal(r.Body.Bytes(), &status) == nil && status.InstanceID != old
	})
	rec = fedHuman(t, fh.F, http.MethodGet, "/v1/federation/identity/rotations", nil)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"pending":false`)
}

func TestFederationIdentityRecoveryRequiresReplacementFingerprint(t *testing.T) {
	fh := newFedHarness(t)
	next, err := proto.NewIdentity()
	require.NoError(t, err)
	require.NoError(t, fh.Store.Admit(next.ID()))
	fh.Hub.RefreshPolicy()
	cl, err := client.New(client.Options{URL: fh.Url, Identity: next, Name: "replacement"})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go cl.Run(ctx)
	fedEventually(t, "replacement in directory", func() bool {
		for _, p := range fedStatus(t, fh.F).Peers {
			if p.InstanceID == next.ID() {
				return true
			}
		}
		return false
	})
	require.NoError(t, db.UpsertFederationPeerGrant(db.FederationPeerGrant{Peer: fh.Peer.Id.ID(), Slug: "config.offer"}))
	input := map[string]any{"old": "bob", "new": next.ID()}
	rec := fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/recover", input)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "config.offer")
	p, err := db.GetFederationPeer(next.ID())
	require.NoError(t, err)
	require.Nil(t, p)
	input["apply"] = true
	input["fingerprint"] = "wrong"
	rec = fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/recover", input)
	require.Equal(t, 400, rec.Code, rec.Body.String())
	input["fingerprint"] = proto.Fingerprint(next.Pub)
	rec = fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/recover", input)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	p, err = db.GetFederationPeer(next.ID())
	require.NoError(t, err)
	require.NotNil(t, p)
	require.Equal(t, "bob", p.Label)
	rec = fedHuman(t, fh.F, http.MethodPost, "/v1/federation/identity/revoke", map[string]any{"old": fh.Peer.Id.ID(), "apply": true})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	p, err = db.GetFederationPeer(next.ID())
	require.NoError(t, err)
	require.NotNil(t, p, "revoking retired predecessor must not roll successor back")
}

func TestFederationIdentityJobCapacityIncludesPredecessorReservation(t *testing.T) {
	fh := newFedHarness(t)
	fh.F.HaveGroup("team")
	fedJobRepo(t, fh)
	// Keep the connected peer as the successor; seed a predecessor's uncertain
	// worker before explicitly recovering its authority into that identity.
	_, err := db.UntrustFederationPeer(fh.Peer.Id.ID())
	require.NoError(t, err)
	old, err := proto.NewIdentity()
	require.NoError(t, err)
	require.NoError(t, db.TrustFederationPeer(db.FederationPeer{InstanceID: old.ID(), PubKey: old.Pub, Label: "bob"}))
	rec := fedHuman(t, fh.F, http.MethodPost, "/v1/federation/grants", map[string]any{"peer": "bob", "slug": agentd.PermJobsRun, "scope": "group=team", "spawn_policy": map[string]any{"max_live": 1}})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.NoError(t, db.InsertFederationJob(&db.FederationJob{ID: proto.NewEnvelopeID(), Direction: "in", Peer: old.ID(), State: "unknown", Request: json.RawMessage(`{}`), ExpiresAt: time.Now().Add(time.Hour)}))
	require.NoError(t, db.RebindFederationIdentity(old.ID(), fh.Peer.Id.ID(), fh.Peer.Id.Pub, time.Now()))
	q := proto.JobRequest{ID: proto.NewEnvelopeID(), Repo: "project", Ref: "main", Group: "team", Harness: "shell", Command: "echo should-not-run", Timeout: 10}
	env := fh.Peer.Envelope(proto.KindJobRequest, proto.Endpoint{}, q)
	env.From.Agent = ""
	fh.Peer.Send(env)
	job := fedWaitJob(t, fh, q.ID)
	require.Equal(t, "refused", job.State, string(job.Result))
	require.Contains(t, string(job.Result), "peer_capacity")
}
