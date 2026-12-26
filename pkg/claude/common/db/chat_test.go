package db

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func chatGroup(t *testing.T, name string) (int64, *ChatChannel) {
	t.Helper()
	id, err := CreateAgentGroup(name, "")
	require.NoError(t, err)
	c, err := ChatMainChannel(id)
	require.NoError(t, err)
	return id, c
}

func post(t *testing.T, channel, replyTo, author, body string) *ChatPost {
	t.Helper()
	p, created, err := AddChatPost(NewChatPost{ChannelID: channel, ReplyTo: replyTo, Author: author, Body: body})
	require.NoError(t, err)
	require.True(t, created)
	return p
}

func bodies(posts []*ChatPost) []string {
	var out []string
	for _, p := range posts {
		out = append(out, p.Body)
	}
	return out
}

func chatHits(t *testing.T, words string) int {
	t.Helper()
	d, err := Open()
	require.NoError(t, err)
	var n int
	require.NoError(t, d.QueryRow(`SELECT count(*) FROM chat_posts_fts WHERE chat_posts_fts MATCH ?`, words).Scan(&n))
	// The index and the posts agree, or this fails.
	_, err = d.Exec(`INSERT INTO chat_posts_fts(chat_posts_fts, rank) VALUES ('integrity-check', 1)`)
	require.NoError(t, err)
	return n
}

func TestChatMainChannelFollowsItsGroup(t *testing.T) {
	setupTestDB(t)
	id, main := chatGroup(t, "Mobile App")
	assert.Equal(t, "Mobile App", main.Name)
	again, err := ChatMainChannel(id)
	require.NoError(t, err)
	assert.Equal(t, main.ID, again.ID, "one per group")

	_, err = RenameAgentGroup("Mobile App", "phone", "")
	require.NoError(t, err)
	main, err = GetChatChannel(main.ID)
	require.NoError(t, err)
	assert.Equal(t, "phone", main.Name)

	_, err = SetChatChannelArchived(main.ID, true, 0, nil)
	require.Error(t, err)
	require.NoError(t, ArchiveAgentGroup("phone"))
	_, _, err = AddChatPost(NewChatPost{ChannelID: main.ID, Author: "agt_1", Body: "late"})
	require.ErrorIs(t, err, ErrChatReadOnly)
	_, err = CreateChatChannel(NewChatChannel{GroupID: id, Name: "late", CreatedBy: "agt_1"})
	require.ErrorIs(t, err, ErrChatReadOnly)
	require.NoError(t, UnarchiveAgentGroup("phone"))
	post(t, main.ID, "", "agt_1", "back")

	quiet, err := CreateAgentGroup("quiet", "")
	require.NoError(t, err)
	require.NoError(t, ArchiveAgentGroup("quiet"))
	_, err = ChatMainChannel(quiet)
	require.ErrorIs(t, err, ErrChatChannelNotFound, "nothing is made in an archived group")
	_, err = ChatMainChannel(9999)
	require.ErrorIs(t, err, ErrChatChannelNotFound)
}

func TestChatChannelNamesAndLimit(t *testing.T) {
	setupTestDB(t)
	id, main := chatGroup(t, "team")
	create := func(name string, private bool) (*ChatChannel, error) {
		return CreateChatChannel(NewChatChannel{GroupID: id, Name: name, Private: private, CreatedBy: "agt_1", Limit: 2})
	}
	ui, err := create(" #Mobile-UI ", false)
	require.NoError(t, err)
	assert.Equal(t, "mobile-ui", ui.Name)
	assert.Equal(t, "team", ui.GroupName)
	for _, taken := range []string{"mobile-ui", "Team"} {
		_, err = create(taken, false)
		require.ErrorIs(t, err, ErrChatNameTaken, taken)
	}
	for _, bad := range []string{"", "#", "main", "a b", "a/b", "-x", "a:b", "a@b", strings.Repeat("x", 41)} {
		_, err = create(bad, false)
		var invalid *ChatInvalidError
		require.ErrorAs(t, err, &invalid, "%q", bad)
	}
	secret, err := create("förslag", true)
	require.NoError(t, err)
	assert.True(t, secret.Private)
	d, err := Open()
	require.NoError(t, err)
	var member string
	require.NoError(t, d.QueryRow(`SELECT participant FROM chat_members WHERE channel_id = ?`, secret.ID).Scan(&member))
	assert.Equal(t, "agt_1", member)

	_, err = create("third", false)
	var limit *ChatLimitError
	require.ErrorAs(t, err, &limit)
	archived, err := SetChatChannelArchived(ui.ID, true, 2, nil)
	require.NoError(t, err)
	assert.True(t, archived.ReadOnly())
	_, _, err = AddChatPost(NewChatPost{ChannelID: ui.ID, Author: "agt_1", Body: "x"})
	require.ErrorIs(t, err, ErrChatReadOnly)
	third, err := create("mobile-ui", false)
	require.NoError(t, err, "an archived channel leaves its name and its place")
	_, err = SetChatChannelArchived(ui.ID, false, 0, nil)
	require.ErrorIs(t, err, ErrChatNameTaken)
	_, err = SetChatChannelArchived(third.ID, true, 2, nil)
	require.NoError(t, err)
	_, err = SetChatChannelArchived(ui.ID, false, 2, nil)
	require.NoError(t, err)

	hindi, err := NormalizeChatChannelName("हिंदी")
	require.NoError(t, err)
	assert.Equal(t, "हिंदी", hindi)

	names := func(all bool) (out []string) {
		list, err := ListChatGroupChannels(id, all)
		require.NoError(t, err)
		for _, c := range list {
			out = append(out, c.Name)
		}
		return out
	}
	assert.Equal(t, []string{main.Name, "förslag", "mobile-ui"}, names(false))
	assert.Equal(t, []string{main.Name, "förslag", "mobile-ui", "mobile-ui"}, names(true))
}

func TestChatPostsAndThreads(t *testing.T) {
	setupTestDB(t)
	_, main := chatGroup(t, "team")
	_, other := chatGroup(t, "other")
	first := post(t, main.ID, "", "agt_1", "one")
	second := post(t, main.ID, "", ChatOperator, "two 👩‍💻\u200b")
	reply := post(t, main.ID, first.ID, "agt_2", "answer")
	assert.Equal(t, first.ID, reply.RootID)
	assert.Equal(t, first.ID, post(t, main.ID, reply.ID, "agt_1", "thanks").RootID, "any post of a thread names it")
	assert.Equal(t, []int64{1, 2, 3}, []int64{first.Seq, second.Seq, reply.Seq})
	post(t, main.ID, "", "agt_1", "three")

	list := func(p ChatPostPage) []string {
		posts, err := ListChatPosts(main.ID, p)
		require.NoError(t, err)
		return bodies(posts)
	}
	assert.Equal(t, []string{"two 👩‍💻\u200b", "three"}, list(ChatPostPage{Limit: 2}), "the newest, in order, without replies")
	assert.Equal(t, []string{"one"}, list(ChatPostPage{Limit: 2, Before: second.Seq}))
	assert.Equal(t, []string{"two 👩‍💻\u200b"}, list(ChatPostPage{Limit: 1, Forward: true, After: first.Seq}))
	assert.Equal(t, []string{"one"}, list(ChatPostPage{Limit: 1, Forward: true}), "from the start")
	replies, err := ListChatReplies(first.ID, ChatPostPage{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{"answer", "thanks"}, bodies(replies))
	d, err := Open()
	require.NoError(t, err)
	var threads, count, last int64
	require.NoError(t, d.QueryRow(`SELECT count(*), sum(replies), max(last_seq) FROM chat_threads`).Scan(&threads, &count, &last))
	assert.Equal(t, []int64{1, 2, 4}, []int64{threads, count, last})

	_, _, err = AddChatPost(NewChatPost{ChannelID: other.ID, ReplyTo: first.ID, Author: "agt_1", Body: "x"})
	require.ErrorIs(t, err, ErrChatPostNotFound, "a thread stays in its channel")
	for _, bad := range []string{"", " \n", "a\x00b", "\xff", strings.Repeat("x", ChatPostMaxBytes+1)} {
		_, _, err = AddChatPost(NewChatPost{ChannelID: main.ID, Author: "agt_1", Body: bad})
		var invalid *ChatInvalidError
		require.ErrorAs(t, err, &invalid)
	}
	got, err := GetChatChannel(main.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 5, got.LastSeq, "a refused post takes no number")
	assert.EqualValues(t, 5, got.Version)
	assert.Equal(t, 1, chatHits(t, "answer"))
}

func TestChatRetryPostsOnce(t *testing.T) {
	setupTestDB(t)
	_, main := chatGroup(t, "team")
	in := NewChatPost{ChannelID: main.ID, Author: "agt_1", Body: "once", Key: "k"}
	first, created, err := AddChatPost(in)
	require.NoError(t, err)
	assert.True(t, created)
	again, created, err := AddChatPost(in)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, first, again)

	changed := in
	changed.Body = "twice"
	_, _, err = AddChatPost(changed)
	require.ErrorIs(t, err, ErrChatKeyConflict)
	elsewhere := in
	elsewhere.ReplyTo = first.ID
	_, _, err = AddChatPost(elsewhere)
	require.ErrorIs(t, err, ErrChatKeyConflict)
	someoneElse := in
	someoneElse.Author = "agt_2"
	_, created, err = AddChatPost(someoneElse)
	require.NoError(t, err)
	assert.True(t, created, "a key is its author's own")

	require.NoError(t, ArchiveAgentGroup("team"))
	again, _, err = AddChatPost(in)
	require.NoError(t, err, "a retry is answered after the channel was closed")
	assert.Equal(t, first.ID, again.ID)
}

func TestChatNumbersAreInOrderUnderLoad(t *testing.T) {
	setupTestDB(t)
	_, main := chatGroup(t, "team")
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 40 {
		wg.Go(func() {
			// Each is sent twice, as a client that lost the answer would.
			in := NewChatPost{ChannelID: main.ID, Author: "agt_1", Body: fmt.Sprint("p", i), Key: fmt.Sprint(i)}
			a, _, err1 := AddChatPost(in)
			b, _, err2 := AddChatPost(in)
			if err := errors.Join(err1, err2); err != nil {
				errs <- err
			} else if a.ID != b.ID {
				errs <- fmt.Errorf("%s posted twice", in.Body)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	posts, err := ListChatPosts(main.ID, ChatPostPage{Limit: 100})
	require.NoError(t, err)
	require.Len(t, posts, 40)
	for i, p := range posts {
		assert.EqualValues(t, i+1, p.Seq)
		assert.Equal(t, p.Seq, p.Version)
	}
}

// Deleting a group keeps what was said, to be read, as its mail is kept.
func TestChatOfADeletedGroup(t *testing.T) {
	setupTestDB(t)
	id, main := chatGroup(t, "team")
	topic, err := CreateChatChannel(NewChatChannel{GroupID: id, Name: "ui", CreatedBy: "agt_1"})
	require.NoError(t, err)
	empty, err := CreateChatChannel(NewChatChannel{GroupID: id, Name: "empty", CreatedBy: "agt_1"})
	require.NoError(t, err)
	post(t, main.ID, "", "agt_1", "heliotrope")
	post(t, topic.ID, "", "agt_1", "kept")
	require.NoError(t, DeleteAgentGroup("team"))

	for _, c := range []*ChatChannel{main, topic} {
		c, err = GetChatChannel(c.ID)
		require.NoError(t, err)
		assert.True(t, c.GroupDeleted())
		assert.True(t, c.ReadOnly())
		assert.Equal(t, "team", c.GroupName)
		assert.Equal(t, id, c.FormerGroupID)
		_, _, err = AddChatPost(NewChatPost{ChannelID: c.ID, Author: "agt_1", Body: "x"})
		require.ErrorIs(t, err, ErrChatReadOnly)
	}
	_, err = SetChatChannelArchived(topic.ID, false, 0, nil)
	require.ErrorIs(t, err, ErrChatReadOnly)
	_, err = GetChatChannel(empty.ID)
	require.ErrorIs(t, err, ErrChatChannelNotFound)
	assert.Equal(t, 1, chatHits(t, "heliotrope"))

	_, again := chatGroup(t, "team")
	assert.NotEqual(t, main.ID, again.ID, "a new group of the same name starts empty")
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`DELETE FROM chat_channels WHERE id = ?`, main.ID)
	require.NoError(t, err)
	assert.Zero(t, chatHits(t, "heliotrope"), "posts removed with their channel leave the index too")
}

// A topic cannot come back under the name that its group has by now.
func TestChatChannelIsNotUnarchivedOverTheMainOne(t *testing.T) {
	setupTestDB(t)
	id, _ := chatGroup(t, "team")
	ui, err := CreateChatChannel(NewChatChannel{GroupID: id, Name: "ui", CreatedBy: "agt_1"})
	require.NoError(t, err)
	_, err = SetChatChannelArchived(ui.ID, true, 0, nil)
	require.NoError(t, err)
	_, err = RenameAgentGroup("team", "UI", "")
	require.NoError(t, err)
	_, err = SetChatChannelArchived(ui.ID, false, 0, nil)
	require.ErrorIs(t, err, ErrChatNameTaken)
}

// What shows in a channel of its group (the name, archived or not) raises the
// channel's version, and an update that changes neither does not.
func TestChatVersionFollowsTheGroup(t *testing.T) {
	setupTestDB(t)
	_, c := chatGroup(t, "team")
	version := func() int64 {
		got, err := GetChatChannel(c.ID)
		require.NoError(t, err)
		return got.Version
	}
	before := version()
	_, err := RenameAgentGroup("team", "crew", "")
	require.NoError(t, err)
	assert.Equal(t, before+1, version())
	require.NoError(t, ArchiveAgentGroup("crew"))
	require.NoError(t, ArchiveAgentGroup("crew"))
	assert.Equal(t, before+2, version())
	require.NoError(t, UnarchiveAgentGroup("crew"))
	assert.Equal(t, before+3, version())
}

func TestChatEditChannel(t *testing.T) {
	setupTestDB(t)
	id, main := chatGroup(t, "team")
	c, err := CreateChatChannel(NewChatChannel{GroupID: id, Name: "ui", CreatedBy: ChatOperator})
	require.NoError(t, err)
	_, err = CreateChatChannel(NewChatChannel{GroupID: id, Name: "api", CreatedBy: ChatOperator})
	require.NoError(t, err)
	name, taken, descr := "UI", "api", "how it looks"
	got, err := EditChatChannel(c.ID, &name, &descr)
	require.NoError(t, err)
	assert.Equal(t, "how it looks", got.Descr)
	assert.Equal(t, c.Version+1, got.Version)
	_, err = EditChatChannel(c.ID, &taken, nil)
	assert.ErrorIs(t, err, ErrChatNameTaken)
	got, err = EditChatChannel(main.ID, nil, &descr)
	require.NoError(t, err)
	assert.Equal(t, "team", got.Name)
	_, err = EditChatChannel(main.ID, &name, nil)
	assert.Error(t, err)
}

// A thread waits for whom it asks until they post in it, and a done one waits
// for nobody.
func TestChatThreadState(t *testing.T) {
	setupTestDB(t)
	_, main := chatGroup(t, "team")
	add := func(in NewChatPost) *ChatPost {
		t.Helper()
		in.ChannelID, in.Body = main.ID, "text"
		p, _, err := AddChatPost(in)
		require.NoError(t, err)
		return p
	}
	version := func() int64 {
		c, err := GetChatChannel(main.ID)
		require.NoError(t, err)
		return c.Version
	}
	state := func(p *ChatPost) ChatThread {
		t.Helper()
		of, err := ChatThreadsOf([]*ChatPost{p})
		require.NoError(t, err)
		return of[p.ID]
	}
	q := add(NewChatPost{Author: "agt_1", WaitsFor: ChatOperator})
	assert.Equal(t, ChatOperator, state(q).WaitsFor)
	assert.Zero(t, state(q).Replies)
	assert.True(t, state(q).LastAt.IsZero())
	mentions, err := ChatMentionsOf([]*ChatPost{q})
	require.NoError(t, err)
	assert.Equal(t, []ChatMention{{Participant: ChatOperator}}, mentions[q.ID], "asking names")

	add(NewChatPost{Author: "agt_2", ReplyTo: q.ID})
	add(NewChatPost{Author: ChatOperator, ReplyTo: q.ID, Source: "cron"})
	assert.Equal(t, ChatOperator, state(q).WaitsFor, "neither somebody else's post nor a notice answers")
	assert.False(t, state(q).LastAt.IsZero())
	answer := add(NewChatPost{Author: ChatOperator, ReplyTo: q.ID})
	assert.Equal(t, answer.CreatedAt, state(q).LastAt)
	assert.Empty(t, state(q).WaitsFor)
	assert.Equal(t, 3, state(q).Replies)
	assert.Equal(t, version(), state(q).Version, "a reader who asks for changes sees it")

	add(NewChatPost{Author: "agt_1", ReplyTo: q.ID, WaitsFor: "agt_2"})
	waiting, err := ListChatWaiting("agt_2")
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	add(NewChatPost{Author: "agt_1", ReplyTo: q.ID, Done: true})
	assert.True(t, state(q).Done)
	waiting, err = ListChatWaiting("")
	require.NoError(t, err)
	assert.Empty(t, waiting)
	add(NewChatPost{Author: "agt_2", ReplyTo: q.ID})
	assert.True(t, state(q).Done, "a remark does not open it")
	before := version()
	_, err = SetChatThreadDone(q.ID, "agt_2", true)
	require.NoError(t, err)
	assert.Equal(t, before, version(), "nothing changed")
	open, err := SetChatThreadDone(q.ID, "agt_2", false)
	require.NoError(t, err)
	assert.False(t, open.Done)
	assert.Equal(t, before+1, version())
	add(NewChatPost{Author: "agt_1", ReplyTo: q.ID, Done: true})
	add(NewChatPost{Author: "agt_1", ReplyTo: q.ID, WaitsFor: "agt_2"})
	assert.False(t, state(q).Done, "a new question opens it")

	for _, bad := range []NewChatPost{{Author: "a", WaitsFor: "a"}, {Author: "a", Done: true}, {Author: "a", ReplyTo: q.ID, Done: true, WaitsFor: "b"}} {
		bad.ChannelID, bad.Body = main.ID, "x"
		_, _, err := AddChatPost(bad)
		var invalid *ChatInvalidError
		require.ErrorAs(t, err, &invalid)
	}
}

func TestChatEditAndDelete(t *testing.T) {
	setupTestDB(t)
	_, main := chatGroup(t, "team")
	p, _, err := AddChatPost(NewChatPost{ChannelID: main.ID, Author: "agt_1", Body: "secret apple", Mentions: []string{"agt_1", "agt_2"}, WaitsFor: "agt_2", Key: "k"})
	require.NoError(t, err)
	named := func() []string {
		m, err := ChatMentionsOf([]*ChatPost{p})
		require.NoError(t, err)
		var out []string
		for _, who := range m[p.ID] {
			out = append(out, who.Participant)
		}
		return out
	}
	assert.Equal(t, []string{"agt_2"}, named(), "nobody names themselves")
	edited, err := EditChatPost(p.ID, "pear", []string{"agt_3"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "pear", edited.Body)
	assert.False(t, edited.EditedAt.IsZero())
	assert.Equal(t, p.Seq, edited.Seq)
	assert.Greater(t, edited.Version, p.Version)
	assert.Equal(t, []string{"agt_2", "agt_3"}, named(), "whom it asks stays named")
	assert.Zero(t, chatHits(t, "apple"))
	assert.Equal(t, 1, chatHits(t, "pear"))
	_, _, err = AddChatPost(NewChatPost{ChannelID: main.ID, Author: "agt_1", Body: "other", Key: "k"})
	require.ErrorIs(t, err, ErrChatKeyConflict, "also after an edit")
	reply := post(t, main.ID, p.ID, "agt_2", "yes")
	_, err = EditChatPost(p.ID, "pears", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"agt_2"}, named(), "also once they answered")
	edited, err = EditChatPost(p.ID, "pear", []string{"agt_3"}, nil)
	require.NoError(t, err)
	_, err = DeleteChatPost(reply.ID, "agt_2")
	require.NoError(t, err)
	open, err := GetChatPost(p.ID)
	require.NoError(t, err)
	assert.Greater(t, open.Version, edited.Version, "the question has no answer any more")
	edited = open
	same, err := EditChatPost(p.ID, "pear", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, edited, same)

	gone, err := DeleteChatPost(p.ID, "agt_1")
	require.NoError(t, err)
	assert.Empty(t, gone.Body)
	assert.False(t, gone.DeletedAt.IsZero())
	assert.Empty(t, named())
	assert.Zero(t, chatHits(t, "pear"))
	waiting, err := ListChatWaiting("")
	require.NoError(t, err)
	assert.Empty(t, waiting, "a question that is gone waits for nobody")
	again, err := DeleteChatPost(p.ID, "agt_1")
	require.NoError(t, err)
	assert.Equal(t, gone, again)
	// Also a question asked in an answer, or one that others remarked on.
	root := post(t, main.ID, "", "agt_1", "root")
	ask := func(replyTo string) *ChatPost {
		q, _, err := AddChatPost(NewChatPost{ChannelID: main.ID, ReplyTo: replyTo, Author: "agt_1", Body: "?", WaitsFor: "agt_2"})
		require.NoError(t, err)
		return q
	}
	inThread, top := ask(root.ID), ask("")
	remark := post(t, main.ID, top.ID, "agt_3", "hm")
	_, err = DeleteChatPost(remark.ID, "agt_3")
	require.NoError(t, err)
	waiting, err = ListChatWaiting("agt_2")
	require.NoError(t, err)
	assert.Len(t, waiting, 2, "a remark did not ask")
	for _, q := range []*ChatPost{inThread, top} {
		_, err = DeleteChatPost(q.ID, "agt_1")
		require.NoError(t, err)
	}
	waiting, err = ListChatWaiting("")
	require.NoError(t, err)
	assert.Empty(t, waiting)
	var invalid *ChatInvalidError
	_, err = EditChatPost(p.ID, "back", nil, nil)
	require.ErrorAs(t, err, &invalid)

	live := post(t, main.ID, "", "agt_1", "x")
	require.NoError(t, ArchiveAgentGroup("team"))
	_, err = EditChatPost(live.ID, "y", nil, nil)
	require.ErrorIs(t, err, ErrChatReadOnly)
	_, err = DeleteChatPost(live.ID, "agt_1")
	require.ErrorIs(t, err, ErrChatReadOnly)
	_, err = SetChatThreadDone(live.ID, "agt_1", true)
	require.ErrorIs(t, err, ErrChatReadOnly)
}

// A reader who keeps asking from where it was sees every change once it is
// made, page by page, and none before.
func TestChatChanges(t *testing.T) {
	setupTestDB(t)
	_, main := chatGroup(t, "team")
	at := int64(0)
	changes := func(root string, after int64, limit int) ([]string, int64, bool) {
		t.Helper()
		c, err := GetChatChannel(main.ID)
		require.NoError(t, err)
		posts, next, more, err := ListChatChanges(c, root, after, limit, false)
		require.NoError(t, err)
		return bodies(posts), next, more
	}
	news := func(root string) []string {
		t.Helper()
		got, next, more := changes(root, at, 50)
		assert.False(t, more)
		at = next
		return got
	}
	a, b, c := post(t, main.ID, "", "agt_1", "a"), post(t, main.ID, "", "agt_1", "b"), post(t, main.ID, "", "agt_1", "c")
	assert.Equal(t, []string{"a", "b", "c"}, news(""))
	assert.Empty(t, news(""))

	since := at
	reply := post(t, main.ID, b.ID, "agt_2", "r")
	assert.Equal(t, []string{"b"}, news(""), "a new answer changes the post it is under")
	at = since
	assert.Equal(t, []string{"r"}, news(b.ID))
	_, err := EditChatPost(a.ID, "a2", nil, nil)
	require.NoError(t, err)
	_, err = SetChatThreadDone(c.ID, "agt_1", true)
	require.NoError(t, err)
	since = at
	assert.Equal(t, []string{"a2", "c"}, news(""))
	_, err = DeleteChatPost(b.ID, "agt_1")
	require.NoError(t, err)
	assert.Equal(t, []string{""}, news(""))
	_, err = DeleteChatPost(reply.ID, "agt_2")
	require.NoError(t, err)
	assert.Empty(t, news(""), "the channel does not show the text of an answer")

	var all []string
	for more := true; more; {
		var got []string
		got, since, more = changes("", since, 1)
		all = append(all, got...)
	}
	assert.Equal(t, []string{"a2", "c", ""}, all)
	assert.Equal(t, at, since)
	_, err = RenameAgentGroup("team", "crew", "")
	require.NoError(t, err)
	old, err := GetChatChannel(main.ID)
	require.NoError(t, err)
	post(t, main.ID, "", "agt_1", "late")
	posts, next, more, err := ListChatChanges(old, "", at, 50, false)
	require.NoError(t, err)
	assert.Empty(t, posts, "what came after the channel was read waits for the next call")
	assert.False(t, more)
	assert.Equal(t, old.Version, next)
	got, next, _ := changes("", next, 50)
	assert.Equal(t, []string{"late"}, got)
	got, next, _ = changes("", next, 50)
	assert.Empty(t, got)
	assert.Greater(t, next, at, "the channel itself changed")
}

func TestChatMembersAndDirectChannels(t *testing.T) {
	setupTestDB(t)
	id, main := chatGroup(t, "team")
	private, err := CreateChatChannel(NewChatChannel{GroupID: id, Name: "plans", Private: true, CreatedBy: "agt_1"})
	require.NoError(t, err)
	set := func(channel, who string, member bool) bool {
		t.Helper()
		before, err := GetChatChannel(channel)
		require.NoError(t, err)
		changed, err := SetChatMember(channel, who, "agt_1", member, who == "agt_9")
		require.NoError(t, err)
		after, err := GetChatChannel(channel)
		require.NoError(t, err)
		assert.Equal(t, changed, after.Version > before.Version)
		return changed
	}
	assert.True(t, set(private.ID, "agt_2", true))
	assert.False(t, set(private.ID, "agt_2", true))
	assert.True(t, set(main.ID, "agt_9", true), "a guest")
	of, err := ListChatChannelsOf("agt_9", false)
	require.NoError(t, err)
	require.Len(t, of, 1)
	assert.Equal(t, main.ID, of[0].ID)
	of, err = ListChatChannelsOf("agt_2", false)
	require.NoError(t, err)
	assert.Empty(t, of, "in it through the group")
	changed, err := SetChatMember(private.ID, "agt_2", "agt_1", true, true)
	require.NoError(t, err)
	assert.True(t, changed, "invited again, as a guest")
	assert.True(t, set(private.ID, "agt_2", false))
	assert.False(t, set(private.ID, "agt_2", false))

	_, err = ChatDirectChannel("agt_1", "agt_2", false)
	require.ErrorIs(t, err, ErrChatChannelNotFound)
	var wg sync.WaitGroup
	made := make([]string, 8)
	for i := range made {
		wg.Go(func() {
			from, to := "agt_1", "agt_2"
			if i%2 == 1 {
				from, to = to, from
			}
			if c, err := ChatDirectChannel(from, to, true); assert.NoError(t, err) {
				made[i] = c.ID
			}
		})
	}
	wg.Wait()
	for _, id := range made {
		assert.Equal(t, made[0], id, "one channel for the two, whoever starts")
	}
	listed, err := ListChatDirectChannels()
	require.NoError(t, err)
	assert.Empty(t, listed, "nothing was written yet")
	post(t, made[0], "", "agt_1", "hi")
	listed, err = ListChatDirectChannels()
	require.NoError(t, err)
	assert.Len(t, listed, 1)
	var invalid *ChatInvalidError
	_, err = SetChatMember(made[0], "agt_3", "agt_1", true, false)
	require.ErrorAs(t, err, &invalid)
	_, err = ChatDirectChannel("agt_1", "agt_1", true)
	require.ErrorAs(t, err, &invalid)
	require.NoError(t, ArchiveAgentGroup("team"))
	_, err = SetChatMember(private.ID, "agt_3", "agt_1", true, false)
	require.ErrorIs(t, err, ErrChatReadOnly)
}
