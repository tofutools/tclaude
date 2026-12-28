package processseam

// RunRequest is a request to start a run.
type RunRequest struct {
	ID                       string            `json:"id,omitempty"`
	TemplateID               string            `json:"templateId"`
	Params                   map[string]string `json:"params,omitempty"`
	AuthorizeProgramProfiles []string          `json:"authorizeProgramProfiles"`
	// Group or Agent (at most one) binds the run's scope; neither leaves it
	// unscoped. Both accept the selectors the agent CLI uses elsewhere.
	Group string `json:"group,omitempty"`
	Agent string `json:"agent,omitempty"`
	// ExpectedRef and TemplateRef (at most one) pin a start to the version the
	// caller reviewed. With neither the run takes the template's head.
	// ExpectedRef refuses the start with process_run_template_moved when the
	// head is no longer that version; TemplateRef runs that stored version of
	// templateId even though a newer one exists, and only the operator may ask
	// for that.
	ExpectedRef string `json:"expectedRef,omitempty"`
	TemplateRef string `json:"templateRef,omitempty"`
	// Task runs the process for a board task (its id): the run is scoped to
	// the task's group unless an agent is named, the task's text and id are
	// its task and task_ref params, the task card shows its progress, and its
	// end settles the task (process_run_task.go).
	Task string `json:"task,omitempty"`
	// Overseer sets the run's overseer at start (an agent selector, or
	// "operator"); empty takes the default: the group's lead, else whoever
	// started the run.
	Overseer string `json:"overseer,omitempty"`
}
