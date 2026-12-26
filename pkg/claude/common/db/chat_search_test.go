package db

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// found gives the texts of a search's posts, with what matched in [].
func found(t *testing.T, in ChatSearch) (texts []string) {
	t.Helper()
	if in.Limit == 0 {
		in.Limit = 20
	}
	hits, _, err := SearchChatPosts(context.Background(), in)
	require.NoError(t, err)
	for _, hit := range hits {
		var text strings.Builder
		for _, piece := range hit.Piece {
			if piece.Match {
				text.WriteString("[" + piece.Text + "]")
			} else {
				text.WriteString(piece.Text)
			}
		}
		texts = append(texts, text.String())
	}
	return texts
}

func TestSearchChatPosts_WordsAreWords(t *testing.T) {
	setupTestDB(t)
	_, c := chatGroup(t, "alpha")
	for _, body := range []string{"the Release-plan is ready AND signed", "blått eller grönt?", `see foo:bar *now* "quoted"`, "plan the release", "NOT that one"} {
		post(t, c.ID, "", "ann", body)
	}
	for text, want := range map[string][]string{
		"release plan":     {"[plan] the [release]", "the [Release]-[plan] is ready AND signed"},
		`"plan the"`:       {"[plan the] release"},
		`"release plan"`:   {"the [Release-plan] is ready AND signed"},
		"release-plan":     {"the [Release-plan] is ready AND signed"},
		"BLÅTT":            {"[blått] eller grönt?"},
		"grön":             {"blått eller [grönt]?"},
		"foo:bar":          {`see [foo:bar] *now* "quoted"`},
		"*now*":            {`see foo:bar *[now]* "quoted"`},
		`"quoted`:          {`see foo:bar *now* "[quoted]"`},
		"AND":              {"the Release-plan is ready [AND] signed"},
		"NOT that":         {"[NOT] [that] one"},
		"release OR plan":  nil,
		"relea":            {"plan the [release]", "the [Release]-plan is ready AND signed"},
		"relea plan":       nil, // only the last word can be a beginning
		"rel":              nil, // and not one this short
		`"relea"`:          nil,
		"body:release":     nil,
		"NEAR(release, 2)": nil,
		"release ^ - * ()": {"plan the [release]", "the [Release]-plan is ready AND signed"},
		"plan\x00 'the":    {"[plan] [the] release", "[the] Release-[plan] is ready AND signed"},
	} {
		assert.Equal(t, want, found(t, ChatSearch{Text: text}), text)
	}
	for text, want := range map[string][2]bool{"release": {true, false}, "rel": {true, true}, "a rel": {true, true}, `"rel"`: {true, false}, "* - ()": {false, false}, "": {false, false}} {
		ok, short := ChatSearchable(text)
		assert.Equal(t, want, [2]bool{ok, short}, text)
	}
}

func TestSearchChatPosts_WhereWhoAndWhen(t *testing.T) {
	setupTestDB(t)
	_, one := chatGroup(t, "alpha")
	_, two := chatGroup(t, "beta")
	d, err := Open()
	require.NoError(t, err)
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var ids []string
	for i, p := range []struct{ channel, author, body string }{{one.ID, "ann", "word 0"}, {two.ID, "bob", "word 1"}, {one.ID, "bob", "word 2"}, {two.ID, "ann", "word 3"}, {one.ID, "ann", "gone word 4"}} {
		id := post(t, p.channel, "", p.author, p.body).ID
		_, err := d.Exec(`UPDATE chat_posts SET created_at = ? WHERE id = ?`, dbTime(day.AddDate(0, 0, i)), id)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	_, err = d.Exec(`UPDATE chat_posts SET deleted_at = ? WHERE id = ?`, dbTime(day), ids[4])
	require.NoError(t, err)

	// The same with a word and without one, which are two queries.
	for _, text := range []string{"word", ""} {
		plain := func(in ChatSearch) []string {
			in.Text = text
			out := found(t, in)
			for i := range out {
				out[i] = strings.NewReplacer("[", "", "]", "").Replace(out[i])
			}
			return out
		}
		assert.Equal(t, []string{"word 3", "word 2", "word 1", "word 0"}, plain(ChatSearch{}), "newest first, no deleted one")
		assert.Equal(t, []string{"word 2", "word 0"}, plain(ChatSearch{Channels: []string{one.ID}}))
		assert.Empty(t, plain(ChatSearch{Channels: []string{}}), "no channel is not every channel")
		assert.Equal(t, []string{"word 2", "word 1"}, plain(ChatSearch{Authors: []string{"bob"}}))
		assert.Empty(t, plain(ChatSearch{Authors: []string{}}))
		assert.Equal(t, []string{"word 2"}, plain(ChatSearch{Authors: []string{"bob"}, Channels: []string{one.ID}}))
		assert.Equal(t, []string{"word 3", "word 2"}, plain(ChatSearch{Since: day.AddDate(0, 0, 2)}))
		assert.Equal(t, []string{"word 1", "word 0"}, plain(ChatSearch{Until: day.AddDate(0, 0, 2)}))
		assert.Equal(t, []string{"word 1"}, plain(ChatSearch{Since: day.Add(time.Hour), Until: day.AddDate(0, 0, 2)}))
		assert.Empty(t, plain(ChatSearch{Since: day.AddDate(1, 0, 0)}))
		assert.Empty(t, plain(ChatSearch{Until: day}))
		assert.Equal(t, []string{"word 1", "word 0"}, plain(ChatSearch{Before: ids[2]}))
		assert.Equal(t, []string{"word 1"}, plain(ChatSearch{Post: ids[1]}))

		_, more, err := SearchChatPosts(context.Background(), ChatSearch{Text: text, Limit: 4})
		require.NoError(t, err)
		assert.False(t, more)
		hits, more, err := SearchChatPosts(context.Background(), ChatSearch{Text: text, Limit: 3})
		require.NoError(t, err)
		assert.True(t, more)
		assert.Len(t, hits, 3)
	}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = SearchChatPosts(ended, ChatSearch{Text: "word", Limit: 20})
	assert.ErrorIs(t, err, context.Canceled)
}
