package flowtest

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/client"
	"github.com/tofutools/tclaude/pkg/federation/hub"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/federation/stream"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type chatLinksPage struct {
	Posts []struct {
		ID        string          `json:"id"`
		Body      string          `json:"body"`
		Version   int64           `json:"version"`
		FileLinks []ShownFileLink `json:"file_links"`
	} `json:"posts"`
}

func (h *ChatFlow) LinksIn(conv, channel, more string) (out chatLinksPage) {
	h.T.Helper()
	agentd.WaitForBackgroundForTest()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/history?channel="+channel+more, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// LinkGroups lets the agents of one group message those of the other, one way.
func (h *ChatFlow) LinkGroups(from, to, mode string) (id int64) {
	h.T.Helper()
	a, err := db.GetAgentGroupByName(from)
	require.NoError(h.T, err)
	b, err := db.GetAgentGroupByName(to)
	require.NoError(h.T, err)
	id, err = db.InsertAgentGroupLink(a.ID, b.ID, mode, "", true)
	require.NoError(h.T, err)
	return id
}

// Links are the channels that the newest post leads this reader to, as text>address.
func (h *ChatFlow) Links(conv, channel string) []string {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/history?channel="+channel, nil)
	require.Equal(h.T, http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Posts []struct {
			Channels []agentwire.ChatLink `json:"channels"`
		} `json:"posts"`
	}
	testharness.DecodeJSON(h.T, rec, &page)
	require.NotEmpty(h.T, page.Posts)
	out := []string{}
	for _, l := range page.Posts[len(page.Posts)-1].Channels {
		out = append(out, l.Text+">"+l.Address)
	}
	return out
}

func MustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// FedPeer is a scripted remote instance speaking the real wire protocol.
type FedPeer struct {
	T   *testing.T
	Id  *proto.Identity
	Cl  *client.Client
	Mu  sync.Mutex
	Got []*proto.Envelope
	// news is closed when the next envelope comes.
	news chan struct{}
	// agentdPub is the local daemon's key as the hub directory reports it.
	AgentdID string
	// disconnect takes it off the hub for good.
	Disconnect func()
}

func (p *FedPeer) Envelopes(kind string) []*proto.Envelope {
	p.Mu.Lock()
	defer p.Mu.Unlock()
	var out []*proto.Envelope
	for _, e := range p.Got {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (p *FedPeer) Take(env *proto.Envelope) {
	p.Mu.Lock()
	defer p.Mu.Unlock()
	p.Got = append(p.Got, env)
	if p.news != nil {
		close(p.news)
		p.news = nil
	}
}

// awaitAnswer waits for the envelope of this kind that answers id.
func (p *FedPeer) awaitAnswer(kind, id string) *proto.Envelope {
	p.T.Helper()
	for {
		p.Mu.Lock()
		if p.news == nil {
			p.news = make(chan struct{})
		}
		news := p.news
		p.Mu.Unlock()
		for _, e := range p.Envelopes(kind) {
			if e.InReplyTo == id {
				return e
			}
		}
		AwaitEvent(p.T, news, "no "+kind+" came")
	}
}

// eventNeverComes only ends a test that waits for an event which never comes; nothing is measured
// by it.
const eventNeverComes = 30 * time.Second

func AwaitEvent(t *testing.T, event <-chan struct{}, why string) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(eventNeverComes):
		t.Fatal(why)
	}
}

func (p *FedPeer) Send(env *proto.Envelope) {
	p.T.Helper()
	key, ok := p.Cl.LookupKey(p.AgentdID)
	require.True(p.T, ok, "daemon key not in the peer's directory")
	s, err := proto.Seal(p.Id, env, ed25519.PublicKey(key))
	require.NoError(p.T, err)
	res, err := p.Cl.Send(context.Background(), p.AgentdID, s)
	require.NoError(p.T, err)
	require.Equal(p.T, proto.SendDelivered, res.Status, "peer send: %+v", res)
}

func (p *FedPeer) Envelope(kind string, to proto.Endpoint, payload any) *proto.Envelope {
	p.T.Helper()
	to.Instance = p.AgentdID
	env, err := proto.NewEnvelope(p.Id, kind, proto.Endpoint{Agent: "agt_bobremote0000000000000000", Name: "bob-agent"}, to, time.Hour, payload)
	require.NoError(p.T, err)
	return env
}

type FedHarness struct {
	F     *testharness.Flow
	Hub   *hub.Hub
	Store *hub.Store
	Url   string
	Peer  *FedPeer
}

func FedEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	FedEventuallyWithin(t, what, 10*time.Second, cond)
}

func FedEventuallyWithin(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func FedHuman(t *testing.T, f *testharness.Flow, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, method, path, body)))
}

type FedStatusView struct {
	InstanceID string `json:"instance_id"`
	Hub        *struct {
		State string `json:"state"`
	} `json:"hub"`
	Peers []struct {
		InstanceID string `json:"instance_id"`
		Trusted    bool   `json:"trusted"`
		Online     bool   `json:"online"`
	} `json:"peers"`
	Remote []struct {
		Label  string               `json:"label"`
		Groups []proto.CatalogGroup `json:"groups"`
	} `json:"remote"`
}

func FedStatus(t *testing.T, f *testharness.Flow) FedStatusView {
	t.Helper()
	rec := FedHuman(t, f, http.MethodGet, "/v1/federation/status", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var v FedStatusView
	testharness.DecodeJSON(t, rec, &v)
	return v
}

// NewFedHarness connects the flow's daemon and one scripted peer to an
// in-process hub, then has the operator trust the peer as "bob".
func NewFedHarness(t *testing.T) *FedHarness {
	f := NewFlow(t)
	agentd.ResetFederationForTest()
	t.Cleanup(agentd.ResetFederationForTest)

	st, err := hub.OpenStore(filepath.Join(t.TempDir(), "hub.sqlite"))
	require.NoError(t, err)
	h, err := hub.New(st, hub.Config{})
	require.NoError(t, err)
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { h.Close(); srv.Close(); _ = st.Close() })
	url := "ws" + strings.TrimPrefix(srv.URL, "http")

	localID := agentd.FederationInstanceIDForTest()
	require.NoError(t, st.Admit(localID))
	peerID, err := proto.NewIdentity()
	require.NoError(t, err)
	require.NoError(t, st.Admit(peerID.ID()))

	p := &FedPeer{T: t, Id: peerID, AgentdID: localID}
	cl, err := client.New(client.Options{
		URL: url, Identity: peerID, Name: "bob-laptop", MaxBackoff: 200 * time.Millisecond,
		OnDeliver: func(from string, s *proto.Sealed) {
			key, ok := p.Cl.LookupKey(from)
			if !ok {
				return
			}
			env, err := proto.Open(s, ed25519.PublicKey(key), peerID, time.Now())
			if err != nil {
				return
			}
			p.Take(env)
		},
	})
	require.NoError(t, err)
	p.Cl = cl
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { cl.Run(ctx); close(done) }()
	p.Disconnect = func() { cancel(); <-done }
	t.Cleanup(p.Disconnect)

	rec := FedHuman(t, f, http.MethodPost, "/v1/federation/config", map[string]any{"enabled": true, "hub_url": url, "name": "alice-box"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	fh := &FedHarness{F: f, Hub: h, Store: st, Url: url, Peer: p}
	fh.AwaitReachable()
	FedEventually(t, "peer sees daemon", func() bool { _, ok := cl.LookupKey(localID); return ok })

	rec = FedHuman(t, f, http.MethodPost, "/v1/federation/peers/trust", map[string]any{"instance": peerID.ID(), "label": "bob"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return fh
}

// AwaitReachable waits until the peer can send to the daemon, also after the
// daemon has connected anew. The status "connected" is too early for that: the
// hub welcomes a connection before it registers it, and until then answers that
// the daemon is offline. The peer's own list may still show the old connection.
// Only registered connections get the hub's directory, and the daemon forgets
// it with each connection, so the peer in it is proof.
func (h *FedHarness) AwaitReachable() {
	t := h.Peer.T
	t.Helper()
	FedEventually(t, "the hub has registered the daemon", func() bool {
		for _, pe := range FedStatus(t, h.F).Peers {
			if pe.InstanceID == h.Peer.Id.ID() && pe.Online {
				return true
			}
		}
		return false
	})
}

// FedAckFor waits for the daemon's ack of envelope id and returns it.
func FedAckFor(t *testing.T, p *FedPeer, id string) proto.AckPayload {
	t.Helper()
	var got proto.AckPayload
	FedEventually(t, "ack for "+id, func() bool {
		for _, a := range p.Envelopes(proto.KindAck) {
			if a.InReplyTo == id {
				return a.DecodePayload(&got) == nil
			}
		}
		return false
	})
	return got
}

type FedInboxRow struct {
	From     string `json:"from"`
	Instance string `json:"instance"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
}

func FedInbox(t *testing.T, f *testharness.Flow) []FedInboxRow {
	t.Helper()
	rec := FedHuman(t, f, http.MethodGet, "/v1/federation/inbox", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rows []FedInboxRow
	testharness.DecodeJSON(t, rec, &rows)
	return rows
}

type XlinkRow struct {
	ID          string `json:"id"`
	Peer        string `json:"peer"`
	Direction   string `json:"direction"`
	LocalState  string `json:"local_state"`
	RemoteState string `json:"remote_state"`
}

// GroupXLinks lists a group's links to other nodes as the operator sees them.
func GroupXLinks(t *testing.T, f *testharness.Flow, group string) map[string]XlinkRow {
	t.Helper()
	rec := FedHuman(t, f, http.MethodGet, "/v1/groups/"+group+"/links", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rows []XlinkRow
	testharness.DecodeJSON(t, rec, &rows)
	out := map[string]XlinkRow{}
	for _, r := range rows {
		if strings.HasPrefix(r.ID, "xlink_") {
			out[r.Direction] = r
		}
	}
	return out
}

func FedAckOf(t *testing.T, p *FedPeer, id string) proto.AckPayload {
	t.Helper()
	var out proto.AckPayload
	FedEventually(t, "ack for "+id, func() bool {
		for _, a := range p.Envelopes(proto.KindAck) {
			if a.InReplyTo == id {
				require.NoError(t, a.DecodePayload(&out))
				return true
			}
		}
		return false
	})
	return out
}

const LinkRemoteGroup = "grp_88888888888888888888888888888888"

// OpenTwoWayLink links group here with the peer's "counterslop" in both
// directions, the peer accepting everything, and returns the two edges.
func OpenTwoWayLink(t *testing.T, fh *FedHarness, group string, body map[string]any) (out, in XlinkRow) {
	t.Helper()
	return ProposeTwoWayLink(t, fh, group, body)()
}

// ProposeTwoWayLink is OpenTwoWayLink up to the other machine's answer, which accept gives.
func ProposeTwoWayLink(t *testing.T, fh *FedHarness, group string, body map[string]any) (accept func() (out, in XlinkRow)) {
	t.Helper()
	f, p := fh.F, fh.Peer
	SendProposalControl(p, proto.KindCatalog, proto.CatalogPayload{PeerProposals: true, Groups: []proto.CatalogGroup{{ID: LinkRemoteGroup, Name: "counterslop", Caps: []string{proto.CapGroupVisibility, proto.CapGroupLinkAccept}}}})
	FedEventually(t, "link capable catalog", func() bool {
		raw, _, _ := db.GetFederationCatalog(p.Id.ID())
		return strings.Contains(raw, LinkRemoteGroup)
	})
	req := map[string]any{"to_peer": "bob", "to_group_id": LinkRemoteGroup, "mode": db.LinkModeMembersToMembers, "bidir": true}
	for k, v := range body {
		req[k] = v
	}
	rec := FedHuman(t, f, http.MethodPost, "/v1/groups/"+group+"/links", req)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var proposal proto.PeerProposalPayload
	FedEventually(t, "two-way proposal at peer", func() bool {
		agentd.FlushFederationOutboxForTest()
		envs := p.Envelopes(proto.KindPeerProposal)
		if len(envs) == 0 {
			return false
		}
		require.NoError(t, envs[len(envs)-1].DecodePayload(&proposal))
		return true
	})
	return func() (out, in XlinkRow) {
		t.Helper()
		all, applied := []string{}, []string{}
		for _, item := range proposal.Items {
			all = append(all, item.ID)
			if item.Kind == proto.ProposalGroupLink {
				applied = append(applied, item.ID)
			}
		}
		decision := proto.PeerProposalDecisionPayload{ID: proposal.ID, Revision: 1, RevisionHash: ProposalDigest(t, proposal), Decision: "accept", ItemIDs: all, AppliedIDs: applied}
		id := SendProposalControl(p, proto.KindPeerProposalDecision, decision)
		require.Equal(t, proto.AckAccepted, FedAckOf(t, p, id).Status)
		FedEventually(t, "both directions active", func() bool {
			links := GroupXLinks(t, f, group)
			return links["out"].LocalState == "active" && links["out"].RemoteState == "active" &&
				links["in"].LocalState == "active" && links["in"].RemoteState == "active"
		})
		links := GroupXLinks(t, f, group)
		return links["out"], links["in"]
	}
}

func LinkChannelsOff(t *testing.T, id string) bool {
	t.Helper()
	l, err := db.GetFederationGroupLink(id)
	require.NoError(t, err)
	require.NotNil(t, l)
	return l.ChannelsOff
}

type XlinkFlags struct{ Members, Messaging string }

func GroupXLinkFlags(t *testing.T, f *testharness.Flow, group, id string) XlinkFlags {
	t.Helper()
	rec := FedHuman(t, f, http.MethodGet, "/v1/groups/"+group+"/links", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var rows []struct {
		ID               any   `json:"id"`
		MemberVisibility *bool `json:"member_visibility"`
		Messaging        *bool `json:"messaging"`
	}
	testharness.DecodeJSON(t, rec, &rows)
	onOff := func(v *bool) string {
		require.NotNil(t, v)
		if *v {
			return "on"
		}
		return "off"
	}
	for _, r := range rows {
		if r.ID == id {
			return XlinkFlags{onOff(r.MemberVisibility), onOff(r.Messaging)}
		}
	}
	t.Fatalf("link %s not listed", id)
	return XlinkFlags{}
}

type PeerViewWire struct {
	Method string      `json:"method"`
	URI    string      `json:"uri"`
	Status int         `json:"status"`
	Header http.Header `json:"header"`
	Body   []byte      `json:"body"`
}

func ReadPeerViewWire(t *testing.T, c *stream.Conn) PeerViewWire {
	t.Helper()
	require.NoError(t, c.SetDeadline(time.Now().Add(eventNeverComes)))
	var prefix [4]byte
	_, err := io.ReadFull(c, prefix[:])
	require.NoError(t, err)
	size := binary.BigEndian.Uint32(prefix[:])
	require.Less(t, size, uint32(12<<20))
	raw := make([]byte, size)
	_, err = io.ReadFull(c, raw)
	require.NoError(t, err)
	var out PeerViewWire
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func WritePeerViewWire(t *testing.T, c *stream.Conn, w PeerViewWire) {
	t.Helper()
	raw, err := json.Marshal(w)
	require.NoError(t, err)
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(raw)))
	_, err = c.Write(prefix[:])
	require.NoError(t, err)
	_, err = c.Write(raw)
	require.NoError(t, err)
}

func OpenInboundPeerView(t *testing.T, p *FedPeer) *stream.Conn {
	t.Helper()
	kp, err := stream.NewKeyPair()
	require.NoError(t, err)
	sid := proto.NewEnvelopeID()
	env := p.Envelope(proto.KindPeerViewOpen, proto.Endpoint{}, proto.PeerViewOpenPayload{Stream: sid, Key: kp.Pub})
	p.Send(env)
	var answer proto.PeerViewAnswerPayload
	require.NoError(t, p.awaitAnswer(proto.KindPeerViewAnswer, env.ID).DecodePayload(&answer))
	require.True(t, answer.OK, answer.Reason)
	return FedPeerStream(t, p, sid, kp, answer.Key, true)
}

func ProposalDigest(t *testing.T, p proto.PeerProposalPayload) string {
	t.Helper()
	b, err := json.Marshal(p)
	require.NoError(t, err)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func SendProposalControl(p *FedPeer, kind string, payload any) string {
	env := p.Envelope(kind, proto.Endpoint{}, payload)
	env.From.Agent = ""
	env.From.Name = "operator"
	p.Send(env)
	return env.ID
}

// FedPeerStream joins the hub stream sid from the scripted peer's side.
func FedPeerStream(t *testing.T, p *FedPeer, sid string, kp *stream.KeyPair, daemonKey []byte, initiator bool) *stream.Conn {
	t.Helper()
	keys, err := stream.DeriveKeys(kp, daemonKey, sid, initiator)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, err := p.Cl.DialStream(ctx, sid, p.AgentdID)
	require.NoError(t, err)
	c, err := stream.New(ws, keys)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func SetFedTrustLevel(t *testing.T, fh *FedHarness, level string) {
	t.Helper()
	rec := FedHuman(t, fh.F, http.MethodPost, "/v1/federation/peers/trust", map[string]any{
		"instance": "bob", "level": level, "confirm_fingerprint": proto.Fingerprint(fh.Peer.Id.Pub),
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

type SentFileLinks struct {
	ID        int64 `json:"id"`
	FileLinks *struct {
		Nonce string   `json:"nonce"`
		Paths []string `json:"paths"`
		Over  []string `json:"over"`
	} `json:"file_links"`
}

type ShownFileLink struct {
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Label       string `json:"label"`
	Path        string `json:"path"`
	SizeBytes   int64  `json:"size_bytes"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Video       bool   `json:"video"`
}
