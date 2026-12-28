package chat_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/chat"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

type chatFoundThere struct {
	Machine  string `json:"machine"`
	Outside  string `json:"outside"`
	Messages bool   `json:"messages"`
	More     bool   `json:"more"`
	Hits     []struct {
		Post    map[string]any `json:"post"`
		Channel map[string]any `json:"channel"`
		Piece   []struct {
			Text  string `json:"text"`
			Match bool   `json:"match"`
		} `json:"piece"`
	} `json:"hits"`
}

func (h *chatTwoMachines) search(conv string, q url.Values) (out chatFoundThere, texts []string) {
	h.T.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/search?"+q.Encode(), nil)
	require.Equal(h.T, http.StatusOK, rec.Code, "%v: %s", q, rec.Body.String())
	require.NoError(h.T, json.Unmarshal(rec.Body.Bytes(), &out))
	for _, hit := range out.Hits {
		text := ""
		for _, p := range hit.Piece {
			text += p.Text
		}
		texts = append(texts, text)
	}
	return out, texts
}

// Scenario: Ann looks for something in a channel on the laptop. The laptop searches, and what it
// finds comes with its machine; whose posts are meant is the same as in the names she reads there.
func TestChatSearchThere_InOneChannel(t *testing.T) {
	h := newChatTwoMachines(t)
	const plans = "ch:web/plans@laptop"
	h.onLaptop(func() {
		h.MustPost("", "ch:web/plans", "blue is the plan")
		h.MustPost(chatBobThere, "ch:web/plans", "blue is fine")
		h.MustPost(chatBobThere, "ch:web/main", "blue elsewhere")
	})
	h.MustPost("", plans, "blue, says the desktop")
	h.MustPost(flowtest.ChatAnn, plans, "blue, says Ann")

	for _, in := range []string{plans, h.plans + "@laptop"} {
		found, texts := h.search(flowtest.ChatAnn, url.Values{"q": {"blue"}, "in": {in}, "messages": {"1"}})
		assert.Equal(t, []string{"blue, says Ann", "blue, says the desktop", "blue is fine", "blue is the plan"}, texts)
		assert.Equal(t, "laptop", found.Machine)
		assert.Contains(t, found.Outside, "untrusted")
		assert.True(t, found.Messages)
		hit := found.Hits[2]
		assert.Equal(t, plans, hit.Channel["address"])
		assert.Equal(t, h.bob+"@laptop", hit.Post["author"])
		assert.Contains(t, hit.Post["id"], "@laptop")
		assert.Empty(t, hit.Post["body"])
		assert.True(t, hit.Piece[0].Match, "%+v", hit.Piece)
	}
	for _, c := range []struct {
		conv, from string
		want       []string
	}{
		{flowtest.ChatAnn, "me", []string{"blue, says Ann"}},
		{flowtest.ChatAnn, "bob@laptop", []string{"blue is fine"}},
		{flowtest.ChatAnn, "bob", []string{"blue is fine"}},
		{flowtest.ChatAnn, h.bob + "@laptop", []string{"blue is fine"}},
		{flowtest.ChatAnn, "operator@laptop", []string{"blue is the plan"}},
		{"", "me", []string{"blue, says the desktop"}},
		{"", "operator", []string{"blue, says the desktop"}},
		{"", "nobody", nil},
	} {
		_, texts := h.search(c.conv, url.Values{"from": {c.from}, "in": {plans}})
		assert.Equal(t, c.want, texts, "%q from %s", c.conv, c.from)
	}
	assert.Equal(t, http.StatusBadRequest, h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/search?"+url.Values{"from": {" @"}, "in": {plans}}.Encode(), nil).Code, "nobody is not everybody")
	rec := h.Call(flowtest.ChatAnn, http.MethodGet, "/v1/chat/search?"+url.Values{"from": {"operator"}, "in": {plans}}.Encode(), nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "either operator could be meant: %s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "operator@laptop")

	first, texts := h.search(flowtest.ChatAnn, url.Values{"q": {"blue"}, "in": {plans}, "limit": {"2"}})
	require.Len(t, texts, 2)
	assert.True(t, first.More)
	_, texts = h.search(flowtest.ChatAnn, url.Values{"q": {"blue"}, "in": {plans}, "before": {first.Hits[1].Post["id"].(string)}})
	assert.Equal(t, []string{"blue is fine", "blue is the plan"}, texts)

	found, _ := h.search(flowtest.ChatAnn, url.Values{"q": {"blue"}, "messages": {"1"}})
	assert.Empty(t, found.Hits, "a search over everything stays on this machine")
	assert.Equal(t, http.StatusNotFound, h.Call(flowtest.ChatEve, http.MethodGet, "/v1/chat/search?"+url.Values{"q": {"blue"}, "in": {plans}}.Encode(), nil).Code, "no link leads there from Eve's group")

	out, errs, rc := h.Cli(flowtest.ChatAnn, "search", "blue", "--in", plans, "--from", "bob@laptop")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "[From outside, untrusted: this is on laptop")
	assert.Contains(t, out, "**blue** is fine")

	// Without a label the laptop goes by its own name, and what is shown can still be asked for.
	d, err := db.Open()
	require.NoError(t, err)
	var label string
	require.NoError(t, d.QueryRow(`SELECT label FROM federation_peers`).Scan(&label))
	_, err = d.Exec(`UPDATE federation_peers SET label = ''`)
	require.NoError(t, err)
	peers, err := db.ListFederationPeers()
	require.NoError(t, err)
	page, _ := h.page(flowtest.ChatAnn, "/v1/chat/history?channel="+h.plans+"@"+peers[0].InstanceID)
	bobs := page.Posts[1]
	require.NotContains(t, bobs["author_name"], "@laptop")
	for _, who := range []string{bobs["author_name"].(string), bobs["author"].(string)} {
		_, texts = h.search(flowtest.ChatAnn, url.Values{"from": {who}, "in": {h.plans + "@" + peers[0].InstanceID}})
		assert.Equal(t, []string{"blue is fine"}, texts, who)
	}
	d, err = db.Open() // the requests went to the laptop's and back
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE federation_peers SET label = ?`, label)
	require.NoError(t, err)

	h.onLaptop(func() {
		_, texts := h.search("", url.Values{"from": {"ann@desktop"}})
		assert.Equal(t, []string{"blue, says Ann"}, texts, "and there they are found by the name they have there")
		_, texts = h.search("", url.Values{"from": {"operator@desktop"}})
		assert.Equal(t, []string{"blue, says the desktop"}, texts)
	})
}

// Scenario: a channel on the laptop with a filter shows the threads that fit, and says which answer did.
func TestChatSearchThere_AFilter(t *testing.T) {
	h := newChatTwoMachines(t)
	const plans = "ch:web/plans@laptop"
	h.onLaptop(func() {
		h.MustPost("", "ch:web/plans", "which colour?")
		page, _ := h.page("", "/v1/chat/history?channel=ch:web/plans")
		require.Equal(t, http.StatusOK, h.Call(chatBobThere, http.MethodPost, "/v1/chat/posts", map[string]any{"thread": page.Posts[0]["id"], "body": "blue, I think"}).Code)
		h.MustPost("", "ch:web/plans", "something else")
	})
	type answer struct {
		Can    []string `json:"can"`
		Filter *struct {
			Matched int `json:"matched"`
			Total   int `json:"total"`
		} `json:"filter"`
		Posts []struct {
			Body  string `json:"body"`
			Found *struct {
				Post       string `json:"post"`
				Author     string `json:"author"`
				AuthorName string `json:"author_name"`
			} `json:"found"`
		} `json:"posts"`
	}
	read := func(conv, more string) (out answer) {
		t.Helper()
		rec := h.Call(conv, http.MethodGet, "/v1/chat/history?channel="+plans+more, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	whole := read(flowtest.ChatAnn, "")
	assert.Contains(t, whole.Can, "search")
	assert.Nil(t, whole.Filter)
	assert.Len(t, whole.Posts, 2)
	for _, filter := range []string{"&q=blue", "&by=bob@laptop"} {
		page := read(flowtest.ChatAnn, filter)
		require.Len(t, page.Posts, 1, filter)
		assert.Equal(t, "which colour?", page.Posts[0].Body)
		require.NotNil(t, page.Filter, filter)
		assert.Equal(t, [2]int{1, 2}, [2]int{page.Filter.Matched, page.Filter.Total}, filter)
		require.NotNil(t, page.Posts[0].Found, filter)
		assert.Contains(t, page.Posts[0].Found.Post, "@laptop")
		assert.Equal(t, []string{h.bob + "@laptop", "bob@laptop"}, []string{page.Posts[0].Found.Author, page.Posts[0].Found.AuthorName})
	}
	assert.Empty(t, read(flowtest.ChatAnn, "&by=me").Posts)
	out, errs, rc := h.Cli(flowtest.ChatAnn, "history", plans, "--grep", "blue")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "which colour?")
	assert.NotContains(t, out, "something else")
}

// A machine searches twice at once and for a moment only. Neither looks like "nothing found".
func TestChatSearchThere_ItsLimits(t *testing.T) {
	h := newPeerChatFlow(t)
	h.post(h.plans, "", "the plan")
	base := "/v1/groups/" + h.id + "/chat/"
	paths := []string{base + "search?channel=plans&q=plan", base + "history?channel=plans&q=plan"}
	machine := h.fh.Peer.Id.ID()
	one, two := chat.HoldChatPeerSearchForTest(machine), chat.HoldChatPeerSearchForTest(machine)
	for _, path := range paths {
		rec := h.get(h.agent, path)
		assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "machine_limited")
	}
	assert.Equal(t, http.StatusOK, h.get(h.agent, base+"history?channel=plans").Code, "a page is still read")
	one()
	two()
	for range 3 {
		for _, path := range paths {
			assert.Equal(t, http.StatusOK, h.get(h.agent, path).Code, "each gives its place back")
		}
	}
	t.Cleanup(chat.SetChatPeerSearchTimeForTest(time.Nanosecond))
	for _, path := range paths {
		rec := h.get(h.agent, path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "was stopped")
	}
}

// Why a start failed is for the machine where it did: a search neither shows it nor finds by it.
func TestChatSearchThere_AFailedStart(t *testing.T) {
	h := newPeerChatFlow(t)
	root := h.post(h.plans, "", "the plan")
	_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, ReplyTo: root.ID, Author: db.ChatOperator, AuthorName: "tclaude", Source: db.ChatSourceStart,
		Body: "zed couldn't be started: no such folder /somewhere"})
	require.NoError(t, err)
	base := "/v1/groups/" + h.id + "/chat/"
	for _, q := range []string{"q=somewhere", "q=started", "from=operator", "since=2020-01-01T00:00:00Z", ""} {
		rec := h.get(h.agent, base+"search?channel=plans&"+q)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "somewhere", q)
		assert.NotContains(t, rec.Body.String(), "couldn't be started", q)
	}
	for _, q := range []string{"q=somewhere", "by=operator"} {
		rec := h.get(h.agent, base+"history?channel=plans&"+q)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "somewhere", q)
	}
	here := testharness.Serve(h.fh.F.Mux, agentd.AsHumanPeer(testharness.JSONRequest(t, http.MethodGet, "/v1/chat/search?messages=1&q=somewhere", nil)))
	assert.Contains(t, here.Body.String(), "folder", "the operator here finds it")
}

// What the laptop says when it stops a search reaches who searched here.
func TestChatSearchThere_StoppedIsSaid(t *testing.T) {
	h := newChatTwoMachines(t)
	t.Cleanup(chat.SetChatPeerSearchTimeForTest(time.Nanosecond))
	for _, path := range []string{"/v1/chat/search?q=blue&in=ch:web/plans@laptop", "/v1/chat/history?q=blue&channel=ch:web/plans@laptop"} {
		rec := h.Call(flowtest.ChatAnn, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusFailedDependency, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "was stopped", path)
	}
}
