package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestForkSet_NoteWritesOnlyWhatMatters(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	set, changed := ForkSet(nil).Note("f1", ForkWorking, "a ⑂ b", 0, now)
	assert.True(t, changed, "a new fork")
	_, changed = set.Note("f1", ForkWorking, "", 0, now.Add(10*time.Second))
	assert.False(t, changed, "another tool call of a working fork is no write")
	assert.Equal(t, "a ⑂ b", set["f1"].Name, "a name once known is kept")
	_, changed = set.Note("f1", ForkIdle, "", 0, now.Add(20*time.Second))
	assert.True(t, changed, "a status change")
	_, changed = set.Note("f1", ForkIdle, "", 0, now.Add(2*time.Minute))
	assert.True(t, changed, "Seen is refreshed once a minute")
	_, changed = set.Note("f1", ForkIdle, "", 42, now.Add(2*time.Minute))
	assert.True(t, changed, "a pid learned")
}

func TestForkSet_LiveDropsEndedForks(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	set := ForkSet{
		"fresh":   {Status: ForkWorking, Seen: now.Add(-time.Minute)},
		"stale":   {Status: ForkIdle, Seen: now.Add(-ForkTTL - time.Second)},
		"alive":   {Status: ForkIdle, PID: 10, Seen: now},
		"dead":    {Status: ForkWorking, PID: 11, Seen: now},
		"unknown": {Status: ForkInput, Seen: now},
	}
	live := set.Live(now, func(pid int) bool { return pid == 10 })
	assert.ElementsMatch(t, []string{"fresh", "alive", "unknown"}, keys(live))
	assert.Equal(t, 1, live.Working())
	assert.Equal(t, ForkWorking, live.Sorted()[0].Status, "working forks list first")
}

func TestForkSet_LiveTrustsALiveProcessPastTheTTL(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	set := ForkSet{
		"idle-for-hours": {Status: ForkIdle, PID: 10, Seen: now.Add(-5 * time.Hour)},
		"long-tool-call": {Status: ForkWorking, PID: 10, Seen: now.Add(-3 * time.Hour)},
		"pid-reused":     {Status: ForkIdle, PID: 10, Seen: now.Add(-ForkPIDTTL - time.Second)},
	}
	live := set.Live(now, func(int) bool { return true })
	assert.ElementsMatch(t, []string{"idle-for-hours", "long-tool-call"}, keys(live))
	assert.Equal(t, 1, live.Working())
}

func TestForkSet_LiveQuietPIDlessWorkerReadsIdle(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	set := ForkSet{
		"busy":  {Status: ForkWorking, Seen: now.Add(-time.Minute)},
		"quiet": {Status: ForkWorking, Seen: now.Add(-ForkStaleWorking - time.Second)},
	}
	live := set.Live(now, func(int) bool { return true })
	assert.Len(t, live, 2, "both are still listed")
	assert.Equal(t, ForkIdle, live["quiet"].Status, "a killed pid-less fork must not hold its parent until the TTL")
	assert.Equal(t, 1, live.Working())
}

func TestForkSet_EncodeRoundTrip(t *testing.T) {
	assert.Empty(t, ForkSet{}.Encode())
	assert.Nil(t, ParseForkSet(""))
	assert.Nil(t, ParseForkSet("{not json"))
	set := ForkSet{"f": {Name: "n", Status: ForkIdle, PID: 3, Seen: time.Unix(100, 0).UTC()}}
	assert.Equal(t, set, ParseForkSet(set.Encode()))
}

func keys(set ForkSet) []string {
	out := []string{}
	for k := range set {
		out = append(out, k)
	}
	return out
}
