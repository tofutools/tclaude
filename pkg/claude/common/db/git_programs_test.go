package db

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func checkGitProgram(t *testing.T, name string, now time.Time) GitProgramCheck {
	t.Helper()
	got, err := CheckGitPrograms([]GitProgram{{Repo: "/r", Kind: "hook", Name: name, Fingerprint: "f", Origin: now.Format(time.TimeOnly)}}, now)
	require.NoError(t, err)
	return got[0]
}

// What still turns up keeps its place; what was seen longest ago goes.
func TestCheckGitPrograms_LongestUnseenGoesFirst(t *testing.T) {
	setupTestDB(t)
	start := time.Unix(1_800_000_000, 0)
	first := checkGitProgram(t, "0", start)
	for i := 1; i < maxGitProgramsWaitingPerRepo; i++ {
		checkGitProgram(t, fmt.Sprint(i), start.Add(time.Duration(i)*time.Second))
	}
	seenAgain := checkGitProgram(t, "0", start.Add(gitProgramSeenEvery))
	assert.Equal(t, first.ID, seenAgain.ID)
	checkGitProgram(t, "new", start.Add(gitProgramSeenEvery+time.Second))
	list, err := ListGitPrograms(false)
	require.NoError(t, err)
	names := map[string]bool{}
	for _, p := range list {
		names[p.Name] = true
	}
	assert.Len(t, names, maxGitProgramsWaitingPerRepo)
	assert.True(t, names["0"] && names["new"])
	assert.False(t, names["1"])
}

// A database that can't be written keeps nothing back that is allowed.
func TestCheckGitPrograms_AllowedStaysSoWithoutWriting(t *testing.T) {
	setupTestDB(t)
	start := time.Unix(1_800_000_000, 0)
	p, err := AllowGitProgram(checkGitProgram(t, "a", start).ID, "f", start)
	require.NoError(t, err)
	require.NotNil(t, p)
	d, err := Open()
	require.NoError(t, err)
	_, err = d.Exec(`CREATE TRIGGER full_i BEFORE INSERT ON git_programs BEGIN SELECT RAISE(ABORT, 'full'); END`)
	require.NoError(t, err)
	later := start.Add(2 * gitProgramSeenEvery)
	assert.Equal(t, GitProgramCheck{ID: p.ID, Allowed: true}, checkGitProgram(t, "a", later))
	assert.Equal(t, GitProgramCheck{}, checkGitProgram(t, "b", later), "waits, but nobody can look at it")
}
