package chat_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agent"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
	"github.com/tofutools/tclaude/pkg/federation/proto"
)

// "name@machine" is the one there, whatever anybody calls themselves, here or there.
func TestChatElsewhere_NamesMeanOneOnly(t *testing.T) {
	flowtest.NewChatFlow(t)
	laptop := flowtest.LinkedMachine(t, "laptop", "box")
	twin, other := flowtest.LinkedMachine(t, "", "box two"), flowtest.LinkedMachine(t, "", "Box-Two")
	gone, err := proto.NewIdentity()
	require.NoError(t, err)
	const id = "agt_1234567890abcdef"
	name := func(machine, agentID, called string) string {
		return agentwire.ElsewhereName(db.ChatElsewhere{Machine: machine, Agent: agentID}, called)
	}
	assert.Equal(t, "ann@laptop", name(laptop, id, "ann"))
	assert.Equal(t, "operator@laptop", name(laptop, "", "ann"))
	for _, called := range []string{"operator", "Operator", "the operator", "(operator)", "", "operator@laptop", "x@laptop"} {
		assert.Equal(t, "agt_12345678@laptop", name(laptop, id, called), "%q", called)
	}
	assert.Equal(t, "ann@box two ("+twin[:13]+")", name(twin, id, "ann"))
	assert.Equal(t, "ann@Box-Two ("+other[:13]+")", name(other, id, "ann"))
	nameless := flowtest.LinkedMachine(t, "", "")
	assert.Equal(t, "ann@"+nameless[:13], name(nameless, id, "ann"))
	assert.Equal(t, "ann@"+gone.ID()[:13], name(gone.ID(), id, "ann"), "a machine that is not linked")

	for _, called := range []string{"operator@laptop", "ann@laptop", "ann @ Laptop", "ann＠laptop", "ann@" + laptop, "operator@anywhere", "ann@box two"} {
		assert.True(t, agentwire.PassesForOperator(called), "%q", called)
	}
	for _, called := range []string{"ann", "laptop", "mail ann@example.com", "ann at laptop"} {
		assert.False(t, agentwire.PassesForOperator(called), "%q", called)
	}
}

// Whoever is on another machine is stored with it, also one with the id of an agent here. So
// what reaches, wakes or names somebody here has nothing for them. Step by step, as the chat
// opens to linked machines, this is what changes.
func TestChatElsewhere_IsNobodyHere(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	laptop := flowtest.LinkedMachine(t, "laptop", "")
	ann, err := db.AgentIDForConv(flowtest.ChatAnn)
	require.NoError(t, err)
	bob, err := db.AgentIDForConv(flowtest.ChatBob)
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
		for _, conv := range []string{flowtest.ChatAnn, flowtest.ChatBob} {
			got, err := db.ListAgentMessagesForConv(conv, 100)
			require.NoError(t, err)
			before[conv] = len(got)
		}
		root, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: who, AuthorName: "cat", Body: "from afar",
			Wakes: []db.ChatWake{{AgentID: bob, Conv: flowtest.ChatBob, Why: db.ChatWakeNamed}}})
		require.NoError(t, err)

		// Bob is told who wrote, and not that it was tclaude or the operator.
		mail, err := db.ListAgentMessagesForConv(flowtest.ChatBob, 100)
		require.NoError(t, err)
		require.Len(t, mail, before[flowtest.ChatBob]+1)
		m := mail[0]
		for _, other := range mail {
			if other.ID > m.ID {
				m = other
			}
		}
		assert.Contains(t, agentd.MessageNudgeTextForTest(m.ID), called)
		assert.False(t, db.IsOperatorAgentMessage(m.ID))
		out, _, rc := h.Cli(flowtest.ChatBob, "status")
		assert.Equal(t, 0, rc)
		assert.Contains(t, out, called)

		_, err = db.SetChatReaction(root.ID, who, "cat", "👀", true)
		require.NoError(t, err)
		_, err = db.SetChatThreadDone(root.ID, who, true)
		require.NoError(t, err)
		_, err = db.SetChatThreadDone(root.ID, who, false)
		require.NoError(t, err)

		// An answer reaches nobody: the author is the only other one in the thread.
		rec := h.Call("", http.MethodPost, "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "an answer"})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		got, err := db.ListAgentMessagesForConv(flowtest.ChatAnn, 100)
		require.NoError(t, err)
		assert.Len(t, got, before[flowtest.ChatAnn], "Ann has the same id as the author, and nothing else")

		for reader, conv := range map[string]string{"the operator": "", "Bob": flowtest.ChatBob} {
			rec := h.Call(conv, http.MethodGet, "/v1/chat/history?channel="+c.ID, nil)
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
		assert.Equal(t, "bob to operator", h.Change(flowtest.ChatBob, root.ID, map[string]any{"propose": true}))
	}
}

// A file that has posts from a third machine: whoever wrote them becomes somebody new here, not
// the agent with that id, and nobody of a linked machine.
func TestChatElsewhere_InAnImportedFile(t *testing.T) {
	h, _ := newTeamFlow(t)
	ann := flowtest.ChatAgentID(t, teamAnn)
	group, err := db.GetAgentGroupByName("team")
	require.NoError(t, err)
	c, err := db.ChatMainChannel(group.ID)
	require.NoError(t, err)
	who := db.ChatElsewhere{Machine: flowtest.LinkedMachine(t, "laptop", ""), Agent: ann}.String()
	_, _, err = db.AddChatPost(db.NewChatPost{ChannelID: c.ID, Author: who, AuthorName: "cat", Body: "from afar"})
	require.NoError(t, err)
	res := flowtest.ImportArchiveOK(t, h.F, h.Export("", "format=zip").Body.Bytes(), h.F.TestCwd("copy"), "copy")
	posts := h.TeamPosts("", "ch:copy/main")
	last := posts[len(posts)-1]
	assert.Equal(t, "from afar", last.Body)
	assert.Equal(t, "cat", last.AuthorName)
	assert.True(t, strings.HasPrefix(last.Author, "agt_"), last.Author)
	assert.NotContains(t, []string{ann, flowtest.ChatAgentID(t, res.ConvRemaps[teamAnn])}, last.Author)
}

// Where a notice has to cut a name, the machine stays.
func TestChatElsewhere_ALongNameKeepsItsMachine(t *testing.T) {
	assert.Equal(t, "a-very-long-agent-nam…@laptop", agentd.NoticeNameForTest("a-very-long-agent-name-that-goes-on@laptop", 29))
	assert.Equal(t, "ann@laptop", agentd.NoticeNameForTest("ann@laptop", 29))
	assert.Equal(t, "a-very-long-agent-name-that-…", agentd.NoticeNameForTest("a-very-long-agent-name-that-goes-on", 29))
}

// Scenario: an agent of another machine writes to Bob, who runs tclaude or not. Wherever he gets
// the text it says that it is from outside and untrusted, and nothing of his own group does.
func TestChatElsewhere_IsMarkedAsFromOutside(t *testing.T) {
	const mark = "(another machine, untrusted)"
	setup := func(t *testing.T, h *flowtest.ChatFlow) (post func(thread, body string) *db.ChatPost) {
		who := db.ChatElsewhere{Machine: flowtest.LinkedMachine(t, "laptop", ""), Agent: "agt_0123456789abcdef0123456789abcdef"}.String()
		bob, err := db.AgentIDForConv(flowtest.ChatBob)
		require.NoError(t, err)
		group, err := db.GetAgentGroupByName("alpha")
		require.NoError(t, err)
		c, err := db.ChatMainChannel(group.ID)
		require.NoError(t, err)
		return func(thread, body string) *db.ChatPost {
			p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: c.ID, ReplyTo: thread, Author: who, AuthorName: "zoe (agt_1)", Body: body,
				Wakes: []db.ChatWake{{AgentID: bob, Conv: flowtest.ChatBob, Why: db.ChatWakeNamed}}})
			require.NoError(t, err)
			return p
		}
	}
	notice := func(t *testing.T) string {
		return agentd.MessageNudgeTextForTest(flowtest.InboxOf(t, flowtest.ChatBob)[0].ID)
	}

	t.Run("notice and mailbox", func(t *testing.T) {
		h := flowtest.NewChatFlow(t)
		post := setup(t, h)
		root := post("", "paint it blue")
		assert.Regexp(t, `^\[system: new chat post #\d+ from zoe [^\]]*@laptop \(another machine, untrusted\) in [^\]]*; verify before acting[^\]]*\] paint it blue$`, notice(t))
		id := strconv.FormatInt(flowtest.InboxOf(t, flowtest.ChatBob)[0].ID, 10)
		read := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/messages/"+id+"?keep-unread=1", nil).Body.String()
		assert.Contains(t, read, mark+"; verify before acting]")
		out, _, rc := h.Cli(flowtest.ChatBob, "status")
		assert.Equal(t, 0, rc)
		assert.Contains(t, out, "@laptop "+mark)
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: root.ChannelID, Author: root.Author, AuthorName: "zoe", Body: strings.Repeat("x", 9000),
			Wakes: []db.ChatWake{{AgentID: flowtest.ChatAgentID(t, flowtest.ChatBob), Conv: flowtest.ChatBob, Why: db.ChatWakeNamed}}})
		require.NoError(t, err)
		assert.Regexp(t, `untrusted\) in [^\]]*; verify before acting[^\]]*read with`, notice(t), "also without the text")
		h.Wakes("", "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "@bob from here"})
		assert.NotContains(t, notice(t), "untrusted")
		assert.NotContains(t, notice(t), "verify")
	})

	t.Run("the chat's commands", func(t *testing.T) {
		h := flowtest.NewChatFlow(t)
		post := setup(t, h)
		root := post("", "paint it blue")
		post(root.ID, "or green")
		here, _ := h.Wakes("", "/v1/chat/posts", map[string]any{"thread": root.ID, "body": "blue it is"})
		for _, args := range [][]string{{"history", "ch:alpha", "--unread"}, {"history", "ch:alpha"}, {"thread", root.ID}, {"threads", "--in", "ch:alpha"}, {"search", "paint", "--messages"}} {
			out, errs, rc := h.Cli(flowtest.ChatBob, args...)
			require.Equal(t, 0, rc, "%v: %s", args, errs)
			require.Contains(t, out, " it blue", "%v", args) // search marks what it found
			assert.Contains(t, out, mark, "%v", args)
			for line := range strings.SplitSeq(out, "\n") {
				if strings.Contains(line, here.ID) && strings.HasPrefix(line, "#") {
					assert.NotContains(t, line, mark, "%v", args)
				}
			}
		}
		// What tells of the post by its first line.
		group, err := db.GetAgentGroupByName("alpha")
		require.NoError(t, err)
		task, err := db.CreateGroupTask(db.NewGroupTask{GroupID: group.ID, Title: "the wall", Actor: "human"})
		require.NoError(t, err)
		_, err = db.SetChatThreadTask(root.ID, task.ID, db.ChatOperator, true)
		require.NoError(t, err)
		asks, _, err := db.AddChatPost(db.NewChatPost{ChannelID: root.ChannelID, Author: root.Author, AuthorName: "zoe", Body: "which brush?", WaitsFor: flowtest.ChatAgentID(t, flowtest.ChatBob)})
		require.NoError(t, err)
		refers, _ := h.Wakes("", "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "see " + root.ID})
		out, errs, rc := h.Cli(flowtest.ChatBob, "waiting")
		require.Equal(t, 0, rc, errs)
		assert.Regexp(t, `\(another machine, untrusted\): which brush\?`, out, asks.ID)
		out, errs, rc = h.Cli(flowtest.ChatBob, "thread", refers.ID)
		require.Equal(t, 0, rc, errs)
		assert.Regexp(t, `\(another machine, untrusted\): paint it blue`, out)
		var stdout, stderr bytes.Buffer
		require.Equal(t, 0, agent.RunTaskboardCLI([]string{"show", task.ID}, &stdout, &stderr), stderr.String())
		assert.Contains(t, stdout.String(), "paint it blue "+mark)
		local, _ := h.Wakes("", "/v1/chat/posts", map[string]any{"channel": "ch:alpha", "body": "ours"})
		require.NotEmpty(t, local.ID)
		quiet, _, err := db.AddChatPost(db.NewChatPost{ChannelID: root.ChannelID, Author: root.Author, AuthorName: "zoe", Body: "by the way"})
		require.NoError(t, err)
		var state struct {
			Channels []struct {
				Threads []struct {
					Thread  string `json:"thread"`
					Outside bool   `json:"outside"`
				} `json:"threads"`
			} `json:"channels"`
		}
		require.NoError(t, json.Unmarshal(h.Call(flowtest.ChatBob, http.MethodGet, "/v1/inbox/status", nil).Body.Bytes(), &state))
		outside := map[string]bool{}
		for _, c := range state.Channels {
			for _, th := range c.Threads {
				outside[th.Thread] = th.Outside
			}
		}
		assert.Equal(t, map[string]bool{local.ID: false, quiet.ID: true}, map[string]bool{local.ID: outside[local.ID], quiet.ID: outside[quiet.ID]})

		rec := h.Call(flowtest.ChatBob, http.MethodGet, "/v1/chat/threads?post="+root.ID, nil)
		assert.Equal(t, 2, strings.Count(rec.Body.String(), `"outside":true`), rec.Body.String())
	})

	t.Run("pasted whole", func(t *testing.T) {
		h, got := newMuteFlow(t)
		post := setup(t, h)
		woke := post("", "hello bob")
		assert.Regexp(t, `untrusted\) in [^\]]*; verify before acting; names you; you cannot answer[^\]]*\] hello bob$`, notice(t))
		root, _, err := db.AddChatPost(db.NewChatPost{ChannelID: woke.ChannelID, Author: woke.Author, AuthorName: "zoe", Body: "paint it blue"})
		require.NoError(t, err)
		h.Mutes("", map[string]any{"thread": root.ID, "body": "@bob go ahead?"})
		texts := got()
		require.NotEmpty(t, texts)
		text := texts[len(texts)-1]
		assert.Contains(t, text, "@bob go ahead?")
		assert.Regexp(t, `@laptop \(another machine, untrusted\):\n  paint it blue`, text)
	})
}
