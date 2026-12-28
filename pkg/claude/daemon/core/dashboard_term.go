package core

import (
	"net/http"

	"github.com/gorilla/websocket"
)

// TermWSUpgrader upgrades the dashboard's terminal WebSocket requests.
// CheckOrigin always passes: checkDashboardAuth has already pinned the
// cookie + Origin (or accepted a pre-authed remote-mTLS request)
// before either WS handler reaches the upgrade, so a second Origin
// check here would only duplicate that logic — mirrors the equally
// permissive CheckOrigin in the former standalone `tclaude web` server.
var TermWSUpgrader = websocket.Upgrader{
	CheckOrigin:       func(r *http.Request) bool { return true },
	EnableCompression: true,
}

// UpgradeTerminalWebSocket carries response headers already written by the
// dashboard auth gate into Gorilla's hijacked 101 response. This is
// load-bearing for restart grace: Set-Cookie rotates an old session to the new
// process token during the WebSocket handshake.
func UpgradeTerminalWebSocket(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	return TermWSUpgrader.Upgrade(w, r, w.Header().Clone())
}
