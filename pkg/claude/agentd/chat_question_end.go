package agentd

import (
	"cmp"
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
	// CanEnd and CanReopen are the reader's, and CanDismiss is CanEnd for the one who is asked.
	CanEnd     bool `json:"can_end,omitempty"`
	CanDismiss bool `json:"can_dismiss,omitempty"`
	CanReopen  bool `json:"can_reopen,omitempty"`
}

type chatEndedJSON struct {
	By chatParticipant `json:"by"`
	// How is withdrawn, dismissed, or will_explain: dismissed, and what to do instead is said in
	// the thread.
	How string `json:"how"`
	Why string `json:"why,omitempty"`
	At  string `json:"at"`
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
		asked.Ended = &chatEndedJSON{By: chatParticipant{ID: p.Ended.By, Name: chatParticipantName(p.Ended.By)}, How: p.EndedHow(), Why: p.Ended.Why, At: p.Ended.At}
	} else {
		// Words settle a question without options. One with options stands there still, so whom it
		// asks can put it away.
		me := by.ID == p.Asks
		asked.CanEnd = mine && !state.Done && state.Picked == nil && (!state.Words || me && p.Choices != nil)
		asked.CanDismiss = asked.CanEnd && me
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

// chatWaitToHear is what an agent reads besides, when whom it asked will explain.
const chatWaitToHear = "(Wait for that explanation: it comes in this thread and reaches you. Do not choose or go on by yourself.)"

// chatEndedLine says to an agent that reads the question how it ended.
func chatEndedLine(p *db.ChatPost) string {
	line := "\n(No answer is needed any more"
	switch p.EndedHow() {
	case db.ChatEndDismissed:
		line = "\n(Dismissed, no option was chosen"
	case db.ChatEndWillExplain:
		line = "\n(Dismissed, no option was chosen; what to do instead is explained in the thread"
	}
	if p.Ended.Why != "" {
		line += ": " + p.Ended.Why
	}
	return line + ")"
}

// chatEndText is the post that ends the question.
func chatEndText(by chatCaller, p *db.ChatPost, explains bool, why string) string {
	if by.ID != p.Asks {
		return "I don't need an answer any more: " + why
	}
	name := cmp.Or(db.OperatorName(), "The operator")
	if !by.operator() {
		name = chatParticipantName(by.ID)
	}
	// A name wakes nobody.
	text := strings.ReplaceAll(name, "@", "") + " dismissed the question"
	if explains {
		text += " and will explain what to do instead"
	}
	text += "."
	if p.Choices != nil {
		text += " No option was chosen."
	}
	if why != "" {
		text += " Why: " + why
	}
	return text
}

// sendChatQuestionEnd ends an open question with an answer in its thread, which reaches who asked
// as any other.
func sendChatQuestionEnd(w http.ResponseWriter, r *http.Request, by chatCaller, p *db.ChatPost, explains bool, why, key string) (chatSent, bool) {
	if explains && by.ID != p.Asks {
		writeChatError(w, db.ErrChatNotAsked)
		return chatSent{}, false
	}
	return sendChatPost(w, r, by, chatPostBody{Thread: p.Thread(), Body: chatEndText(by, p, explains, why), Key: key,
		ends: p.ID, endWhy: why, endExplains: explains}, &chatPostFiles{})
}

// handleChatQuestionEnd ends a question, or opens it again. Who is asked says so with an
// answer in the thread; who asked does with a why, and else nobody is told.
func handleChatQuestionEnd(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Question string `json:"question"`
		// End is false to open it again.
		End *bool  `json:"end"`
		Why string `json:"why"`
		// Explain: who is asked will say in the thread what to do instead.
		Explain bool `json:"explain"`
		// Key is that of the answer.
		Key string `json:"key"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	why := strings.TrimSpace(body.Why)
	if body.End == nil || !*body.End && (why != "" || body.Explain) {
		writeError(w, http.StatusBadRequest, "invalid_arg", "send end, true or false; why and explain go with true")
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
	switch {
	case *body.End && !p.IsEnded() && (by.ID == p.Asks || why != "" || body.Explain):
		setAuditDetail(r, "ended a question")
		sent, ok := sendChatQuestionEnd(w, r, by, p, body.Explain, why, body.Key)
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
