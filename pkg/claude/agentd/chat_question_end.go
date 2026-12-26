package agentd

import (
	"net/http"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Ending a question without an answer (db/chat_question_end.go).

// chatAskedJSON is on a question. It follows from the thread, as chatChoicesJSON does.
type chatAskedJSON struct {
	// To is who is asked.
	To chatParticipant `json:"to"`
	// Ended: no answer is needed any more.
	Ended *chatEndedJSON `json:"ended,omitempty"`
	// Words: it was answered in words, and nothing is picked.
	Words bool `json:"words,omitempty"`
	// CanEnd and CanReopen are the reader's.
	CanEnd    bool `json:"can_end,omitempty"`
	CanReopen bool `json:"can_reopen,omitempty"`
}

type chatEndedJSON struct {
	By  chatParticipant `json:"by"`
	Why string          `json:"why,omitempty"`
	At  string          `json:"at"`
}

func chatQuestionViews(by chatCaller, p *db.ChatPost) (*chatChoicesJSON, *chatAskedJSON, error) {
	if p.Asks == "" || !p.DeletedAt.IsZero() {
		return nil, nil, nil
	}
	state, err := db.ChatQuestionStateOf(p)
	if err != nil {
		return nil, nil, err
	}
	mine := by.ID == p.Asks || by.ID == p.Author && p.Source == ""
	asked := &chatAskedJSON{To: chatParticipant{ID: p.Asks, Name: chatParticipantName(p.Asks)}, Words: state.Words}
	if p.IsEnded() {
		asked.Words, asked.CanReopen = false, mine && !state.Done
		asked.Ended = &chatEndedJSON{By: chatParticipant{ID: p.Ended.By, Name: chatParticipantName(p.Ended.By)}, Why: p.Ended.Why, At: p.Ended.At}
	} else {
		asked.CanEnd = mine && !state.Done && !state.Words && state.Picked == nil
	}
	if p.Choices == nil {
		return nil, asked, nil
	}
	choices := &chatChoicesJSON{Options: p.Choices.Options, Multi: p.Choices.Multi, Recommend: p.Choices.Recommend,
		Asked: p.Asks, CanPick: state.CanPick && by.ID == p.Asks}
	if answer := state.Picked; answer != nil {
		choices.Picked, choices.PickedBy, choices.Answer = answer.Pick.Options, answer.Author, answer.ID
	}
	return choices, asked, nil
}

// chatEndedLine says to an agent that reads the question that it needs no answer.
func chatEndedLine(p *db.ChatPost) string {
	line := "\n(No answer is needed any more"
	if p.Ended.Why != "" {
		line += ": " + p.Ended.Why
	}
	return line + ")"
}

// handleChatQuestionEnd ends a question, or opens it again. Who is asked says so with an
// answer in the thread, which reaches who asked as any other; who asked does with a why,
// and else nobody is told.
func handleChatQuestionEnd(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Question string `json:"question"`
		// End is false to open it again.
		End *bool  `json:"end"`
		Why string `json:"why"`
		// Key is that of the answer.
		Key string `json:"key"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	why := strings.TrimSpace(body.Why)
	if body.End == nil || !*body.End && why != "" {
		writeError(w, http.StatusBadRequest, "invalid_arg", "send end, true or false; why goes with true")
		return
	}
	p, c, err := chatPostToAnswer(r, by, body.Question)
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	if !requireChatPost(w, r, by, c) {
		return
	}
	out := map[string]any{"question": p.ID, "ended": *body.End}
	switch asked := by.ID == p.Asks; {
	case *body.End && !p.IsEnded() && (asked || why != ""):
		setAuditDetail(r, "ended a question")
		text := "I don't need an answer any more"
		if asked {
			text = "Not relevant any more"
		}
		if why != "" {
			text += ": " + why
		} else {
			text += "."
		}
		sent, ok := sendChatPost(w, r, by, chatPostBody{Thread: p.Thread(), Body: text, Key: body.Key, ends: p.ID, endWhy: why}, &chatPostFiles{})
		if !ok {
			return
		}
		if !sent.created {
			// Sent before, and it may be open again since.
			if p, err = db.GetChatPost(p.ID); err != nil {
				writeChatError(w, err)
				return
			}
			out["ended"] = p.IsEnded()
		}
		out["post"], out["seq"] = sent.post.ID, sent.post.Seq
	default:
		setAuditDetail(r, "ended a question or opened it again")
		if _, err := db.EndChatQuestion(p.ID, by.ID, why, *body.End); err != nil {
			writeChatError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}
