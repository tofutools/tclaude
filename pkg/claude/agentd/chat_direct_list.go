package agentd

import (
	"net/http"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// handleChatDirectList closes a direct message in the operator's list, or notes that they
// opened it, which has it back there (db/chat_direct_list.go). Nobody else notices.
func handleChatDirectList(w http.ResponseWriter, r *http.Request, by chatCaller) {
	var body struct {
		Channel string `json:"channel"`
		Closed  bool   `json:"closed"`
		// Seq is the newest post that the operator knows of: what came after it still shows.
		Seq int64 `json:"seq"`
	}
	if !readChatBody(w, r, &body) {
		return
	}
	if !by.operator() {
		writeError(w, http.StatusForbidden, "auth", "only the operator has such a list")
		return
	}
	c, err := resolveChatChannel(r, by, body.Channel, false)
	if err != nil {
		writeChatError(w, err)
		return
	}
	auditChat(r, c)
	own, err := db.ChatDirectRows(by.ID, []string{c.ID})
	if err != nil {
		writeChatError(w, err)
		return
	}
	if _, ok := own[c.ID]; !ok {
		writeError(w, http.StatusBadRequest, "invalid_arg", "only a direct message of your own can be closed; a channel can be left")
		return
	}
	if body.Closed {
		err = db.CloseChatDirect(c.ID, by.ID, body.Seq)
	} else {
		err = db.OpenChatDirect(c.ID, by.ID)
	}
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"closed": body.Closed})
}
