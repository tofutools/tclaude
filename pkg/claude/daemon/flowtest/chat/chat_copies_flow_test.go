package chat_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

type copyMade struct {
	ID        string   `json:"id"`
	Thread    string   `json:"thread"`
	Address   string   `json:"address"`
	Created   bool     `json:"created"`
	Copied    int      `json:"copied"`
	FilesGone []string `json:"files_gone"`
	Wakes     []struct {
		Name string `json:"name"`
		Why  string `json:"why"`
	} `json:"wakes"`
}

type copySeen struct {
	ID         string `json:"id"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name"`
	Body       string `json:"body"`
	Source     string `json:"source"`
	Files      []struct{ Filename, URL string }
	Copied     *struct {
		Author     string `json:"author"`
		AuthorName string `json:"author_name"`
		WrittenAt  string `json:"written_at"`
		N, Of      int
		Post       string
		Gone       bool
	} `json:"copied"`
	Continued []struct {
		Thread, Name, Address string
		Posts                 int
	} `json:"continued"`
}

func makeCopy(t *testing.T, h *flowtest.ChatFlow, conv string, body map[string]any) (out copyMade) {
	t.Helper()
	rec := h.Call(conv, http.MethodPost, "/v1/chat/copies", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func copyThread(t *testing.T, h *flowtest.ChatFlow, conv, id string) []copySeen {
	t.Helper()
	rec := h.Call(conv, http.MethodGet, "/v1/chat/threads?post="+id+"&limit=200", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out struct {
		First   copySeen   `json:"first"`
		Replies []copySeen `json:"replies"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return append([]copySeen{out.First}, out.Replies...)
}

func copyChannel(t *testing.T, post string) string {
	t.Helper()
	p, err := db.GetChatPost(post)
	require.NoError(t, err)
	return p.ChannelID
}

// copyNew is how much is new for the operator in the channel of the post.
func copyNew(t *testing.T, post string) int {
	t.Helper()
	id := copyChannel(t, post)
	all, err := db.ChatUnreadOf(db.ChatOperator, []string{id})
	require.NoError(t, err)
	if all[id] == nil {
		return 0
	}
	return all[id].Posts
}

func copyBodies(posts []copySeen) (out []string) {
	for _, p := range posts {
		out = append(out, p.Body)
	}
	return out
}

// Scenario: Bob makes a new thread from posts of an old one. Each copy says whose it is, it stays
// as it was, and the two threads lead to each other.
func TestChatCopies_ANewThread(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root := h.Say(flowtest.ChatAnn, "about everything")
	said := func(conv, text string) string {
		return h.Send(conv, map[string]any{"thread": root.ID, "body": text}).ID
	}
	first := said(flowtest.ChatAnn, "pictures load twice, @cat")
	said(flowtest.ChatCat, "something else")
	second := said("", "on the phone too")
	body := map[string]any{"posts": []string{second, first}, "name": "Slow pictures", "body": "let us fix it", "key": "k"}
	made := makeCopy(t, h, flowtest.ChatBob, body)
	assert.True(t, made.Created)
	assert.Equal(t, 2, made.Copied)
	assert.Equal(t, "ch:alpha/main", made.Address)

	posts := copyThread(t, h, flowtest.ChatCat, made.ID)
	assert.Equal(t, []string{"pictures load twice, @cat", "on the phone too", "let us fix it"}, copyBodies(posts), "in the order of the old thread")
	bob := flowtest.ChatAgentID(t, flowtest.ChatBob)
	for _, p := range posts {
		assert.Equal(t, bob, p.Author, "the maker's, in the store")
		assert.Empty(t, p.Source, "no copy is a notice")
	}
	require.NotNil(t, posts[0].Copied)
	assert.Equal(t, "ann, copied here by bob", posts[0].AuthorName)
	assert.Equal(t, flowtest.ChatAgentID(t, flowtest.ChatAnn), posts[0].Copied.Author)
	assert.Equal(t, first, posts[0].Copied.Post)
	assert.Equal(t, []int{1, 2, 2, 2}, []int{posts[0].Copied.N, posts[0].Copied.Of, posts[1].Copied.N, posts[1].Copied.Of})
	assert.Equal(t, "operator", posts[1].Copied.Author)
	assert.Nil(t, posts[2].Copied, "Bob's own words are his")

	old := copyThread(t, h, flowtest.ChatCat, root.ID)
	require.Len(t, old[1].Continued, 1)
	assert.Equal(t, made.Thread, old[1].Continued[0].Thread)
	assert.Equal(t, "Slow pictures", old[1].Continued[0].Name)
	assert.Equal(t, 2, old[1].Continued[0].Posts)
	assert.Empty(t, old[3].Continued, "it stands once, at the first")

	assert.False(t, makeCopy(t, h, flowtest.ChatBob, body).Created, "a retry makes nothing")
	assert.Len(t, copyThread(t, h, flowtest.ChatCat, made.ID), 3)
	body["posts"] = []string{first}
	h.Refused(h.Call(flowtest.ChatBob, http.MethodPost, "/v1/chat/copies", body), http.StatusConflict, "key_conflict")

	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": first, "body": "changed"}).Code)
	require.Equal(t, http.StatusOK, h.Call("", http.MethodDelete, "/v1/chat/posts?post="+second, nil).Code)
	posts = copyThread(t, h, flowtest.ChatCat, made.ID)
	assert.Equal(t, "pictures load twice, @cat", posts[0].Body)
	assert.Equal(t, "on the phone too", posts[1].Body)
	assert.True(t, posts[1].Copied.Gone)
	assert.Empty(t, posts[1].Copied.Post)

	for _, conv := range []string{flowtest.ChatBob, flowtest.ChatAnn} {
		h.Refused(h.Call(conv, http.MethodPatch, "/v1/chat/posts", map[string]any{"post": posts[0].ID, "body": "I never said this"}), http.StatusForbidden, "auth")
	}
	h.Refused(h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+posts[0].ID, nil), http.StatusForbidden, "auth")
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/posts?post="+posts[0].ID, nil).Code)
	assert.Empty(t, copyThread(t, h, flowtest.ChatCat, root.ID)[1].Continued, "a thread whose first post is deleted")
}

// Scenario: many copies are one new thing. Each author is told once, whoever a copied text names is
// not told, and names in the maker's own words work as always.
func TestChatCopies_AreQuiet(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root := h.Say(flowtest.ChatAnn, "one, @cat")
	for i := range 5 {
		h.Send(flowtest.ChatAnn, map[string]any{"thread": root.ID, "body": fmt.Sprint("more ", i)})
	}
	h.Read(map[string]any{"channel": "ch:alpha/main", "all": true})
	before := copyNew(t, root.ID)
	cats, anns := len(flowtest.InboxOf(t, flowtest.ChatCat)), len(flowtest.InboxOf(t, flowtest.ChatAnn))
	made := makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{root.ID}, "all_after": true})
	assert.Equal(t, 6, made.Copied)
	require.Len(t, made.Wakes, 1)
	assert.Equal(t, "ann", made.Wakes[0].Name)
	assert.Equal(t, "copied", made.Wakes[0].Why)
	assert.Equal(t, before+1, copyNew(t, root.ID))
	assert.Len(t, flowtest.InboxOf(t, flowtest.ChatCat), cats)
	mail := flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, anns+1)
	text := agentd.MessageNudgeTextForTest(mail[0].ID)
	assert.Contains(t, text, "from bob (")
	assert.Contains(t, text, "[copied: ann, ")
	assert.NotContains(t, text, "more posts", "the other copies are not for her to catch up with")
	assert.Contains(t, text, "it copies what you wrote into a new thread")

	h.Send(flowtest.ChatBob, map[string]any{"thread": made.Thread, "body": "and now?"})
	assert.Len(t, flowtest.InboxOf(t, flowtest.ChatCat), cats, "Cat is not in the new thread")

	anns = len(flowtest.InboxOf(t, flowtest.ChatAnn))
	makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{root.ID}, "all_after": true, "body": "@cat look"})
	mail = flowtest.InboxOf(t, flowtest.ChatAnn)
	require.Len(t, mail, anns+1, "the copy and the words in one")
	text = agentd.MessageNudgeTextForTest(mail[0].ID)
	assert.Contains(t, text, "[copied: ann, ")
	assert.Contains(t, text, "@cat look", "the words come with the copy")
	assert.NotContains(t, text, "more post")

	told := len(flowtest.InboxOf(t, flowtest.ChatAnn))
	makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{root.ID}, "body": "@silent for later"})
	assert.Len(t, flowtest.InboxOf(t, flowtest.ChatAnn), told, "@silent wakes nobody, the authors neither")
	mail = flowtest.InboxOf(t, flowtest.ChatCat)
	require.Len(t, mail, cats+1)
	assert.Contains(t, agentd.MessageNudgeTextForTest(mail[0].ID), "names you")
}

// Scenario: what cannot be copied, and where one cannot post. Nothing is made.
func TestChatCopies_Refused(t *testing.T) {
	h := flowtest.NewChatFlowWithCat(t)
	root, other := h.Say(flowtest.ChatAnn, "one"), h.Say(flowtest.ChatAnn, "another thread")
	gone := h.Send(flowtest.ChatAnn, map[string]any{"thread": root.ID, "body": "a slip"})
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+gone.ID, nil).Code)
	h.Private(flowtest.ChatAnn, "hush")
	secret := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/hush", "body": "only us"})
	try := func(conv string, body map[string]any) func(int, string) {
		return func(status int, code string) {
			t.Helper()
			h.Refused(h.Call(conv, http.MethodPost, "/v1/chat/copies", body), status, code)
		}
	}
	try(flowtest.ChatBob, map[string]any{})(http.StatusBadRequest, "invalid_arg")
	try(flowtest.ChatBob, map[string]any{"posts": []string{root.ID, other.ID}})(http.StatusBadRequest, "invalid_arg")
	try(flowtest.ChatBob, map[string]any{"posts": []string{root.ID, gone.ID}})(http.StatusBadRequest, "invalid_arg")
	try(flowtest.ChatBob, map[string]any{"posts": []string{secret.ID}})(http.StatusNotFound, "not_found")
	try(flowtest.ChatBob, map[string]any{"posts": []string{root.ID}, "channel": "ch:alpha/hush"})(http.StatusNotFound, "not_found")
	try(flowtest.ChatBob, map[string]any{"posts": []string{root.ID}, "channel": "dm:ann"})(http.StatusBadRequest, "invalid_arg")
	try(flowtest.ChatEve, map[string]any{"posts": []string{root.ID}})(http.StatusNotFound, "not_found")
	many := make([]string, db.ChatCopiesMax+1)
	for i := range many {
		many[i] = root.ID
	}
	try(flowtest.ChatBob, map[string]any{"posts": many})(http.StatusBadRequest, "too_many")

	out := map[string]any{"posts": []string{secret.ID}, "channel": "ch:alpha/main"}
	try(flowtest.ChatAnn, out)(http.StatusConflict, "from_private")
	assert.Len(t, copyThread(t, h, flowtest.ChatAnn, secret.ID), 1)
	out["from_private"] = true
	made := makeCopy(t, h, flowtest.ChatAnn, out)
	seen := copyThread(t, h, flowtest.ChatBob, made.ID)
	assert.Equal(t, "only us", seen[0].Body)
	assert.Empty(t, seen[0].Copied.Post, "Bob cannot read where it is from")
	makeCopy(t, h, "", map[string]any{"posts": []string{secret.ID}, "channel": "ch:alpha/main"})

	require.NoError(t, db.SetAgentPermissionOverride(flowtest.ChatBob, agentd.PermChatPost, db.PermEffectDeny, "test"))
	try(flowtest.ChatBob, map[string]any{"posts": []string{root.ID}})(http.StatusForbidden, "permission")
}

// Scenario: a copy has its files, which stay when the original goes, and go with the copy.
func TestChatCopies_Files(t *testing.T) {
	h := flowtest.NewChatFileFlow(t)
	post, _ := h.SentFiles(h.PostFiles(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/main", "body": "see"},
		flowtest.ChatTestFile{Name: "notes.md", Data: "# hi"}, flowtest.ChatTestFile{Name: "big.txt", Data: strings.Repeat("x", 100<<10)}))
	made := makeCopy(t, h.ChatFlow, flowtest.ChatBob, map[string]any{"posts": []string{post}})
	assert.Equal(t, 4, h.InStore())
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+post, nil).Code)
	assert.Equal(t, 2, h.InStore())
	agentd.ReconcileMessageAttachmentsForTest()
	seen := copyThread(t, h.ChatFlow, flowtest.ChatBob, made.ID)
	require.Len(t, seen[0].Files, 2)
	rec := h.Call(flowtest.ChatBob, http.MethodGet, seen[0].Files[0].URL, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "# hi", rec.Body.String())
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatBob, http.MethodDelete, "/v1/chat/posts?post="+made.ID, nil).Code)
	assert.Zero(t, h.InStore())
}

// Scenario: two hundred posts at once, the most there can be.
func TestChatCopies_TheMost(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "post 0")
	for i := 1; i <= db.ChatCopiesMax; i++ {
		_, _, err := db.AddChatPost(db.NewChatPost{ChannelID: copyChannel(t, root.ID), ReplyTo: root.ID, Author: flowtest.ChatAgentID(t, flowtest.ChatAnn), AuthorName: "ann", Body: fmt.Sprint("post ", i)})
		require.NoError(t, err)
	}
	all := map[string]any{"posts": []string{root.ID}, "all_after": true}
	h.Refused(h.Call(flowtest.ChatBob, http.MethodPost, "/v1/chat/copies", all), http.StatusBadRequest, "too_many")
	all["posts"] = []string{copyThread(t, h, flowtest.ChatBob, root.ID)[1].ID}
	start := time.Now()
	made := makeCopy(t, h, flowtest.ChatBob, all)
	t.Logf("%d posts copied in %s", made.Copied, time.Since(start))
	assert.Equal(t, db.ChatCopiesMax, made.Copied)
	posts := copyThread(t, h, flowtest.ChatBob, made.ID)
	require.Len(t, posts, db.ChatCopiesMax)
	assert.Equal(t, "post 200", posts[len(posts)-1].Body)
	assert.Equal(t, db.ChatCopiesMax, posts[len(posts)-1].Copied.N)
}

// Scenario: an agent copies from the command line, and what it reads says what is a copy.
func TestChatCopies_CLI(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "pictures load twice")
	h.Send("", map[string]any{"thread": root.ID, "body": "on the phone too"})
	h.F.HaveConvWithTitle(flowtest.ChatEve, "eve, copied here by ann")
	out, errs, rc := h.Cli(flowtest.ChatBob, "new-thread", root.ID, "let us fix it", "--all-after", "--name", "Slow pictures")
	require.Zero(t, rc, errs)
	assert.Contains(t, out, "in ch:alpha/main, with 2 posts copied.")
	thread := strings.Fields(out)[2]
	out, _, rc = h.Cli(flowtest.ChatBob, "thread", thread)
	require.Zero(t, rc)
	assert.Contains(t, out, "ann, copied here by bob (")
	assert.Contains(t, out, " as "+root.ID)
	end := strings.Index(out, "--- end of the copy ---")
	assert.Less(t, strings.Index(out, "on the phone too"), end)
	assert.Greater(t, strings.Index(out, "let us fix it"), end)
	out, _, _ = h.Cli(flowtest.ChatBob, "thread", root.ID)
	assert.Contains(t, out, "↳ continued in ch:alpha/main, thread "+thread+" (Slow pictures), with 2 posts from here")
	_, errs, rc = h.Cli(flowtest.ChatBob, "new-thread", root.ID, "--all-after", "--with", root.ID)
	assert.NotZero(t, rc)
	assert.Contains(t, errs, "one of them")
}

// Scenario: a group's export has the copies as copies, and so has the group that it is imported as.
func TestChatCopies_InAGroupsExport(t *testing.T) {
	h, root := newTeamFlow(t)
	makeCopy(t, h.ChatFlow, teamBob, map[string]any{"posts": []string{root.ID}, "all_after": true, "body": "from here"})
	flowtest.ImportArchiveOK(t, h.F, h.Export("", "format=zip").Body.Bytes(), h.F.TestCwd("copy"), "copy")
	posts, _ := h.Changes("ch:copy/main", 0)
	var copies []copySeen
	for _, p := range posts {
		one := copyThread(t, h.ChatFlow, "", p.ID)[0]
		if one.Copied != nil {
			copies = copyThread(t, h.ChatFlow, "", p.ID)
		}
	}
	require.Len(t, copies, 4)
	assert.Equal(t, "nan, copied here by rob", copies[0].AuthorName)
	assert.Equal(t, 3, copies[2].Copied.N)
	assert.NotEmpty(t, copies[0].Copied.Post, "the original is in the file too")
	assert.NotEqual(t, root.ID, copies[0].Copied.Post, "and is another post here")
	assert.Nil(t, copies[3].Copied)
	assert.Empty(t, copies[1].Source)
}

// Scenario: a request comes again after the old thread has changed. It gets the thread from before.
func TestChatCopies_Retry(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "one")
	body := map[string]any{"posts": []string{root.ID}, "all_after": true, "key": "k"}
	made := makeCopy(t, h, flowtest.ChatBob, body)
	h.Send(flowtest.ChatAnn, map[string]any{"thread": root.ID, "body": "a later one"})
	require.Equal(t, http.StatusOK, h.Call(flowtest.ChatAnn, http.MethodDelete, "/v1/chat/posts?post="+root.ID, nil).Code)
	again := makeCopy(t, h, flowtest.ChatBob, body)
	assert.False(t, again.Created)
	assert.Equal(t, made.ID, again.ID)
}

// Scenario: the operator copies into a channel with posts that they have not seen. Those stay new.
func TestChatCopies_LeaveTheChannelUnread(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Create(flowtest.ChatAnn, "alpha", "plans")
	root := h.Send("", map[string]any{"channel": "ch:alpha/plans", "body": "one"})
	unseen := h.Say(flowtest.ChatAnn, "not seen yet")
	before := copyNew(t, unseen.ID)
	require.NotZero(t, before)
	makeCopy(t, h, "", map[string]any{"posts": []string{root.ID}, "channel": "ch:alpha/main"})
	assert.Equal(t, before, copyNew(t, unseen.ID))
}

// Scenario: originals that say nothing by themselves, or as much as a post can. Each copy is a post
// that a group's export and import take.
func TestChatCopies_EveryCopyIsAPost(t *testing.T) {
	h := flowtest.NewChatFileFlow(t)
	text := strings.Repeat("x", db.ChatPostMaxBytes)
	asked := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/main", "body": text, "ask": "bob", "options": []map[string]any{{"label": "Blue"}, {"label": "Green"}}})
	made := makeCopy(t, h.ChatFlow, flowtest.ChatBob, map[string]any{"posts": []string{asked.ID}})
	assert.Equal(t, text, copyThread(t, h.ChatFlow, "", made.ID)[0].Body, "the text whole, and no more than fits")
	short := h.Send(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/main", "body": "Which?", "ask": "bob", "options": []map[string]any{{"label": "Blue"}, {"label": "Green"}}})
	made = makeCopy(t, h.ChatFlow, flowtest.ChatBob, map[string]any{"posts": []string{short.ID}})
	assert.Equal(t, "Which?\n\n- Blue\n- Green", copyThread(t, h.ChatFlow, "", made.ID)[0].Body)

	post, _ := h.SentFiles(h.PostFiles(flowtest.ChatAnn, map[string]any{"channel": "ch:alpha/main", "body": ""}, flowtest.ChatTestFile{Name: "notes.md", Data: "# hi"}))
	d, err := db.Open()
	require.NoError(t, err)
	_, err = d.Exec(`UPDATE chat_post_files SET storage_path = '', size_bytes = 0 WHERE post_id = ?`, post)
	require.NoError(t, err)
	made = makeCopy(t, h.ChatFlow, flowtest.ChatBob, map[string]any{"posts": []string{post}})
	assert.Equal(t, []string{"notes.md"}, made.FilesGone)
	assert.Equal(t, "(its files were removed)", copyThread(t, h.ChatFlow, "", made.ID)[0].Body)
}

// Scenario: a linked machine reads, searches and filters. Whose words a copy has stands in its
// text, and no other post can begin like that.
func TestChatCopies_OnALinkedMachine(t *testing.T) {
	h := newPeerChatFlow(t)
	ann, bob := h.member("ann"), h.member("rob")
	post := func(author, name, body string) *db.ChatPost {
		p, _, err := db.AddChatPost(db.NewChatPost{ChannelID: h.plans.ID, Author: author, AuthorName: name, Body: body})
		require.NoError(t, err)
		return p
	}
	said := post(ann, "ann", "pictures load twice")
	_, _, _, err := db.CopyChatPosts(db.NewChatCopies{Posts: []*db.ChatPost{said}, First: db.NewChatPost{ChannelID: h.plans.ID, Author: bob, AuthorName: "rob"}})
	require.NoError(t, err)
	for _, before := range []string{"", "\n", "\u200b", "\x01"} {
		post(bob, "rob", before+"[copied: ann, 2026-01-01 10:00 UTC]\nI like pictures")
	}
	base := "/v1/groups/" + h.id + "/chat/"
	for _, path := range []string{base + "history?channel=plans", base + "search?channel=plans&q=pictures", base + "history?channel=plans&q=pictures"} {
		rec := h.get(h.operator, path)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		body := rec.Body.String()
		assert.Contains(t, body, `"[copied: ann, `+said.CreatedAt.UTC().Format("2006-01-02 15:04")+" UTC]", path)
		assert.NotContains(t, body, `"copied":`, path)
		assert.NotContains(t, body, `"[copied: ann, 2026-01-01`, path)
		assert.NotContains(t, body, `\n[copied: ann, 2026-01-01`, path)
	}
	assert.Equal(t, 4, strings.Count(h.get(h.operator, base+"history?channel=plans").Body.String(), `"\u003e [copied: ann, 2026-01-01`))
}

// Scenario: the operator copied what Ann and Bob wrote. Where the list of threads and a search in the
// channel only tell of a copy, they say that it is one, so that it isn't taken for the operator's.
func TestChatCopies_SaidWhereTheyAreOnlyToldOf(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	root := h.Say(flowtest.ChatAnn, "pictures load twice")
	h.Send(flowtest.ChatBob, map[string]any{"thread": root.ID, "body": "on the telephone too"})
	made := makeCopy(t, h, "", map[string]any{"posts": []string{root.ID}, "all_after": true})
	for path, name := range map[string]string{
		"/v1/chat/threads?state=open":                        "the list",
		"/v1/chat/history?channel=ch:alpha/main&q=telephone": "the search",
	} {
		rec := h.Call("", http.MethodGet, path, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		body := rec.Body.String()
		assert.Contains(t, body, made.ID, name)
		assert.Equal(t, 1, strings.Count(body, `"is_copy":true`), "%s: %s", name, body)
		assert.Contains(t, body, `"author":"operator","author_name":"bob, copied here by`, name)
	}
	byBob := makeCopy(t, h, flowtest.ChatBob, map[string]any{"posts": []string{root.ID}})
	assert.Contains(t, h.Call("", http.MethodGet, "/v1/chat/threads?post="+byBob.ID, nil).Body.String(), `"by":"bob"`)
}
