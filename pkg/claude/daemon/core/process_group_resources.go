package core

type ProcessGroupDrawingBoard struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Editing      int    `json:"editing"` // agents with an open drawing board session
	AgentsLocked bool   `json:"agentsLocked,omitempty"`
}

type ProcessGroupPage struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Title        string `json:"title"`
	Owner        string `json:"owner"`
	Kind         string `json:"kind"`
	GroupOwned   bool   `json:"groupOwned,omitempty"`
	AgentsLocked bool   `json:"agentsLocked,omitempty"`
	// State is "open" for a live page, "closed" for one saved with the group
	// that no stage serves (pages_saved.go), with why and when.
	State        string `json:"state"`
	ClosedReason string `json:"closedReason,omitempty"`
	ClosedAt     string `json:"closedAt,omitempty"`
}
