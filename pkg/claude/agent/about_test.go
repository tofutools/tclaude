package agent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
)

func TestAboutStatusFrom(t *testing.T) {
	now := time.Date(2026, 3, 2, 13, 0, 0, 0, time.Local)
	at := func(day, hour, minute int) string {
		return time.Date(2026, 3, day, hour, minute, 0, 0, time.Local).Format(time.RFC3339)
	}
	for _, c := range []struct {
		text, until string
		want        agentwire.AboutStatus
	}{
		{"🎯 the address form", "", agentwire.AboutStatus{Emoji: "🎯", Text: "the address form"}},
		{":dart: the form", "", agentwire.AboutStatus{Emoji: "🎯", Text: "the form"}},
		{"eyes on the build", "", agentwire.AboutStatus{Text: "eyes on the build"}},
		{"🍽 lunch", "14:00", agentwire.AboutStatus{Emoji: "🍽️", Text: "lunch", Until: at(2, 14, 0)}},
		{"away", "12:30", agentwire.AboutStatus{Text: "away", Until: at(3, 12, 30)}},
		{"away", "90m", agentwire.AboutStatus{Text: "away", Until: at(2, 14, 30)}},
	} {
		got, err := aboutStatusFrom(c.text, c.until, now)
		require.NoError(t, err)
		assert.Equal(t, c.want, *got)
	}
	for _, bad := range [][2]string{{"", "14:00"}, {"away", "soon"}, {"away", "-2h"}} {
		_, err := aboutStatusFrom(bad[0], bad[1], now)
		assert.Error(t, err, bad)
	}
	assert.Equal(t, "14:00", agentwire.AboutTime(at(2, 14, 0), now))
	assert.Equal(t, "2026-03-04 14:00", agentwire.AboutTime(at(4, 14, 0), now))
}
