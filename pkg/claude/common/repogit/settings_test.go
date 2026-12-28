package repogit

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSettings(t *testing.T) {
	parse := func(fields ...string) ([]Setting, error) { return parseSettings(strings.Join(fields, "\x00") + "\x00") }
	apples := []string{"unknown", "file:/Library/git-core/gitconfig", "credential.helper\nosxkeychain"}
	more := []string{"unknown", "file:/Library/git-core/gitconfig", "init.defaultbranch\nmain"}
	theirs := []string{"local", "file:config", "core.bare"}
	join := func(parts ...[]string) (all []string) {
		for _, p := range parts {
			all = append(all, p...)
		}
		return all
	}
	list, err := parse(join(apples, more, theirs)...)
	require.NoError(t, err)
	assert.Equal(t, []Setting{
		{Key: "credential.helper", Value: "osxkeychain", Origin: apples[1]},
		{Key: "init.defaultbranch", Value: "main", Origin: apples[1]},
		{Key: "core.bare", Value: "true", Origin: "file:config", Theirs: true},
	}, list, "Apple's git has a file without a scope")

	_, err = parse(join(apples, theirs, more)...)
	assert.Error(t, err, "whose it is can't be told any more")
	_, err = parse("other", "file:config", "core.bare\ntrue")
	assert.Error(t, err)
}
