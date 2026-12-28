package core

import (
	"fmt"
)

// ChatConfirmWith are the commands for the agent that is to confirm.
func ChatConfirmWith(thread string) string {
	return fmt.Sprintf("with: tclaude agent chat confirm %s, or say what is missing: tclaude agent chat reopen %s \"…\"", thread, thread)
}
