package agentd

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/agent"
)

// chatSkillJSON is the answer of /api/chat/skill: whether the agents have the chat's skill
// of this tclaude (agent.ChatSkillState), and after an install where it was written.
type chatSkillJSON struct {
	State string   `json:"state"`
	Paths []string `json:"paths,omitempty"`
}

// handleDashboardChatSkill reads the state with GET, and installs the skill with POST, as
// `tclaude setup --install-chat-skills` does. It works also while the chat is off, so that
// the skill can be there first.
func handleDashboardChatSkill(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	var out chatSkillJSON
	if r.Method == http.MethodPost {
		installed, err := agent.InstallChatSkills()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", "the chat's skill could not be installed: "+err.Error())
			return
		}
		for _, s := range installed {
			out.Paths = append(out.Paths, s.Path)
		}
	}
	state, err := agent.ChatSkillState()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "the chat's skill could not be read: "+err.Error())
		return
	}
	out.State = state
	writeJSON(w, http.StatusOK, out)
}
