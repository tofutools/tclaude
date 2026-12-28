package core

import (
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// TaskboardQuestionView is a question on the wire: Waiting marks one whose
// asker is polling for the answer (ask-operator --wait) right now.
type TaskboardQuestionView struct {
	*db.GroupTaskQuestion
	Waiting bool `json:"waiting,omitempty"`
}
