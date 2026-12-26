package emoji

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFind(t *testing.T) {
	for in, want := range map[string]string{
		"👀": "👀", "eyes": "👀", ":eyes:": "👀", " :EYES: ": "👀", "+1": "👍", "thumbsup": "👍",
		"\u2764": "\u2764\uFE0F", "\u2764\uFE0F": "\u2764\uFE0F", "👍🏽": "👍🏽", "👨‍👩‍👧": "👨‍👩‍👧", "🇸🇪": "🇸🇪", "1\u20e3": "1\uFE0F\u20e3",
		// The tone comes where the style was.
		"🕵🏽\u200d♂": "🕵🏽\u200d♂\uFE0F", "🕵\u200d♂": "🕵\uFE0F\u200d♂\uFE0F",
	} {
		got, ok := Find(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, "%q", in)
		assert.True(t, Is(got), "%q", got)
	}
	for _, in := range []string{"", " ", ":", "fine", "done", "1", "a👀", "👀 done", "👀👀", "👍🏽🏽", "👀🏽", "🏽", "\u200d", "\uFE0F", "<b>", strings.Repeat("👀", 50)} {
		got, ok := Find(in)
		assert.False(t, ok, "%q", in)
		assert.Empty(t, got, "%q", in)
	}
	assert.False(t, Is("eyes"))
	assert.False(t, Is("\u2764"))
	assert.Equal(t, "+1", Name("👍🏽"))
	assert.Empty(t, Name("x"))
}

// The list is one that Find can work with: every emoji and every name once.
func TestList(t *testing.T) {
	var groups []struct {
		Group  string      `json:"group"`
		Emojis [][3]string `json:"emojis"`
	}
	require.NoError(t, json.Unmarshal(JSON, &groups))
	keys, names := map[string]bool{}, map[string]string{}
	for _, g := range groups {
		assert.NotEmpty(t, g.Group)
		for _, e := range g.Emojis {
			key, tones, ok := keyOf(e[0])
			assert.True(t, ok && len(tones) == 0 && utf8.ValidString(e[0]), "%q", e[0])
			assert.False(t, keys[key], "%s is there twice", e[0])
			assert.True(t, Is(e[0]), "%q", e[0])
			keys[key] = true
			assert.NotEmpty(t, strings.Fields(e[1]), "%s has no name", e[0])
			for _, name := range strings.Fields(e[1]) {
				assert.Empty(t, names[name], "%s is the name of two", name)
				assert.Equal(t, strings.ToLower(name), name)
				names[name] = e[0]
			}
		}
	}
}
