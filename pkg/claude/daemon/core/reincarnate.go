package core

// Short8 formats a conv-id for human output. Same shape as the
// `short` helper on the agent side; duplicated here so the daemon
// doesn't depend on the agent CLI package.
func Short8(s string) string {
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}
