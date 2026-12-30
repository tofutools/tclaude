package notify

import (
	"path/filepath"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// Sender is who a notification is from.
type Sender struct {
	// Session makes the desktop banner click-to-focus its terminal, "" for none.
	Session string
	// Conv is the agent's conversation, "" when it is no agent of this machine.
	Conv string
	// Title is what the desktop banner calls it.
	Title string
	// About and AboutTitle are the agent that a subject written by tclaude itself is about, and
	// what the subject calls it.
	About, AboutTitle string
}

// noNameInPush is what a push calls an agent that has neither a name nor a folder.
const noNameInPush = "An agent"

// PushName is what a push calls the sender. Titles for the dashboard and the desktop can come from
// what the conversation is about; a push names an agent by its own name, else by its folder.
func (s Sender) PushName() string {
	title := strings.TrimSpace(s.Title)
	// An agent whose name passes for the operator's is shown by its id, here too.
	if s.Conv == "" || title == s.Conv || strings.HasPrefix(title, "agt_") {
		if title == "" {
			return noNameInPush
		}
		return title
	}
	return pushNameOf(s.Conv, "")
}

// pushSubject is the subject with the agent that it is about called as in every push.
func (s Sender) pushSubject(subject string) string {
	if s.About == "" || s.AboutTitle == "" {
		return subject
	}
	return strings.Replace(subject, s.AboutTitle, Sender{Conv: s.About, Title: s.AboutTitle}.PushName(), 1)
}

// pushNameOf is the name that the agent of convID was given, else its folder's. cwd is its folder,
// "" when the caller doesn't know it.
func pushNameOf(convID, cwd string) string {
	if name := givenName(convID); name != "" {
		return name
	}
	if cwd == "" && convID != "" {
		if row, err := db.FindSessionByConvID(convID); err == nil && row != nil {
			cwd = row.Cwd
		}
	}
	if name := filepath.Base(cwd); cwd != "" && name != "." && name != string(filepath.Separator) {
		return name
	}
	return noNameInPush
}

// givenName is the agent's own name, "" when it has none. A summary or a first prompt is no name.
func givenName(convID string) string {
	if convID == "" {
		return ""
	}
	prompt := ""
	if row, err := db.GetConvIndex(convID); err == nil && row != nil {
		prompt = row.FirstPrompt
		if name := strings.TrimSpace(row.CustomTitle); name != "" && !beginsAlike(name, prompt) {
			return name
		}
	}
	if agent, err := db.GetAgentByConv(convID); err == nil && agent != nil {
		if name := strings.TrimSpace(agent.PendingName); name != "" && !beginsAlike(name, prompt) {
			return name
		}
	}
	return ""
}

// beginsAlike reports whether a title of several words is the beginning of the prompt: a harness
// can shorten the prompt to a title in a way that we don't recognise as one.
func beginsAlike(title, prompt string) bool {
	one := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	title, prompt = strings.TrimRight(one(title), " .…"), one(prompt)
	return strings.Contains(title, " ") && prompt != "" && (strings.HasPrefix(prompt, title) || strings.HasPrefix(title, prompt))
}
