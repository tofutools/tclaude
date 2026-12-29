package agentwire

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMuteTimes(t *testing.T) {
	var cases struct {
		Now   string
		Times [][2]string
		Not   []string
	}
	raw, err := os.ReadFile("testdata/mute_times.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &cases))
	const layout = "2006-01-02T15:04"
	now, err := time.ParseInLocation(layout, cases.Now, time.FixedZone("somewhere", 2*3600))
	require.NoError(t, err)
	read := func(words string) string {
		if length, ok := MuteLength(words); ok {
			return now.Add(length).Format(layout)
		}
		if at, ok := MuteClock(words, now); ok {
			return at.Format(layout)
		}
		return ""
	}
	for _, one := range cases.Times {
		assert.Equal(t, one[1], read(one[0]), "%q", one[0])
	}
	for _, words := range cases.Not {
		assert.Empty(t, read(words), "%q", words)
	}
}
