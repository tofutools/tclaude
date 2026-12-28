package core

// PrReviewer is one reviewer's latest opinionated review.
type PrReviewer struct {
	Login       string `json:"login"`
	State       string `json:"state"` // approved|changes_requested|dismissed
	Bot         bool   `json:"bot,omitempty"`
	URL         string `json:"url,omitempty"`
	SubmittedAt string `json:"submitted_at,omitempty"`
}

// PrReviewSummary is both the cached blob and the snapshot shape. The
// reviewer list is small and bounded, so unlike CI checks it rides the
// snapshot directly and the hover panel needs no endpoint or GitHub call.
type PrReviewSummary struct {
	// Decision is GitHub's reviewDecision: approved|changes_requested|
	// review_required, or "" when the repository requires no reviews.
	Decision string `json:"decision,omitempty"`
	// Approved and ChangesRequested count human reviewers only. Bots are
	// listed in Reviewers but never make a PR look approved.
	Approved         int `json:"approved"`
	ChangesRequested int `json:"changes_requested"`
	// ReviewersKnown distinguishes "no reviews yet" from "reviewer list not
	// fetched yet", which render differently.
	ReviewersKnown     bool         `json:"reviewers_known,omitempty"`
	Reviewers          []PrReviewer `json:"reviewers,omitempty"`
	ReviewersFetchedAt string       `json:"reviewers_fetched_at,omitempty"`
	FetchedAt          string       `json:"fetched_at,omitempty"`
}

// Counts is the summary without who reviewed it. nil stays nil.
func (s *PrReviewSummary) Counts() *PrReviewSummary {
	if s == nil {
		return nil
	}
	return &PrReviewSummary{Decision: s.Decision, Approved: s.Approved, ChangesRequested: s.ChangesRequested, FetchedAt: s.FetchedAt}
}
