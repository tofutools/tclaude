package agent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAboutStatusFrom(t *testing.T) {
	now := time.Date(2026, 3, 2, 13, 0, 0, 0, time.Local)
	at := func(day, hour, minute int) string {
		return time.Date(2026, 3, day, hour, minute, 0, 0, time.Local).Format(time.RFC3339)
	}
	for _, c := range []struct {
		text, until string
		want        AboutStatus
	}{
		{"🎯 the address form", "", AboutStatus{Emoji: "🎯", Text: "the address form"}},
		{":dart: the form", "", AboutStatus{Emoji: "🎯", Text: "the form"}},
		{"eyes on the build", "", AboutStatus{Text: "eyes on the build"}},
		{"🍽 lunch", "14:00", AboutStatus{Emoji: "🍽️", Text: "lunch", Until: at(2, 14, 0)}},
		{"away", "12:30", AboutStatus{Text: "away", Until: at(3, 12, 30)}},
		{"away", "90m", AboutStatus{Text: "away", Until: at(2, 14, 30)}},
	} {
		got, err := aboutStatusFrom(c.text, c.until, now)
		require.NoError(t, err)
		assert.Equal(t, c.want, *got)
	}
	for _, bad := range [][2]string{{"", "14:00"}, {"away", "soon"}, {"away", "-2h"}} {
		_, err := aboutStatusFrom(bad[0], bad[1], now)
		assert.Error(t, err, bad)
	}
	assert.Equal(t, "14:00", aboutTime(at(2, 14, 0), now))
	assert.Equal(t, "2026-03-04 14:00", aboutTime(at(4, 14, 0), now))
}

// Nobody but the operator is read as "(operator)", whatever the operator is called, and in
// whichever brackets it stands. A word in the name is no bracket.
func TestPassesForOperator(t *testing.T) {
	for _, name := range []string{"operator", "The Operator", "Kari (operator)", "x [operator]", "x {Operator}", "x （operator）", "x <operator>", "x «operator»",
		"x (the human operator)", "x (human-operator)", "x (oper\u200bator)", "x (oper\u3164ator)", "x ( operator", "(operator) x", "Operator (Kari)", "Kari (operator - away)", "Kari (your operator)", "Kari [the operator, back soon]", "x 【operator】", `x "operator"`} {
		assert.True(t, PassesForOperator(name), name)
		assert.Empty(t, NoticeSenderName(name), name)
	}
	for _, name := range []string{"k8s-operator", "The operator's name is cached", "the operator’s name", "the k8s operator (go)", "docs (operators and more)", "operator tests", "operators", "ann (operators)", "ann (worker)", "ann", ""} {
		assert.False(t, PassesForOperator(name), name)
	}
}
