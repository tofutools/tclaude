package agentd

import "net/http"

// The dashboard's own routes of the chat, behind its login.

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
		paths, err := chatSkill.Install()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "io", "the chat's skill could not be installed: "+err.Error())
			return
		}
		out.Paths = paths
	}
	state, err := chatSkill.State()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "io", "the chat's skill could not be read: "+err.Error())
		return
	}
	out.State = state
	writeJSON(w, http.StatusOK, out)
}

// GET /api/chat/live. The first message has every channel, so that whatever
// happened before the socket opened is seen too. While there is no channel at
// all, nothing is sent.
func handleDashboardChatLive(w http.ResponseWriter, r *http.Request) {
	if !checkDashboardAuth(w, r) {
		return
	}
	chatRoute(serveChatLive)(w, asDashboardHumanPeer(r))
}
