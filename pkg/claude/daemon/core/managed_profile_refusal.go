package core

// ManagedRefusalSource names the automation a refusal stopped.
type ManagedRefusalSource struct {
	// Key identifies the automation for the first-refusal latch, e.g.
	// "trigger:12", "cron:3" or "process:<run id>".
	Key string
	// Label is how the notice names it, e.g. `trigger "pr-review"`.
	Label     string
	OwnerConv string
	// Process links the operator notice to its run, when set.
	RunID, NodeID, CommandID string
}
