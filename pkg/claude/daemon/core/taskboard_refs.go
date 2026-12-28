package core

// TaskboardRefPR is a pull request ref's status, the agent rows' PR shape
// (presentedPRView): its number, state and title, its CI summary and its
// reviews. Each is what the cache holds, and absent when it holds none.
type TaskboardRefPR struct {
	Number  int              `json:"number,omitempty"`
	State   string           `json:"state,omitempty"`
	Title   string           `json:"title,omitempty"`
	Checks  *PrChecksSummary `json:"checks,omitempty"`
	Reviews *PrReviewSummary `json:"reviews,omitempty"`
}

// TaskboardRefTracker is what a tracker said about a ref's issue at its
// last lookup: its title and status, and when.
type TaskboardRefTracker struct {
	Title     string `json:"title,omitempty"`
	Status    string `json:"status,omitempty"`
	FetchedAt string `json:"fetched_at,omitempty"`
}
