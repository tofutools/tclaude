package core

import (
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

func AboutStatusOf(a *db.About) *agentwire.AboutStatus {
	if !a.HasStatus(time.Now()) {
		return nil
	}
	return &agentwire.AboutStatus{Emoji: a.StatusEmoji, Text: a.StatusText, Until: Rfc3339(a.StatusUntil)}
}

// OperatorCalled is the operator for the eye of an agent: "Kari (operator)", or "operator"
// while they have not said a name.
func OperatorCalled() string {
	if name := db.OperatorName(); name != "" {
		return name + " (" + db.ChatOperator + ")"
	}
	return db.ChatOperator
}

// OperatorStatus is the operator's status for an agent that asks them something, nil for none.
func OperatorStatus() *agentwire.AboutStatus {
	a, err := db.GetAbout(db.ChatOperator)
	if err != nil {
		return nil
	}
	return AboutStatusOf(a)
}
