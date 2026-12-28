package core

import (
	"time"
)

// BranchLinkTTL bounds how stale a cached branch-link entry may get
// before lookupBranchLink schedules a background refresh. The
// dashboard polls /api/snapshot every 2s; refreshing PR state on every
// poll would hammer `gh`, so the cache absorbs the gap. PR state
// changes rarely — 90s is fresh enough that a newly-opened PR appears
// within a poll or two, infrequent enough to stay cheap.
const BranchLinkTTL = 90 * time.Second
