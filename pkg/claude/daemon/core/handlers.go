package core

// MaxSpawnAttachments caps how many attachment paths a single spawn may carry.
// The dashboard upload endpoint enforces its own per-batch caps; this is the
// daemon-side backstop on the spawn request itself so a hand-rolled caller
// can't balloon the briefing.
const MaxSpawnAttachments = 50
