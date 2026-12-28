package core

// ProcessGroupProcess is one saved process of a group, with what a one-click
// start needs: the start inputs it asks for and the program profiles the
// start must authorize.
type ProcessGroupProcess struct {
	TemplateID      string                     `json:"templateId"`
	Name            string                     `json:"name"`
	Ref             string                     `json:"ref"`
	Listed          bool                       `json:"listed"`
	Steps           int                        `json:"steps"`
	Params          []ProcessGroupProcessParam `json:"params"`
	ProgramProfiles []string                   `json:"programProfiles"`
	// AgentsLocked is the operator's lock on the template
	// (group_resource_locks.go).
	AgentsLocked bool `json:"agentsLocked,omitempty"`
	// Ran says the template has been run at least once: the editors then
	// keep its step ids, which runs, decisions and messages name.
	Ran bool `json:"ran,omitempty"`
}

type ProcessGroupProcessParam struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required"`
	Default     any    `json:"default,omitempty"`
	Description string `json:"description,omitempty"`
}
