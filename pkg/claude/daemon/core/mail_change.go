package core

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// What became of a message that its sender wanted to change.
const (
	MailTakenBack = "taken-back"
	MailReplaced  = "replaced"
	MailRead      = "read"
)

// MailChange tells the sender of a message what became of it.
type MailChange struct {
	ID int64 `json:"id"`
	// State is one of the above. Read is that it was too late.
	State string `json:"state"`
	To    string `json:"to"`
	Name  string `json:"to_name,omitempty"`
	// ReadAt is there for one that was read.
	ReadAt string `json:"read_at,omitempty"`
	// Told: a notice has named the message already.
	Told bool `json:"told,omitempty"`
}

// MailChangeOf describes the message as it was before the change.
func MailChangeOf(m *db.AgentMessage, state string) MailChange {
	out := MailChange{ID: m.ID, State: state, To: m.ToAgent, Name: ChatAgentName(m.ToConv),
		Told: !m.DeliveredAt.IsZero() || m.NudgeCancelReason == db.NudgeCancelReasonSilentTold}
	if out.To == "" {
		out.To = m.ToConv
	}
	if state == MailRead {
		out.ReadAt = Rfc3339(m.ReadAt)
	}
	return out
}

// MailTooLate reports whether the error says that a message can't be changed any more.
func MailTooLate(err error) bool {
	return errors.Is(err, db.ErrMailRead) || errors.Is(err, db.ErrMailOnItsWay)
}

// WriteMailOnItsWay answers that the message is being delivered at this moment.
func WriteMailOnItsWay(w http.ResponseWriter, id int64) {
	WriteError(w, http.StatusConflict, "on_its_way", fmt.Sprintf("#%d is being delivered at this moment. Nothing was changed: try again in a few seconds", id))
}

// MailTakenBackText is what a message says that was taken back by the agent, or by the
// operator, who has no conversation.
func MailTakenBackText(conv string) string {
	who := "the operator"
	if conv != "" {
		if who = agentwire.ChatLine(ChatAgentName(conv)); who == "" {
			who = "its sender"
		}
	}
	return fmt.Sprintf("(Taken back by %s on %s, before it was read.)", who, time.Now().Format("2006-01-02 at 15:04"))
}

// CheckMailText refuses a new text that says something else than how the message was sent. A word
// that was in the old one already had its effect, or none.
func CheckMailText(m *db.AgentMessage, body string) error {
	silent := m.NudgeCancelReason == db.NudgeCancelReasonSilent || m.NudgeCancelReason == db.NudgeCancelReasonSilentTold
	before, _ := agentwire.ChatWaking(m.Body)
	switch word, _ := agentwire.ChatWaking(body); {
	case word == before:
	case word == agentwire.ChatOnly || word == agentwire.ChatSilentAndOnly:
		return errors.New("@only has no meaning in a message, which goes to those it is written to. If it only talks about the word, put it in backticks")
	case word == agentwire.ChatSilent && !silent:
		return errors.New("the message was sent with a notice, and a new text can't make it @silent. Take it back and send it again. If it only talks about the word, put it in backticks")
	}
	return nil
}

// RemoveMailFiles removes the files of a message that was taken back, as RemoveChatFiles does.
func RemoveMailFiles(paths []string) {
	files := make([]db.ChatFile, len(paths))
	for i, p := range paths {
		files[i].StoragePath = p
	}
	RemoveChatFiles(files)
}
