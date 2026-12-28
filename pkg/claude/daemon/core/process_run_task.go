package core

// TaskProcessStart is how a taskboard change started a task's process: the
// run, or why none started.
type TaskProcessStart struct {
	Process string `json:"process"`
	Run     string `json:"run,omitempty"`
	Error   string `json:"error,omitempty"`
}
