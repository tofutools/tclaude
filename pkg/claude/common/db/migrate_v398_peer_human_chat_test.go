package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV397toV398_PeerHumanChat(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`DROP TRIGGER federation_peer_human_chat_restricted; DROP TRIGGER federation_peer_human_chat_gone; DROP TABLE federation_peer_human_chat; UPDATE schema_version SET version = 397`)
	require.NoError(t, err)
	require.NoError(t, TrustFederationPeer(FederationPeer{InstanceID: "inst-a", PubKey: []byte("a"), Label: "a", TrustLevel: FederationTrustUnrestricted}))
	require.NoError(t, migrateV397toV398(d))
	require.NoError(t, migrateV397toV398(d), "again")
	got, err := GetPeerHumanChat("inst-a")
	require.NoError(t, err)
	assert.Equal(t, PeerHumanChat{}, got, "nobody was told yet")
}

func TestPeerHumanChat_ToldAndOff(t *testing.T) {
	setupTestDB(t)
	trust := func(id, level string) {
		t.Helper()
		require.NoError(t, TrustFederationPeer(FederationPeer{InstanceID: id, PubKey: []byte(id), Label: id, TrustLevel: level}))
	}
	is := func(id string, told, off bool, why string) {
		t.Helper()
		got, err := GetPeerHumanChat(id)
		require.NoError(t, err)
		assert.Equal(t, PeerHumanChat{Told: told, Off: off}, got, why)
	}
	tell := func(want bool, peers ...string) {
		t.Helper()
		told, err := TellOfPeerHumanChat(peers, &HumanMessage{FromTitle: "Federation", Subject: "s", Body: "b"})
		require.NoError(t, err)
		assert.Equal(t, want, told)
	}
	trust("inst-a", FederationTrustUnrestricted)
	trust("inst-b", FederationTrustRestricted)
	tell(false, "inst-a", "inst-b")
	is("inst-a", false, false, "all or nothing: b has no full trust")
	tell(true, "inst-a")
	is("inst-a", true, false, "told")
	tell(false, "inst-a")
	messages, err := ListHumanMessagesPage(HumanMessageFilter{}, 0, 10)
	require.NoError(t, err)
	assert.Len(t, messages, 1, "a refused telling stores no message")

	trust("inst-a", FederationTrustRestricted)
	trust("inst-a", FederationTrustUnrestricted)
	is("inst-a", false, false, "full trust that came back is told of anew")
	tell(true, "inst-a")
	_, err = UntrustFederationPeer("inst-a")
	require.NoError(t, err)
	trust("inst-a", FederationTrustUnrestricted)
	is("inst-a", false, false, "so is a machine that was unlinked")

	require.NoError(t, SetPeerHumanChatOff("inst-a", true))
	is("inst-a", true, true, "off")
	trust("inst-a", FederationTrustRestricted)
	trust("inst-a", FederationTrustUnrestricted)
	is("inst-a", false, true, "off holds")
	tell(false, "inst-a")
	is("inst-a", false, true, "and is not told of")
	require.NoError(t, SetPeerHumanChatOff("inst-a", false))
	is("inst-a", true, false, "who opens it knows of it")
	require.NoError(t, SetPeerHumanChatOff("inst-b", false))
	trust("inst-b", FederationTrustUnrestricted)
	is("inst-b", false, false, "full trust that comes later is told of all the same")
}
