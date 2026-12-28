package core

import (
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// NoticeNow and NoticeAfter are the clock, which tests move.
var NoticeNow = time.Now

var NoticeAfter = func(d time.Duration, f func()) { time.AfterFunc(d, f) }

// NoticeGap is the least time between two notices to one agent, 0 for none.
var NoticeGap = func() time.Duration {
	cfg, _ := config.Load()
	return cfg.NoticeGap()
}

// NoticeStartMax is how long mail waits for a harness that was just started to report
// anything at all.
var NoticeStartMax = 30 * time.Second

// HarnessStarting: the pane is there, but what is typed into it may be lost. Each launch
// stamps CreatedAt anew, so a LastHook from before it does not count.
func HarnessStarting(sess *db.SessionRow, now time.Time) bool {
	return NoticeGap() > 0 && !sess.LastHook.After(sess.CreatedAt) && now.Sub(sess.CreatedAt).Abs() < NoticeStartMax
}
