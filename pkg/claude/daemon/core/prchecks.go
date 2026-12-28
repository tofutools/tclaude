package core

// PrChecksSummary is the compact shape that rides the dashboard snapshot
// next to each PR badge — counts only, never the check list. The list is
// served on demand by /api/pr-checks so the 2s snapshot stays small even
// when a hundred agents each show a PR with fifty checks.
type PrChecksSummary struct {
	Total   int `json:"total"`
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`
	Skipped int `json:"skipped"`
	// State is the aggregate: passing|failing|pending|none. The badge
	// colours off this rather than re-deriving it from the counts.
	State string `json:"state"`
	// RunURL is where clicking the badge goes: the workflow run behind the
	// check that explains the badge's current state (see leadingRunURL).
	// Empty when no check offered one — the frontend then falls back to the
	// PR's own checks page.
	RunURL    string `json:"run_url,omitempty"`
	FetchedAt string `json:"fetched_at,omitempty"` // RFC3339
	// Incomplete marks a summary read from only part of the PR's checks:
	// GitHub reported Reported contexts and only Read of them were fetched
	// (the rest are past prChecksMaxRuns). The counts then cover the read
	// part only, State is never "failing" unless a read check failed, and
	// the badge shows a distinct "too many checks, see GitHub" indicator.
	Incomplete bool `json:"incomplete,omitempty"`
	Read       int  `json:"read,omitempty"`
	Reported   int  `json:"reported,omitempty"`
}
