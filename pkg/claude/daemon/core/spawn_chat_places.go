package core

// ChatPlaceJSON is a channel in which the task of a group's new agent can be a thread.
type ChatPlaceJSON struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	Name    string `json:"name"`
	Group   string `json:"group,omitempty"`
	Kind    string `json:"kind"`
	Private bool   `json:"private,omitempty"`
	// Linked: it is another group's, which a link opens to this one.
	Linked bool `json:"linked,omitempty"`
}

// ChatPlacesJSON are the channels of a group for the task of its new agent. Default is where it goes
// when nobody says: a channel's id, "none", or "" for a channel that is not among them.
type ChatPlacesJSON struct {
	Group   string          `json:"group"`
	Default string          `json:"default"`
	Places  []ChatPlaceJSON `json:"places"`
}
