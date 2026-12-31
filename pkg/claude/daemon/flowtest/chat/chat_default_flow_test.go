package chat_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

const chatIsOn = "The chat is on now"

// chatSays is features.chat as it is stored, nil where it says nothing.
func chatSays(t *testing.T) *bool {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	if cfg.Features == nil {
		return nil
	}
	return cfg.Features.Chat
}

func sayChat(t *testing.T, on *bool) {
	t.Helper()
	_, err := config.Update(func(cfg *config.Config, err error) error {
		cfg.Features = &config.FeaturesConfig{Chat: on, GroupsRouteMap: true}
		return err
	})
	require.NoError(t, err)
}

// Scenario: the daemon starts. The chat is on where nobody ever decided about it, and an operator who
// has agents already gets one message. Whoever decided keeps what they chose, also from before "off"
// was written down.
func TestChatDefault_DecidedOnceAtTheStart(t *testing.T) {
	for name, tc := range map[string]struct {
		says         *bool
		used, agents bool
		on, told     bool
	}{
		"a new installation":               {on: true},
		"never touched, with agents":       {agents: true, on: true, told: true},
		"was on, and was switched off":     {used: true, agents: true},
		"off":                              {says: new(false), agents: true},
		"off, and nothing is left of it":   {says: new(false)},
		"on":                               {says: new(true), used: true, agents: true, on: true},
		"on, and it was not looked at yet": {says: new(true), agents: true, on: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := flowtest.NewFlow(t)
			g := f.HaveGroup("alpha")
			if tc.agents {
				f.HaveConvWithTitle(flowtest.ChatAnn, "ann")
				f.HaveMember("alpha", flowtest.ChatAnn)
			}
			if tc.used {
				_, err := db.ChatMainChannel(g.ID)
				require.NoError(t, err)
			}
			if tc.says != nil {
				sayChat(t, tc.says)
			}
			for range 2 { // and at the next start
				require.NoError(t, chat.DecideChatForTest())
				require.NotNil(t, chatSays(t))
				assert.Equal(t, tc.on, *chatSays(t))
			}
			told := messagesAbout(t, chatIsOn)
			if !tc.told {
				assert.Empty(t, told)
				return
			}
			require.Len(t, told, 1)
			assert.Contains(t, told[0], "Config > Chat")
			assert.Contains(t, told[0], "becomes a thread", "what changes for the operator")
			assert.NotContains(t, told[0], "linked", "there is no other machine")

			// Switched off by its new operator, it stays off.
			sayChat(t, new(false))
			require.NoError(t, chat.DecideChatForTest())
			assert.False(t, *chatSays(t))
			// Also when an older tclaude saves the config, which has no word for "off".
			sayChat(t, nil)
			require.NoError(t, chat.DecideChatForTest())
			assert.False(t, *chatSays(t))
			assert.Len(t, messagesAbout(t, chatIsOn), 1)
		})
	}
}

// The rest of the config stays, and where it cannot be read or written the chat stays off.
func TestChatDefault_WithoutAConfigItStaysOff(t *testing.T) {
	flowtest.NewFlow(t)
	sayChat(t, nil)
	require.NoError(t, chat.DecideChatForTest())
	cfg, err := config.Load()
	require.NoError(t, err)
	assert.True(t, cfg.ChatEnabled())
	assert.True(t, cfg.GroupsRouteMapEnabled(), "the other switches are as they were")

	require.NoError(t, os.WriteFile(config.ConfigPath(), []byte("{ not json"), 0o600))
	require.Error(t, chat.DecideChatForTest())
	raw, err := os.ReadFile(config.ConfigPath())
	require.NoError(t, err)
	assert.Equal(t, "{ not json", string(raw), "it is left for the operator to mend")
	cfg, _ = config.Load()
	assert.False(t, cfg.ChatEnabled())
}

// allStored is every row of the database, but for what the chat's coming on is meant to change.
func allStored(t *testing.T) map[string][]string {
	t.Helper()
	d, err := db.Open()
	require.NoError(t, err)
	texts := func(query string) (out []string) {
		rows, err := d.Query(query)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, rows.Err())
		return out
	}
	out := map[string][]string{}
	for _, table := range texts(`SELECT name FROM sqlite_master WHERE type = 'table' AND sql NOT LIKE '%VIRTUAL%' AND name NOT LIKE '%_fts%' AND name NOT LIKE 'sqlite_%'
		AND name NOT IN ('human_messages', 'dashboard_prefs', 'federation_peer_human_chat', 'federation_group_links') ORDER BY name`) {
		columns := texts(`SELECT 'quote("' || name || '")' FROM pragma_table_info('` + table + `')`)
		if got := texts(`SELECT ` + strings.Join(columns, " || ',' || ") + ` AS line FROM "` + table + `" ORDER BY line`); got != nil {
			out[table] = got
		}
	}
	require.NotEmpty(t, out["federation_peers"])
	return out
}

// Scenario: machines are linked already when the chat comes on by itself. They get nothing of it, and
// nobody is told that they do, until the operator opens it to them.
func TestChatDefault_LinkedMachinesSeeNothing(t *testing.T) {
	h := newHumanChatFlow(t)
	d, err := db.Open()
	require.NoError(t, err)
	// As it was before the chat was ever on.
	_, err = d.Exec(`DELETE FROM chat_channels`)
	require.NoError(t, err)
	_, err = d.Exec(`DELETE FROM federation_peer_human_chat`)
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_group_links SET channels_off = 0, channels_told = 0`)
	require.NoError(t, err)
	links, err := db.ListFederationGroupLinks(0)
	require.NoError(t, err)
	require.NotEmpty(t, links)
	before := len(messagesAbout(t, ""))
	sayChat(t, nil)
	// Deliver the link decision from setup before taking the snapshot. Otherwise
	// the outbox poller can change it from queued to sent during the comparison.
	agentd.FlushFederationOutboxForTest()
	stored := allStored(t)

	require.NoError(t, chat.DecideChatForTest())
	require.True(t, *chatSays(t))
	assert.Equal(t, stored, allStored(t), "what else goes over a link, and every right, is as it was")
	for _, l := range links {
		was := l
		l, err := db.GetFederationGroupLink(l.ID)
		require.NoError(t, err)
		assert.True(t, l.ChannelsOff)
		_, _, _, mail, _ := agentd.LinkCarriesForTest(t, l)
		assert.True(t, mail, "messages go on")
		was.ChannelsOff, was.ChannelsTold = true, true
		assert.Equal(t, was, *l)
	}
	tellOfLinks(t)
	h.tell()
	told := messagesAbout(t, "")[before:]
	require.Len(t, told, 1, "of the chat, and not of anything that is open to a machine")
	assert.Contains(t, told[0], "see nothing of it")
	for _, l := range links {
		assert.False(t, linkOpens(t, l.ID), l.Direction)
	}
	is, err := db.GetPeerHumanChat(h.fh.Peer.Id.ID())
	require.NoError(t, err)
	assert.True(t, is.Off)

	h.setOff(false)
	is, err = db.GetPeerHumanChat(h.fh.Peer.Id.ID())
	require.NoError(t, err)
	assert.Equal(t, db.PeerHumanChat{Told: true}, is, "the operator opens it")
}

// Scenario: the config can't be written at the first start. The chat stays off, and nobody is told that
// it is on. The next start settles it, and the machines that are linked still see nothing.
func TestChatDefault_WhenItCannotBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	fh := flowtest.NewFedHarness(t)
	fh.F.HaveGroup("web")
	out, in := flowtest.OpenTwoWayLink(t, fh, "web", nil)
	sayChat(t, nil)
	dir := filepath.Dir(config.ConfigPath())
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	require.Error(t, chat.DecideChatForTest())
	assert.Nil(t, chatSays(t))
	assert.Empty(t, messagesAbout(t, chatIsOn))

	require.NoError(t, os.Chmod(dir, 0o700))
	require.NoError(t, chat.DecideChatForTest())
	assert.True(t, *chatSays(t))
	require.Len(t, messagesAbout(t, chatIsOn), 1)
	assert.Contains(t, messagesAbout(t, chatIsOn)[0], "see nothing of it")
	assert.False(t, linkOpens(t, out.ID))
	assert.False(t, linkOpens(t, in.ID))
}

// Scenario: a link is proposed before the chat comes on by itself, and the other machine accepts it
// afterwards. Whoever proposed it knew nothing of the chat, so it carries messages only until they open it.
func TestChatDefault_ALinkThatIsAcceptedAfterwards(t *testing.T) {
	fh := flowtest.NewFedHarness(t)
	fh.F.HaveGroup("web")
	accept := flowtest.ProposeTwoWayLink(t, fh, "web", nil)
	sayChat(t, nil)
	require.NoError(t, chat.DecideChatForTest())
	require.True(t, *chatSays(t))

	out, in := accept()
	tellOfLinks(t)
	assert.Empty(t, messagesAbout(t, linksOpen))
	for _, id := range []string{out.ID, in.ID} {
		assert.False(t, linkOpens(t, id))
		l, err := db.GetFederationGroupLink(id)
		require.NoError(t, err)
		_, _, _, mail, _ := agentd.LinkCarriesForTest(t, l)
		assert.True(t, mail)
		off := false
		_, err = db.SetFederationGroupLinkFlags(id, nil, nil, &off)
		require.NoError(t, err)
		assert.True(t, linkOpens(t, id), "the operator opens it")
	}
}

// The chat comes on with many groups and agents: no agent is told of anything, and the first look at
// it is over soon.
func TestChatDefault_ManyGroupsAndNobodyWoken(t *testing.T) {
	f := flowtest.NewFlow(t)
	const groups = 300
	for i := range groups {
		f.HaveGroup(fmt.Sprintf("g%03d", i))
	}
	f.HaveConvWithTitle(flowtest.ChatAnn, "ann")
	f.HaveMember("g000", flowtest.ChatAnn)
	f.HaveAliveSession(flowtest.ChatAnn, "ann", "tmux-ann", f.TestCwd("ann"))

	started := time.Now()
	require.NoError(t, chat.DecideChatForTest())
	decided := time.Since(started)
	rec := testharness.Serve(f.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/chat/channels", nil)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	t.Logf("%d groups: decided in %s, first list after %s", groups, decided, time.Since(started))

	agentd.WaitForBackgroundForTest()
	assert.Empty(t, f.World.Tmux.Sent(), "nothing is typed at an agent")
	mails, err := db.ListAgentMessagesForConv(flowtest.ChatAnn, 10)
	require.NoError(t, err)
	assert.Empty(t, mails)
}
