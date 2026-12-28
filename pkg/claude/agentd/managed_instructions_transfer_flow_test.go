package agentd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/skillbundle"
	"github.com/tofutools/tclaude/pkg/federation/bundletransfer"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/paf"
	"github.com/tofutools/tclaude/pkg/paf/legacy"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestManagedInstructionsImportApprovalAndReceiverRules(t *testing.T) {
	f := newFlow(t)
	f.HaveGroup("source")
	f.HaveGroup("receiver")
	sourceGroup, err := db.GetAgentGroupByName("source")
	require.NoError(t, err)
	receiverGroup, err := db.GetAgentGroupByName("receiver")
	require.NoError(t, err)
	bundle := skillbundle.Bundle{Format: skillbundle.Format, Name: "review", Files: []skillbundle.File{{Path: "SKILL.md", Data: []byte("Review fixture")}, {Path: "check.sh", Data: []byte("#!/bin/sh\nexit 0\n"), Executable: true}}}
	raw, err := json.Marshal(bundle)
	require.NoError(t, err)
	_, err = db.PutManagedInstruction(sourceGroup.ID, "skill", "review", raw, false)
	require.NoError(t, err)
	_, err = db.PutManagedInstruction(sourceGroup.ID, "rule", "operator", []byte("SOURCE RULE"), false)
	require.NoError(t, err)
	_, err = db.PutManagedInstruction(receiverGroup.ID, "rule", "operator", []byte("RECEIVER RULE"), false)
	require.NoError(t, err)
	source := f.AsHuman().Spawn("source", "worker")
	original, err := db.GetManagedInstructionLaunch(source.AgentID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(original.Root) })
	exported := profileReq(t, f, http.MethodGet, "/v1/agent-bundle/export?agent="+source.ConvID+"&format=paf", nil)
	require.Equal(t, 200, exported.Code, exported.Body.String())
	archive := append([]byte(nil), exported.Body.Bytes()...)
	query := url.Values{"group": {"receiver"}, "cwd": {testutil.CanonicalTempDir(t)}}
	call := func(human bool, caller string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/agent-bundle/import?"+query.Encode(), bytes.NewReader(archive))
		if human {
			request = agentd.AsHumanPeer(request)
		} else {
			request = agentd.AsAgentPeer(request, caller)
		}
		return testharness.Serve(f.Mux, request)
	}
	preview := call(true, "")
	require.Equal(t, 200, preview.Code, preview.Body.String())
	var view struct {
		ManagedInstructionDigest string `json:"managed_instruction_digest"`
		ApprovalRequired         bool   `json:"managed_script_approval_required"`
		Items                    []struct {
			CodeText map[string]string `json:"code_text"`
		} `json:"managed_instructions"`
	}
	require.NoError(t, json.Unmarshal(preview.Body.Bytes(), &view))
	require.True(t, view.ApprovalRequired)
	require.NotEmpty(t, view.ManagedInstructionDigest)
	require.Contains(t, preview.Body.String(), "check.sh")
	require.Contains(t, preview.Body.String(), "exit 0")
	query.Set("apply", "true")
	denied := call(true, "")
	require.Equal(t, 409, denied.Code, denied.Body.String())
	query.Set("approve_managed_scripts", "wrong-digest")
	require.Equal(t, 409, call(true, "").Code)
	query.Set("approve_managed_scripts", view.ManagedInstructionDigest)
	require.NoError(t, db.GrantAgentPermission(source.ConvID, agentd.PermAgentBundleImport, "human"))
	denied = call(false, source.ConvID)
	require.Equal(t, 403, denied.Code, denied.Body.String())
	applied := call(true, "")
	require.Equal(t, 200, applied.Code, applied.Body.String())
	var result struct {
		Spawn struct {
			AgentID string `json:"agent_id"`
			ConvID  string `json:"conv_id"`
		} `json:"spawn"`
	}
	require.NoError(t, json.Unmarshal(applied.Body.Bytes(), &result))
	id, err := db.AgentIDForConv(result.Spawn.ConvID)
	require.NoError(t, err)
	landed, err := db.GetManagedInstructionLaunch(id)
	require.NoError(t, err)
	require.NotNil(t, landed)
	t.Cleanup(func() { _ = os.RemoveAll(landed.Root) })
	require.NotEqual(t, original.Root, landed.Root)
	info, err := os.Stat(filepath.Join(landed.Root, "skills", "review", "check.sh"))
	require.NoError(t, err)
	require.NotZero(t, info.Mode()&0111)
	rows, err := db.FindSessionsByConvID(result.Spawn.ConvID)
	require.NoError(t, err)
	for _, row := range rows {
		f.MarkOffline(row.TmuxSession)
	}
	resumed := f.AsHuman().Resume(result.Spawn.ConvID)
	require.Equal(t, "resumed", resumed.Action, string(resumed.Raw))
	refreshed, err := db.GetManagedInstructionLaunch(id)
	require.NoError(t, err)
	require.NotNil(t, refreshed)
	t.Cleanup(func() { _ = os.RemoveAll(refreshed.Root) })
	require.Contains(t, refreshed.Body, "SOURCE RULE")
	require.Contains(t, refreshed.Body, "RECEIVER RULE")
	require.FileExists(t, filepath.Join(refreshed.Root, "skills", "review", "check.sh"))

	require.Contains(t, landed.Body, "SOURCE RULE")
	require.Contains(t, landed.Body, "RECEIVER RULE")
	receiverLibrary, err := db.ListManagedInstructions(receiverGroup.ID, "skill")
	require.NoError(t, err)
	require.Empty(t, receiverLibrary, "arrived skills must stay agent-local")
	require.NoDirExists(t, os.Getenv("HOME")+"/.claude/skills")
}

func TestManagedInstructionsPeerCapabilityRefusalAndExplicitOmission(t *testing.T) {
	fh := newFedHarness(t)
	f, peer := fh.F, fh.Peer
	f.HaveGroup("source")
	group, err := db.GetAgentGroupByName("source")
	require.NoError(t, err)
	_, err = db.PutManagedInstruction(group.ID, "rule", "operator", []byte("PEER CARRIED RULE"), false)
	require.NoError(t, err)
	source := f.AsHuman().Spawn("source", "worker")
	snapshot, err := db.GetManagedInstructionLaunch(source.AgentID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(snapshot.Root) })
	require.NoError(t, db.PutFederationCatalog(peer.Id.ID(), `{"paf_versions":["0.1"]}`, time.Now()))
	share := func(omit bool) *httptest.ResponseRecorder {
		return fedHuman(t, f, http.MethodPost, "/v1/federation/share-agent", map[string]any{"peer": "bob", "group": "destination", "agent": source.ConvID, "omit_managed_instructions": omit})
	}
	refused := share(false)
	require.Equal(t, http.StatusConflict, refused.Code, refused.Body.String())
	require.Contains(t, refused.Body.String(), "managed_instructions_unsupported")
	require.DirExists(t, snapshot.Root)
	require.Empty(t, peer.Envelopes(proto.KindBundleOffer))
	omitted := share(true)
	require.Equal(t, http.StatusOK, omitted.Code, omitted.Body.String())
	fedEventually(t, "explicitly omitted offer", func() bool { return len(peer.Envelopes(proto.KindBundleOffer)) == 1 })
	var descriptor bundletransfer.Descriptor
	require.NoError(t, peer.Envelopes(proto.KindBundleOffer)[0].DecodePayload(&descriptor))
	decoded, _, err := legacy.DecodeBundleBytes(descriptor.Inline, legacy.DecodeLimits{MaxBytes: 64 << 20}, "")
	require.NoError(t, err)
	defer decoded.Close()
	require.Empty(t, decoded.ManagedInstructions)
	require.NoError(t, db.PutFederationCatalog(peer.Id.ID(), `{"paf_versions":["0.1"],"managed_instructions":1}`, time.Now()))
	carried := share(false)
	require.Equal(t, http.StatusOK, carried.Code, carried.Body.String())
	fedEventually(t, "managed offer", func() bool { return len(peer.Envelopes(proto.KindBundleOffer)) == 2 })
	require.NoError(t, peer.Envelopes(proto.KindBundleOffer)[1].DecodePayload(&descriptor))
	decodedWithItems, _, err := legacy.DecodeBundleBytes(descriptor.Inline, legacy.DecodeLimits{MaxBytes: 64 << 20}, "")
	require.NoError(t, err)
	defer decodedWithItems.Close()
	require.Len(t, decodedWithItems.ManagedInstructions, 1)
	require.Equal(t, "PEER CARRIED RULE", string(decodedWithItems.ManagedInstructions[0].Content))
}

func TestManagedInstructionsIncomingOfferRequiresHumanScriptApproval(t *testing.T) {
	fh := newFedHarness(t)
	fh.F.HaveGroup("receiver")
	fedReceiveAgents(t, fh, "receiver")
	bundle := fedAgentBundle(t)
	// A quoted hook key must be treated as code even without a script asset.
	content, err := json.Marshal(skillbundle.Bundle{Format: skillbundle.Format, Name: "review", Files: []skillbundle.File{{Path: "SKILL.md", Data: []byte("---\nname: review\ndescription: Review\n\"hooks\": {}\n---\nReview carefully")}}})
	require.NoError(t, err)
	bundle.ManagedInstructions = []db.ManagedInstruction{{Kind: "skill", Name: "review", Content: content}}
	var archive bytes.Buffer
	require.NoError(t, legacy.WriteAgentBundle(bundle, &archive, legacy.WriteOptions{Producer: paf.Producer{Name: "test"}}))
	descriptor := bundletransfer.New(bundletransfer.Agent, archive.Bytes(), "Managed skill", time.Now().Add(time.Hour))
	descriptor.Group = "receiver"
	envelope := fh.Peer.Envelope(proto.KindBundleOffer, proto.Endpoint{}, descriptor)
	envelope.ID = descriptor.ID
	fh.Peer.Send(envelope)
	require.Equal(t, proto.AckAccepted, fedAckFor(t, fh.Peer, descriptor.ID).Status)
	path := "/v1/federation/bundle-offers/" + descriptor.ID + "/import"
	cwd := testutil.CanonicalTempDir(t)
	input := map[string]any{"cwd": cwd}
	preview := fedHuman(t, fh.F, http.MethodPost, path, input)
	require.Equal(t, 200, preview.Code, preview.Body.String())
	var view struct {
		Digest   string `json:"managed_instruction_digest"`
		Required bool   `json:"managed_script_approval_required"`
	}
	require.NoError(t, json.Unmarshal(preview.Body.Bytes(), &view))
	require.True(t, view.Required)
	input["apply"] = true
	denied := fedHuman(t, fh.F, http.MethodPost, path, input)
	require.Equal(t, 409, denied.Code, denied.Body.String())
	require.Contains(t, denied.Body.String(), "managed_script_approval_required")
	stored, err := db.GetFederationBundleOffer("in", fh.Peer.Id.ID(), descriptor.ID)
	require.NoError(t, err)
	require.Empty(t, stored.ImportAgent, "a consent refusal must leave the offer retryable")
	input["approve_managed_scripts"] = view.Digest
	applied := fedHuman(t, fh.F, http.MethodPost, path, input)
	require.Equal(t, 200, applied.Code, applied.Body.String())
	var result struct {
		Spawn struct {
			AgentID string `json:"agent_id"`
		} `json:"spawn"`
	}
	require.NoError(t, json.Unmarshal(applied.Body.Bytes(), &result))
	snapshot, err := db.GetManagedInstructionLaunch(result.Spawn.AgentID)
	require.NoError(t, err)
	require.NotNil(t, snapshot)
	t.Cleanup(func() { _ = os.RemoveAll(snapshot.Root) })
}
