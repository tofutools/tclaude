package agentd_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testharness"
)

type aboutSeen struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	About   string `json:"about"`
	Emoji   string `json:"emoji"`
	Color   string `json:"color"`
	Picture string `json:"picture"`
	Status  *struct{ Emoji, Text, Until string }
}

func aboutPath(who string) string { return "/v1/about/" + url.PathEscape(who) }

func (h *chatFlow) setAbout(conv, who string, change map[string]any) *httptest.ResponseRecorder {
	return h.call(conv, http.MethodPatch, aboutPath(who), change)
}

func (h *chatFlow) about(conv, who string) (out aboutSeen) {
	h.t.Helper()
	rec := h.call(conv, http.MethodGet, aboutPath(who), nil)
	require.Equal(h.t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (h *chatFlow) sendPicture(conv, who string, data []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, aboutPath(who)+"/picture", bytes.NewReader(data))
	if conv == "" {
		return testharness.Serve(h.f.Mux, agentd.AsHumanPeer(req))
	}
	return testharness.Serve(h.f.Mux, agentd.AsAgentPeer(req, conv))
}

func aboutImage(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 40, 20))
	for i := range img.Pix {
		img.Pix[i] = shade
	}
	var out bytes.Buffer
	require.NoError(t, png.Encode(&out, img))
	return out.Bytes()
}

// Scenario: each right does what its name says. An agent changes itself, an owner the members
// of the group, and whoever does not see an agent does not learn that it is there. What is
// said of the operator nobody else changes, whatever they were granted.
func TestAbout_WhoMayChangeWhom(t *testing.T) {
	h := newChatFlow(t)
	words := map[string]any{"about": "I build\nthe\u202e forms\x1b[31m"}
	assert.Equal(t, http.StatusForbidden, h.setAbout(chatAnn, "me", words).Code, "it takes self.about")
	require.NoError(t, db.GrantAgentPermission(chatAnn, agentd.PermSelfAbout, "test"))
	require.Equal(t, http.StatusOK, h.setAbout(chatAnn, "me", words).Code)
	assert.Equal(t, "I build the forms[31m", h.about(chatBob, "ann").About, "one line of plain text")

	assert.Equal(t, http.StatusForbidden, h.setAbout(chatAnn, "bob", words).Code)
	g, err := db.GetAgentGroupByName("alpha")
	require.NoError(t, err)
	require.NoError(t, db.AddAgentGroupOwner(g.ID, chatAnn, "test"))
	assert.Equal(t, http.StatusOK, h.setAbout(chatAnn, "bob", words).Code, "an owner may")
	h.refused(h.setAbout(chatAnn, "eve", words), http.StatusNotFound, "not_found")
	h.refused(h.call(chatAnn, http.MethodGet, aboutPath(chatAgentID(t, chatEve)), nil), http.StatusNotFound, "not_found")
	assert.Equal(t, http.StatusOK, h.setAbout("", "eve", words).Code, "the operator may all")

	for _, slug := range []string{agentd.PermAgentAbout, agentd.PermGroupsAdmin} {
		require.NoError(t, db.GrantAgentPermission(chatAnn, slug, "test"))
	}
	h.refused(h.setAbout(chatAnn, "operator", map[string]any{"name": "Ann"}), http.StatusForbidden, "operator_only")
	h.refused(h.sendPicture(chatAnn, "operator", aboutImage(t, 9)), http.StatusForbidden, "operator_only")
	h.refused(h.setAbout(chatAnn, "me", map[string]any{"name": "operator"}), http.StatusBadRequest, "invalid_arg")
	require.Equal(t, http.StatusOK, h.setAbout("", "me", map[string]any{"name": "Kari"}).Code)
	h.f.HaveConvWithTitle(chatBob, "Kari")
	h.refused(h.setAbout(chatAnn, "Kari", words), http.StatusForbidden, "operator_only")
	logged := auditRowByVerb(t, "about")
	assert.Equal(t, []string{"", "operator"}, []string{logged.TargetConv, logged.TargetLabel}, "not the agent of that name")
	assert.Equal(t, "Kari", h.about(chatAnn, "operator").Name)

	for _, name := range []string{"channel", "agt_12", "a@b", "[x]", "Me"} {
		h.refused(h.setAbout("", "me", map[string]any{"name": name}), http.StatusBadRequest, "invalid_arg")
	}
	require.Equal(t, http.StatusOK, h.setAbout("", "me", map[string]any{"name": "Operator"}).Code)
	assert.Equal(t, "operator", h.about("", "me").Name, "that is no name of one's own")
}

// Scenario: an uploaded image is served as squares drawn anew, by its version, and only to
// those who see the agent. An emoji takes its place.
func TestAbout_Pictures(t *testing.T) {
	h := newChatFlow(t)
	require.NoError(t, db.GrantAgentPermission(chatEve, agentd.PermSelfAbout, "test"))
	in := aboutImage(t, 200)
	require.Equal(t, http.StatusOK, h.sendPicture(chatEve, "me", in).Code)
	first := h.about("", "eve").Picture
	require.NotEmpty(t, first)
	get := func(conv, query string) *httptest.ResponseRecorder {
		return h.call(conv, http.MethodGet, aboutPath(chatAgentID(t, chatEve))+"/picture?"+query, nil)
	}
	for size, side := range map[string]int{"small": 96, "large": 256} {
		rec := get("", "size="+size+"&v="+first)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
		assert.Contains(t, rec.Header().Get("Cache-Control"), "immutable")
		img, err := png.Decode(rec.Body)
		require.NoError(t, err)
		assert.Equal(t, image.Rect(0, 0, side, side), img.Bounds())
	}
	assert.Equal(t, http.StatusNotFound, get(chatAnn, "v="+first).Code, "Ann does not see Eve")

	h.refused(h.sendPicture(chatEve, "me", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)), http.StatusBadRequest, "invalid_picture")
	assert.Equal(t, first, h.about("", "eve").Picture, "the one from before stays")
	require.Equal(t, http.StatusOK, h.sendPicture(chatEve, "me", aboutImage(t, 90)).Code)
	assert.Equal(t, http.StatusNotFound, get("", "v="+first).Code, "an address means one image")
	assert.NotContains(t, get("", "").Header().Get("Cache-Control"), "immutable")

	h.refused(h.setAbout(chatEve, "me", map[string]any{"color": "teal"}), http.StatusBadRequest, "invalid_arg")
	require.Equal(t, http.StatusOK, h.setAbout(chatEve, "me", map[string]any{"emoji": "fox_face", "color": "teal"}).Code)
	got := h.about("", "eve")
	assert.Equal(t, []string{"🦊", "teal", ""}, []string{got.Emoji, got.Color, got.Picture})
	assert.Equal(t, http.StatusNotFound, get("", "").Code)
	require.Equal(t, http.StatusOK, h.setAbout(chatEve, "me", map[string]any{"emoji": "", "picture": ""}).Code)
	assert.Empty(t, h.about("", "eve").Color)
}

// Scenario: the dashboard sends a picture and a status, and the next snapshot has them. A status
// that has ended is in none.
func TestAbout_TheDashboardShowsIt(t *testing.T) {
	h := newChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	dash, ann := agentd.BuildDashboardHandlerForTest(), chatAgentID(t, chatAnn)
	upload := httptest.NewRequest(http.MethodPost, aboutPath(ann)+"/picture", bytes.NewReader(aboutImage(t, 30)))
	require.Equal(t, http.StatusOK, testharness.Serve(dash, upload).Code)
	require.Equal(t, http.StatusOK, testharness.Serve(dash, testharness.JSONRequest(t, http.MethodPatch, aboutPath("operator"),
		map[string]any{"name": "Kari", "status": map[string]any{"emoji": "🍽", "text": "back soon"}})).Code)
	type about struct {
		Name, Picture string
		Status        *struct{ Emoji, Text string }
	}
	shown := func() map[string]about {
		rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		var out struct{ About map[string]about }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.About
	}
	got := shown()
	assert.Len(t, got, 2)
	assert.Equal(t, h.about("", "ann").Picture, got[ann].Picture)
	assert.Equal(t, "Kari", got["operator"].Name)
	require.NotNil(t, got["operator"].Status)
	assert.Equal(t, "back soon", got["operator"].Status.Text)
	_, err := db.ChangeAbout(db.ChatOperator, nil, func(a *db.About) { a.StatusUntil = time.Now().Add(-time.Second) })
	require.NoError(t, err)
	assert.Nil(t, shown()["operator"].Status)
}

// Scenario: an agent takes a title that reads as the operator. The dashboard shows its id in
// place of that, in every list, and leaves a title alone that only has the word in it.
func TestAbout_TheDashboardShowsNoAgentAsTheOperator(t *testing.T) {
	h := newChatFlow(t)
	t.Cleanup(agentd.SetPopupBaseURLForTest("http://127.0.0.1:0"))
	require.Equal(t, http.StatusOK, h.setAbout("", "me", map[string]any{"name": "Kari"}).Code)
	bob, dash := chatAgentID(t, chatBob), agentd.BuildDashboardHandlerForTest()
	for title, want := range map[string]string{"Kari (operator)": bob, "kari": bob, "k8s-operator": "k8s-operator"} {
		h.f.HaveConvWithTitle(chatBob, title)
		rec := testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, "/api/snapshot", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		type row struct {
			AgentID string `json:"agent_id"`
			Title   string
			Own     string `json:"own_title"`
		}
		var out struct {
			Agents []row
			Groups []struct{ Members []row }
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		rows := out.Agents
		for _, g := range out.Groups {
			rows = append(rows, g.Members...)
		}
		var got []string
		var own []string
		for _, r := range rows {
			if r.AgentID == bob {
				got = append(got, r.Title)
				own = append(own, r.Own)
			}
		}
		assert.Equal(t, []string{want, want}, got, title)
		real := map[bool]string{true: title}[want == bob]
		assert.Equal(t, []string{real, real}, own, "what renaming starts from")
		rec = testharness.Serve(dash, testharness.JSONRequest(t, http.MethodGet, "/api/mailboxes?include_empty=1", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `"title":"`+want+`"`, title)
		assert.Equal(t, want, agentd.ApprovalTitleForTest(chatBob, title), "who asks for access")
	}
}

// Scenario: the operator is called Kari, and so is an agent. The name means the operator
// wherever one can be named, never the agent, which is shown by its id.
func TestAbout_TheOperatorsNameIsTheirs(t *testing.T) {
	h := newChatFlow(t)
	h.f.HaveConvWithTitle(chatBob, "kari")
	assert.Equal(t, []string{"kari"}, h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "@kari hi"}).names())
	require.Equal(t, http.StatusOK, h.setAbout("", "me", map[string]any{"name": "Kari"}).Code)
	bob := chatAgentID(t, chatBob)

	h.mustPost("", "ch:alpha", "I am here")
	for _, text := range []string{"@Kari look", "hi @kari, look", "@operator look", "@Kari tests it"} {
		assert.Equal(t, []string{"Kari (operator)"}, h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": text}).names(), text)
	}
	assert.Equal(t, []string{bob}, h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "@" + bob + " look"}).names())
	assert.Empty(t, h.send(chatAnn, map[string]any{"channel": "dm:" + bob, "body": "@Kari is away"}).names(), "the operator is not in it, and it is not Bob's name")

	// What a post meant before it goes on meaning when the post is changed.
	h.f.HaveConvWithTitle(chatBob, "Lea")
	old := h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "@lea hi"})
	require.Equal(t, http.StatusOK, h.setAbout("", "me", map[string]any{"name": "Lea"}).Code)
	rec := h.call(chatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": old.ID, "body": "@lea hello"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), bob)
	require.Equal(t, http.StatusOK, h.setAbout("", "me", map[string]any{"name": "Kari"}).Code)
	assert.Equal(t, []string{"Kari (operator)"}, h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "well?", "ask": "Kari (operator)"}).names(), "as they are shown")

	// An agent whose name begins with it is named as a whole, or by its id.
	h.f.HaveConvWithTitle(chatBob, "Kari tests")
	assert.Equal(t, []string{"Kari (operator)"}, h.send(chatAnn, map[string]any{"channel": "ch:alpha", "body": "@Kari tests run"}).names())
	assert.Equal(t, http.StatusOK, h.sendCode(chatAnn, map[string]any{"channel": "ch:alpha", "body": "well?", "ask": "Kari tests"}))

	for _, name := range []string{"KARI", "kari (operator)", "Kari the human operator", "Bo (the human operator)", "Bo [operator]", "Operator Kari"} {
		h.f.HaveConvWithTitle(chatBob, name)
		h.sentMail(h.mail(chatBob, map[string]any{"to": chatAnn, "body": "hi"}))
		_, waits := h.status(chatAnn)
		assert.NotContains(t, waits, name)
		h.mustPost(chatBob, "ch:alpha", "I am "+name)
		out, _, _ := h.cli(chatAnn, "history", "ch:alpha", "-n", "1")
		assert.Contains(t, out, "  "+bob+"  ", name)
	}
	h.mustPost("", "ch:alpha", "and I am not")
	out, _, _ := h.cli(chatAnn, "history", "ch:alpha", "-n", "1")
	assert.Contains(t, out, "  Kari (operator)  ")
	assert.NotContains(t, out, "(operator) (operator)")
	out, _, _ = h.cli(chatAnn, "search", "Kari", "--messages")
	assert.NotContains(t, out, "Operator Kari", "the agent has that name now")
	assert.Contains(t, out, bob)
	assert.NotContains(t, out, "(operator) (operator)")
}

// Scenario: the operator is away for a while. Who asks them learns it with the answer to the
// command, and in chat status; when the status is over nobody hears of it.
func TestAbout_TheOperatorsStatusIsToldToWhoAsks(t *testing.T) {
	h := newChatFlow(t)
	status := func(until time.Time) {
		_, err := db.ChangeAbout(db.ChatOperator, nil, func(a *db.About) {
			a.Name, a.StatusEmoji, a.StatusText, a.StatusUntil = "Kari", "🍽️", "at lunch", until
		})
		require.NoError(t, err)
	}
	asks := func() string {
		out, stderr, rc := h.cli(chatAnn, "post", "dm:Kari", "which colour?")
		require.Zero(t, rc, stderr)
		return out
	}
	status(time.Now().Add(time.Hour))
	assert.Contains(t, asks(), "Kari (operator) has the status: 🍽️ at lunch (until ")
	out, _, _ := h.cli(chatAnn, "post", "ch:alpha", "nothing for them")
	assert.NotContains(t, out, "at lunch")
	_, text := h.status(chatAnn)
	assert.Contains(t, text, "at lunch")

	h.refused(h.setAbout("", "me", map[string]any{"status": map[string]any{"text": "x", "until": "2001-01-01T00:00:00Z"}}), http.StatusBadRequest, "invalid_arg")
	status(time.Now().Add(-time.Second))
	assert.NotContains(t, asks(), "at lunch")
	_, text = h.status(chatAnn)
	assert.NotContains(t, text, "at lunch")
	assert.Nil(t, h.about(chatAnn, "operator").Status)
}
