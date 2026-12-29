package chat_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testdata/flowtest"
)

// Scenario: where a post is shown short the operator gets nothing of what it covers. An agent
// reads what was written.
func TestChatSpoiler_ShortTexts(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	first := h.Say(flowtest.ChatAnn, "The thief is ||the keeper||, says page nine")
	h.Send(flowtest.ChatBob, map[string]any{"thread": first.ID, "body": "Ready.\nspoiler> the ending\nHe hides it under the stairs."})
	long := h.Say(flowtest.ChatAnn, strings.Repeat("x", 100)+" ||"+strings.Repeat("secret ", 200)+"end||")

	for _, conv := range []string{"", flowtest.ChatBob} {
		covered := conv == ""
		text := h.Refs(conv, first.ID)[first.ID].Text
		list := h.Call(conv, http.MethodGet, "/v1/chat/threads?state=open", nil).Body.String()
		if covered {
			assert.Equal(t, "The thief is (spoiler), says page nine", text)
			assert.Contains(t, list, `Ready.\nSpoiler: the ending`)
		} else {
			assert.Equal(t, "The thief is ||the keeper||, says page nine", text)
		}
		assert.Equal(t, covered, !strings.Contains(list, "keeper"), list)
		assert.Equal(t, covered, !strings.Contains(list, "stairs"), list)
		assert.Equal(t, covered, !strings.Contains(h.Refs(conv, long.ID)[long.ID].Text, "secret"))
	}
}

// Scenario: the search finds what is covered, and tells the operator only that it is.
func TestChatSpoiler_Search(t *testing.T) {
	h := flowtest.NewChatFlow(t)
	h.Say(flowtest.ChatAnn, "The thief is ||the old keeper||, says page nine")
	h.Say(flowtest.ChatAnn, "Ready.\nspoiler>\nHe hides it under the stairs.")
	type piece struct {
		Text  string `json:"text"`
		Match bool   `json:"match"`
	}
	find := func(conv, word string) (text string, matched []string) {
		rec := h.Call(conv, http.MethodGet, "/v1/chat/search?messages=1&q="+word, nil)
		var out struct{ Hits []struct{ Piece []piece } }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
		require.Len(t, out.Hits, 1, rec.Body.String())
		for _, one := range out.Hits[0].Piece {
			text += one.Text
			if one.Match {
				matched = append(matched, one.Text)
			}
		}
		return text, matched
	}
	for word, want := range map[string]string{"keeper": "(spoiler)", "nine": "nine"} {
		text, matched := find("", word)
		assert.Equal(t, "The thief is (spoiler), says page nine", text)
		assert.Equal(t, []string{want}, matched)
	}
	// A cover that begins or ends right beside the piece of a long text.
	h.Say(flowtest.ChatAnn, strings.Repeat("||å|| é ", 60)+"lantern"+strings.Repeat(" é ||å||", 60))
	near, _ := find("", "lantern")
	assert.True(t, utf8.ValidString(near) && !strings.Contains(near, "\ufffd"), near)
	assert.NotContains(t, near, "å")
	text, matched := find("", "stairs")
	assert.NotContains(t, text, "hides")
	assert.Equal(t, []string{"(spoiler)"}, matched)
	text, matched = find(flowtest.ChatBob, "keeper")
	assert.Contains(t, text, "||the old keeper||")
	assert.Equal(t, []string{"keeper"}, matched)
}
