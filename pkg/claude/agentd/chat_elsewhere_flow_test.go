package agentd_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

func linkedMachine(t *testing.T, label, name string) string {
	t.Helper()
	id, err := proto.NewIdentity()
	require.NoError(t, err)
	require.NoError(t, db.TrustFederationPeer(db.FederationPeer{InstanceID: id.ID(), PubKey: id.Pub, Label: label, Name: name}))
	return id.ID()
}

// "name@machine" is the one there, whatever anybody calls themselves, here or there.
func TestChatElsewhere_NamesMeanOneOnly(t *testing.T) {
	newChatFlow(t)
	laptop := linkedMachine(t, "laptop", "box")
	twin, other := linkedMachine(t, "", "box two"), linkedMachine(t, "", "Box-Two")
	gone, err := proto.NewIdentity()
	require.NoError(t, err)
	const id = "agt_1234567890abcdef"
	name := func(machine, agentID, called string) string {
		return agent.ElsewhereName(db.ChatElsewhere{Machine: machine, Agent: agentID}, called)
	}
	assert.Equal(t, "ann@laptop", name(laptop, id, "ann"))
	assert.Equal(t, "operator@laptop", name(laptop, "", "ann"))
	for _, called := range []string{"operator", "Operator", "the operator", "(operator)", "", "operator@laptop", "x@laptop"} {
		assert.Equal(t, "agt_12345678@laptop", name(laptop, id, called), "%q", called)
	}
	assert.Equal(t, "ann@box two ("+twin[:13]+")", name(twin, id, "ann"))
	assert.Equal(t, "ann@Box-Two ("+other[:13]+")", name(other, id, "ann"))
	nameless := linkedMachine(t, "", "")
	assert.Equal(t, "ann@"+nameless[:13], name(nameless, id, "ann"))
	assert.Equal(t, "ann@"+gone.ID()[:13], name(gone.ID(), id, "ann"), "a machine that is not linked")

	for _, called := range []string{"operator@laptop", "ann@laptop", "ann @ Laptop", "ann＠laptop", "ann@" + laptop, "operator@anywhere", "ann@box two"} {
		assert.True(t, agent.PassesForOperator(called), "%q", called)
	}
	for _, called := range []string{"ann", "laptop", "mail ann@example.com", "ann at laptop"} {
		assert.False(t, agent.PassesForOperator(called), "%q", called)
	}
}

// Whoever is on another machine is stored with it, also one with the id of an agent here. So
// what reaches, wakes or names somebody here has nothing for them. Step by step, as the chat
// opens to linked machines, this is what changes.
func TestChatElsewhere_IsNobodyHere(t *testing.T) {
	h := newChatFlow(t)
	laptop := linkedMachine(t, "laptop", "")
	ann, err := db.AgentIDForConv(chatAnn)
	require.NoError(t, err)
	bob, err := db.AgentIDForConv(chatBob)
	require.NoError(t, err)
	group, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	c, err := db.ChatMainChannel(group.ID)
	require.NoError(t, err)

	for who, called := range map[string]string{
		db.ChatElsewhere{Machine: laptop}.String():             "operator@laptop",
		db.ChatElsewhere{Machine: laptop, Agent: ann}.String(): "cat@laptop", // the id of Ann, who is here
	} {
		before := map[string]int{}
		for _, conv := range []string{chatAnn, chatBob} {
			got, err := db.ListAgentMessagesForConv(conv, 100)
			require.NoError(t, err)
			before[conv] = len(got)
		}
		root, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: who, AuthorName: "cat", Body: "from afar",
			Wakes: []db.ChatWake{{AgentID: bob, Conv: chatBob, Why: db.ChatWakeNamed}}})
		require.NoError(t, err)

		// Bob is told who wrote, and not that it was tclaude or the operator.
		mail, err := db.ListAgentMessagesForConv(chatBob, 100)
		require.NoError(t, err)
		require.Len(t, mail, before[chatBob]+1)
		m := mail[0]
		for _, other := range mail {
			if other.ID > m.ID {
				m = other
			}
		}
		assert.Contains(t, agentd.MessageNudgeTextForTest(m.ID), called)
		assert.False(t, db.IsOperatorAgentMessage(m.ID))
		out, _, rc := h.cli(chatBob, "status")
		assert.Equal(t, 0, rc)
		assert.Contains(t, out, called)

		_, err = db.SetChatReaction(root.ID, who, "cat", "👀", true)
		require.NoError(t, err)
		_, err = db.SetChatThreadDone(root.ID, who, true)
		require.NoError(t, err)
		_, err = db.SetChatThreadDone(root.ID, who, false)
		require.NoError(t, err)

		// An answer reaches nobody: the author is the only other one in the thread.
		rec := h.call("", http.MethodPost, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "an answer"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		got, err := db.ListAgentMessagesForConv(chatAnn, 100)
		require.NoError(t, err)
		assert.Len(t, got, before[chatAnn], "Ann has the same id as the author, and nothing else")

		for reader, conv := range map[string]string{"the operator": "", "Bob": chatBob} {
			rec := h.call(conv, http.MethodGet, "/v1/chat/history?channel="+c.ID, nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var page struct {
				Posts []struct {
					ID         string `json:"id"`
					Author     string `json:"author"`
					AuthorName string `json:"author_name"`
					Reactions  []struct {
						Who []struct{ ID, Name string } `json:"who"`
					} `json:"reactions"`
				} `json:"posts"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
			found := false
			for _, p := range page.Posts {
				if p.ID != root.ID {
					continue
				}
				found = true
				assert.Equal(t, who, p.Author, reader)
				assert.Equal(t, called, p.AuthorName, reader)
				require.Len(t, p.Reactions, 1)
				assert.Equal(t, called, p.Reactions[0].Who[0].Name, reader)
			}
			assert.True(t, found, reader)
		}

		// To confirm something is for somebody here.
		assert.Equal(t, "bob to operator", h.change(chatBob, root.ID, map[string]any{"propose": true}))
	}
}

// A file that has posts from a third machine: whoever wrote them becomes somebody new here, not
// the agent with that id, and nobody of a linked machine.
func TestChatElsewhere_InAnImportedFile(t *testing.T) {
	h, _ := newTeamFlow(t)
	ann := chatAgentID(t, teamAnn)
	group, err := db.GetAgentGroupByName("team")
	require.NoError(t, err)
	c, err := db.ChatMainChannel(group.ID)
	require.NoError(t, err)
	who := db.ChatElsewhere{Machine: linkedMachine(t, "laptop", ""), Agent: ann}.String()
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: who, AuthorName: "cat", Body: "from afar"})
	require.NoError(t, err)
	res := importArchiveOK(t, h.f, h.export("", "format=zip").Body.Bytes(), h.f.TestCwd("copy"), "copy")
	posts := h.teamPosts("", "ch:copy/main")
	last := posts[len(posts)-1]
	assert.Equal(t, "from afar", last.Body)
	assert.Equal(t, "cat", last.AuthorName)
	assert.True(t, strings.HasPrefix(last.Author, "agt_"), last.Author)
	assert.NotContains(t, []string{ann, chatAgentID(t, res.ConvRemaps[teamAnn])}, last.Author)
}

// Where a notice has to cut a name, the machine stays.
func TestChatElsewhere_ALongNameKeepsItsMachine(t *testing.T) {
	assert.Equal(t, "a-very-long-agent-nam…@laptop", agentd.NoticeNameForTest("a-very-long-agent-name-that-goes-on@laptop", 29))
	assert.Equal(t, "ann@laptop", agentd.NoticeNameForTest("ann@laptop", 29))
	assert.Equal(t, "a-very-long-agent-name-that-…", agentd.NoticeNameForTest("a-very-long-agent-name-that-goes-on", 29))
}
