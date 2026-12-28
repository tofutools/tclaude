package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/flowtest"
)

// Scenario: a channel is read by number, by time and around a post, and each page says
// what is before and after it.
func TestChatPage_NumbersTimesAndAround(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	d, err := db.Open()
	require.NoError(t, err)
	now := time.Now().UTC()
	ids := map[int]string{}
	for i := 1; i <= 10; i++ {
		p := h.Say(flowtest.ChatBob, fmt.Sprintf("post %d", i))
		ids[i] = p.ID
		// One each hour, the last an hour ago.
		_, err = d.Exec(`UPDATE chat_posts SET created_at = ? WHERE id = ?`, now.Add(-time.Duration(11-i)*time.Hour).UnixNano(), p.ID)
		require.NoError(t, err)
	}
	ago := func(hours float64) string {
		return url.QueryEscape(now.Add(-time.Duration(hours * float64(time.Hour))).Format(time.RFC3339Nano))
	}
	for query, want := range map[string]string{
		"limit=3":                                  "+8 9 10",
		"limit=3&before=4":                         "1 2 3+",
		"limit=3&after=4":                          "+5 6 7+",
		"after=2&before=5":                         "+3 4+",
		"since=" + ago(3.5):                        "+8 9 10",
		"limit=2&since=" + ago(3.5):                "+8 9+",
		"limit=2&until=" + ago(3.5):                "+6 7+",
		"since=" + ago(5.5) + "&until=" + ago(3.5): "+6 7+",
		"since=" + ago(5.5) + "&before=8":          "+6 7+",
		"since=" + ago(0.5):                        "+",
		"until=" + ago(20):                         "+",
		"limit=5&around=5":                         "+3 4 5 6 7+",
		"limit=5&around=" + ids[1]:                 "1 2 3+",
		"limit=1&around=" + ids[10]:                "+10",
		"max_chars=15":                             "+9 10",
		"max_chars=15&after=0":                     "1 2+",
		"limit=9&around=5&max_chars=20":            "+4 5 6+",
	} {
		v := h.Page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:alpha&"+query)
		if want == "+" {
			// Nothing in the range, but there is something beside it.
			assert.Empty(t, v.Posts, query)
			assert.True(t, v.Older || v.Newer, query)
			continue
		}
		assert.Equal(t, want, v.String(), query)
		assert.Equal(t, []int64{1, 10}, []int64{v.FirstSeq, v.LastSeq}, query)
		assert.Equal(t, strings.Contains(query, "around"), v.More == nil, query)
	}
	for _, bad := range []string{"around=5&before=3", "unread=1&after=1", "since=yesterday", "changed_after=1&since=" + ago(1), "max_chars=-1"} {
		assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha&"+bad, nil).Code, bad)
	}
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/history?channel=ch:alpha&around=po_000000000000", nil).Code)
}

// Scenario: a page from the middle does not make what lies before it read, and the
// operator's pages mark nothing at all.
func TestChatPage_MarksOnlyWhatWasShown(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	for i := 1; i <= 6; i++ {
		h.Say(flowtest.ChatBob, fmt.Sprintf("post %d", i))
	}
	main := func(conv string) int64 {
		for _, u := range h.NewFor(conv) {
			return u.ReadSeq
		}
		return -1
	}
	for _, query := range []string{"around=4&limit=1", "after=3&limit=2", "before=3", "since=" + url.QueryEscape(time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))} {
		h.Page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:alpha&"+query)
		assert.Zero(t, main(flowtest.ChatAnn), query)
	}
	h.Page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:alpha&after=0&limit=2")
	assert.EqualValues(t, 2, main(flowtest.ChatAnn))
	h.Page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:alpha&after=2&limit=2")
	assert.EqualValues(t, 4, main(flowtest.ChatAnn), "it goes on where she was")

	before := h.Unread("ch:alpha/main")
	for _, path := range []string{"history?channel=ch:alpha", "history?channel=ch:alpha&unread=1", "history?channel=ch:alpha&around=2", "history?channel=ch:alpha&after=0", "catch-up"} {
		h.Call("", http.MethodGet, "/v1/chat/"+path, nil)
		assert.Equal(t, before, h.Unread("ch:alpha/main"), path)
	}
}

// Scenario: an agent catches up on everything with one command, a few posts at a time,
// and a thread that it was named in late says so.
func TestChatCatchUp(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatBob, "a long thread")
	for i := range 12 {
		h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": fmt.Sprintf("answer %d", i)})
	}
	h.Page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:alpha")
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "@ann your turn"})
	h.Say(flowtest.ChatBob, "in the channel")
	h.MustPost(flowtest.ChatBob, "dm:ann", "just you")

	out, errs, rc := h.Cli(flowtest.ChatAnn, "history", "--unread", "-n", "2")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "@ann your turn")
	assert.Contains(t, out, "  in thread "+root.ID)
	assert.Contains(t, out, root.ID+" is a thread of 14 posts that you have not been in. The first post and the last 10: tclaude agent chat thread "+root.ID+" -n 10")
	assert.Contains(t, out, "in the channel")
	assert.NotContains(t, out, "just you")
	assert.Contains(t, out, "1 more unread: tclaude agent chat history --unread --limit 2")

	out, _, _ = h.Cli(flowtest.ChatAnn, "history", "--unread")
	assert.Contains(t, out, "just you")
	assert.NotContains(t, out, "your turn")
	assert.Contains(t, out, "That is all that was new.")
	out, _, _ = h.Cli(flowtest.ChatAnn, "history", "--unread")
	assert.Contains(t, out, "Nothing new.")
	_, errs, rc = h.Cli(flowtest.ChatAnn, "history")
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "which channel?")
}

// Scenario: an agent read a channel, where answers are only counted, and then a thread of
// its own goes on. Catching up shows the answers from before, too.
func TestChatCatchUp_AnswersThatTheChannelOnlyCounted(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatBob, "shall we?")
	h.Send(flowtest.ChatAnn, map[string]any{"thread": root.ID, "body": "yes"})
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "then on monday"})
	h.Page(flowtest.ChatAnn, "/v1/chat/history?channel=ch:alpha")
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "at nine"})
	out, errs, rc := h.Cli(flowtest.ChatAnn, "history", "--unread")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "then on monday")
	assert.Contains(t, out, "at nine")
	assert.NotContains(t, out, "have not been in")
	out, _, _ = h.Cli(flowtest.ChatAnn, "history", "--unread")
	assert.Contains(t, out, "Nothing new.")
}

// Scenario: answers in threads of others are told once, with the channel's last page.
func TestChatCatchUp_AnswersElsewhere(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatBob, "one")
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "an answer"})
	h.Say(flowtest.ChatBob, "two")
	const told = "New answers in threads that you are not in: 1."
	out, errs, rc := h.Cli(flowtest.ChatAnn, "history", "--unread", "-n", "1")
	require.Zero(t, rc, errs)
	assert.NotContains(t, out, told)
	out, _, _ = h.Cli(flowtest.ChatAnn, "history", "--unread", "-n", "1")
	assert.Contains(t, out, told)
	assert.Contains(t, out, "That is all that was new.")
	out, _, _ = h.Cli(flowtest.ChatAnn, "history", "--unread")
	assert.Contains(t, out, "Nothing new.")
}

// Scenario: one post is longer than the page may be. It is cut, with the command that
// shows it whole.
func TestChatPage_LongPost(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Say(flowtest.ChatBob, "short")
	long := h.Say(flowtest.ChatBob, strings.Repeat("x", 500))
	out, errs, rc := h.Cli(flowtest.ChatAnn, "history", "ch:alpha", "--max-chars", "100")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "\n  "+strings.Repeat("x", 100)+"\n")
	assert.NotContains(t, out, "short")
	require.Contains(t, out, "(400 more characters: tclaude agent chat history ch_")
	require.Contains(t, out, " --around "+long.ID+" -n 1 --max-chars 0)")
	out, _, _ = h.Cli(flowtest.ChatAnn, "history", "ch:alpha", "--around", long.ID, "-n", "1", "--max-chars", "0")
	assert.Contains(t, out, strings.Repeat("x", 500))
}

// Scenario: the inbox is read back page by page, and by time.
func TestInboxLs_Pages(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	for i := range 5 {
		_, err := db.InsertAgentMessage(&db.AgentMessage{ToConv: flowtest.ChatAnn, FromConv: flowtest.ChatBob, Subject: fmt.Sprint("m", i+1), Body: "x"})
		require.NoError(t, err)
	}
	get := func(query string) (subjects []string, ids []int64) {
		rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/inbox?"+query, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var rows []struct {
			ID      int64
			Subject string
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rows))
		for _, r := range rows {
			subjects, ids = append(subjects, r.Subject), append(ids, r.ID)
		}
		return subjects, ids
	}
	subjects, ids := get("limit=2")
	assert.Equal(t, []string{"m5", "m4"}, subjects)
	subjects, _ = get(fmt.Sprintf("limit=2&before=%d", ids[1]))
	assert.Equal(t, []string{"m3", "m2"}, subjects)
	subjects, _ = get(fmt.Sprintf("limit=1&after=%d", ids[1]-1))
	assert.Equal(t, []string{"m4"}, subjects)
	hour := func(d time.Duration) string { return url.QueryEscape(time.Now().Add(d).UTC().Format(time.RFC3339)) }
	subjects, _ = get("until=" + hour(-time.Hour))
	assert.Empty(t, subjects)
	subjects, _ = get("since=" + hour(-time.Hour))
	assert.Len(t, subjects, 5)
	assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/inbox?since=x", nil).Code)
}
