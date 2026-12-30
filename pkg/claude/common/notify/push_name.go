package notify

import (
	"cmp"
	"path/filepath"
	"regexp"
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
	// PushSubject is what a push gives as the subject, "" for the one that everything else gives.
	// tclaude sets it when a subject of its own holds more than a locked screen may show.
	PushSubject string
}

// noNameInPush is what a push calls an agent that has neither a name nor a folder.
const noNameInPush = "An agent"

// PushName is what a push calls the sender. Titles for the dashboard and the desktop can come from
// what the conversation is about; a push names an agent by its own name, else by its folder.
func (s Sender) PushName() string {
	title := strings.TrimSpace(s.Title)
	if s.Conv == "" {
		return cmp.Or(title, noNameInPush)
	}
	// An agent whose name passes for the operator's is shown by its id, here too.
	if id, err := db.AgentIDForConv(s.Conv); title != "" && (title == s.Conv || err == nil && title == id) {
		return title
	}
	return pushNameOf(s.Conv, "")
}

// pushNameOf is the name of the agent of convID when it is one word, else its folder's. cwd is its folder,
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

// givenName is the agent's own name, "" when it has none that a push shows: one short word, and not
// one that tclaude made up from the time, which says nothing. A longer name may be a sentence.
func givenName(convID string) string {
	if convID == "" {
		return ""
	}
	if row, err := db.GetConvIndex(convID); err == nil && row != nil {
		if name := strings.TrimSpace(row.CustomTitle); showsInPush(name) {
			return name
		}
	}
	if agent, err := db.GetAgentByConv(convID); err == nil && agent != nil {
		if name := strings.TrimSpace(agent.PendingName); showsInPush(name) {
			return name
		}
	}
	return ""
}

// pushWord is one short word of a script that puts spaces between its words, so no link, no path
// and no sentence.
var pushWord = regexp.MustCompile(`^[\p{Latin}\p{Greek}\p{Cyrillic}\p{M}\p{N}._-]{1,48}$`)

func showsInPush(name string) bool {
	return pushWord.MatchString(name) && !db.IsGeneratedAgentName(name)
}
