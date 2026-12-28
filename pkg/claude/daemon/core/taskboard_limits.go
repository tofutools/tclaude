package core

// TaskboardLimitNote is what a write's answer says of a limit it met.
type TaskboardLimitNote struct {
	// Lane is in_progress or a column slug; Label names it ("In progress").
	Lane  string `json:"lane"`
	Label string `json:"label"`
	Max   int    `json:"max"`
	// Count is how many tasks were in the lane (the assignee's, per
	// assignee) before the change.
	Count int    `json:"count"`
	Per   string `json:"per"`
	// Action is queued, warned, or over (the operator went over the limit).
	Action string `json:"action"`
	// Position is the task's place in line, from 1, when queued.
	Position int `json:"position,omitempty"`
}

const TaskboardLimitQueued = "queued"

// Queued reports whether the note is of a task put in line.
func (n *TaskboardLimitNote) Queued() bool { return n != nil && n.Action == TaskboardLimitQueued }
