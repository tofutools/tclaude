package agentd

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/federation/stream"
	"github.com/tofutools/tclaude/pkg/federation/terminal"
)

// Only authentication failures remain HTTP errors: browser WebSockets cannot
// inspect refused upgrades. Operational refusals become bounded control frames.
func handleDashboardFederationTerminal(w http.ResponseWriter, r *http.Request) {
	mode := r.URL.Query().Get("mode")
	refusal := &peerViewResponse{header: make(http.Header)}
	if mode != "watch" && mode != "interactive" {
		writeError(refusal, 400, "invalid_arg", "mode must be watch or interactive")
	} else {
		q := r.URL.Query()
		// A shell names its peer, group and kind (and agent) directly.
		if q.Get("shell") == "" {
			q.Set("target", q.Get("agent")+"@"+q.Get("peer"))
		}
		if mode == "watch" {
			q.Set("read_only", "1")
		} else {
			q.Del("read_only")
		}
		copy := r.Clone(r.Context())
		u := *r.URL
		copy.URL = &u
		copy.URL.RawQuery = q.Encode()
		handleFederationTerminal(&dashboardTerminalResponse{peerViewResponse: refusal, real: w}, copy, true)
	}
	if refusal.status == 0 {
		return
	}
	ws, err := core.TermWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	var body struct {
		Code  string
		Error string
	}
	_ = json.Unmarshal(refusal.body.Bytes(), &body)
	reason := "error"
	switch refusal.status {
	case 403, 400:
		reason = "denied"
	case 404:
		reason = "denied"
		// The agent has no live pane on the peer and is not starting: the
		// remote counterpart of a local terminal's "not running" (4006).
		if body.Code == "not_running" {
			reason = "not_running"
		}
	case 429:
		reason = "limit"
	case 409:
		// The peer is launching the agent: the browser waits and retries.
		if body.Code == "starting" {
			reason = "starting"
		}
	case 502, 503, 504:
		reason = "offline"
	}
	if reason == "denied" || reason == "not_running" {
		auditAtOnce(r, refusal.status)
	} else {
		auditNothingDone(r) // the browser asks again
	}
	// "starting" and "not_running" say all the peer's refusal says.
	message := body.Error
	if reason == "starting" || reason == "not_running" {
		message = ""
	}
	_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = ws.WriteJSON(map[string]any{"type": "closed", "reason": reason, "message": message})
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, reason), time.Now().Add(time.Second))
}

type dashboardTerminalResponse struct {
	*peerViewResponse
	real http.ResponseWriter
}

func serveDashboardFederationTerminal(w http.ResponseWriter, r *http.Request, rt *fedRuntime, v *fedTerminalView, conn *stream.Conn, peer *db.FederationPeer, p proto.SessionOpenPayload) {
	if v.cols < 1 || v.rows < 1 || v.cols > 1000 || v.rows > 1000 {
		writeError(w, 502, "upgrade_required", "peer does not report pinned terminal dimensions; upgrade the peer")
		return
	}
	ws, err := core.TermWSUpgrader.Upgrade(w.(*dashboardTerminalResponse).real, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	ws.SetReadLimit(terminal.MaxPayload)
	var wsMu, streamMu, creditMu sync.Mutex
	outstanding := 0
	writeWS := func(kind int, body []byte) error {
		wsMu.Lock()
		defer wsMu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return ws.WriteMessage(kind, body)
	}
	control := func(body any) error {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		return writeWS(websocket.TextMessage, raw)
	}
	write := func(f terminal.Frame) error { streamMu.Lock(); defer streamMu.Unlock(); return terminal.Write(conn, f) }
	mode := "interactive"
	if p.ReadOnly {
		mode = "watch"
	}
	if control(map[string]any{"type": "hello", "mode": mode, "cols": v.cols, "rows": v.rows, "peer": peer.InstanceID, "agent": p.Agent, "viewer_id": v.ID, "files": v.files, "shared": v.shared, "others": v.others, "take_over": v.canTakeOver}) != nil {
		return
	}
	auditRowWritten(r)
	fedTerminalAudit("sessions.attach.open", "", peer.InstanceID, p.Agent, p.Group, "viewer="+v.ID+" browser mode="+mode, 200)
	defer fedTerminalAudit("sessions.attach.close", "", peer.InstanceID, p.Agent, p.Group, "viewer="+v.ID+" browser", 200)
	// Frames rely on the cached verdict; the ticker below refreshes it.
	gate := newFedAuthGate(func() string {
		trusted, _ := db.GetFederationPeer(peer.InstanceID)
		if trusted == nil {
			return "untrusted"
		}
		if !rt.sessionPeerOnline(peer.InstanceID) {
			return "offline"
		}
		cat, _, _ := fedCatalogFor(peer.InstanceID)
		return fedViewerTargetStatus(cat, p)
	})
	authorized := gate.allowed
	input := terminal.NewWindow()
	defer input.Close()
	var workers sync.WaitGroup
	stopped := make(chan string, 2)
	workers.Add(2)
	// Cleanup unblocks both readers, and input backpressure, before waiting.
	defer func() { input.Close(); _ = ws.Close(); _ = conn.Close(); workers.Wait() }()
	go func() {
		defer workers.Done()
		for {
			frame, err := terminal.Read(conn)
			if err != nil {
				reason := gate.refresh()
				if reason == "" {
					reason = "offline"
				}
				stopped <- reason
				return
			}
			if frame.Kind == terminal.Closed {
				reason := string(frame.Data)
				switch reason {
				case "exit", "reincarnated", "revoked", "untrusted", "kicked", fedTerminalTakenOver, "error":
				default:
					reason = "error"
				}
				stopped <- reason
				return
			}
			if reason := authorized(); reason != "" {
				stopped <- reason
				return
			}
			switch frame.Kind {
			case terminal.Output:
				creditMu.Lock()
				outstanding += len(frame.Data)
				overflow := outstanding > terminal.WindowSize
				creditMu.Unlock()
				if overflow {
					err = terminal.ErrProtocol
				} else {
					err = writeWS(websocket.BinaryMessage, frame.Data)
				}
			case terminal.Credit:
				var n int
				n, err = terminal.ParseNumber(frame.Data)
				if err == nil {
					err = input.Grant(n)
				}
			case terminal.Resize:
				var c, rows int
				c, rows, err = terminal.ParseSize(frame.Data)
				if err == nil {
					err = control(map[string]any{"type": "size", "cols": c, "rows": rows})
				}
			case terminal.Status:
				// What else is attached now; only a sharing view receives it.
				var status proto.SessionStatus
				if !v.shared || json.Unmarshal(frame.Data, &status) != nil {
					err = terminal.ErrProtocol
				} else {
					err = control(map[string]any{"type": "others", "others": sanitizeFedOthers(status.Others)})
				}
			default:
				err = terminal.ErrProtocol
			}
			if err != nil {
				stopped <- "error"
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		for {
			kind, body, err := ws.ReadMessage()
			if err != nil {
				stopped <- ""
				return
			}
			if kind == websocket.TextMessage {
				var control struct {
					Type       string
					Bytes      int
					Cols, Rows int
				}
				if json.Unmarshal(body, &control) == nil {
					if control.Type == "resize" {
						// A sharing view reports the size it could show; a pinned
						// view's fits stay in this browser.
						if !v.shared || control.Cols < 1 || control.Rows < 1 || control.Cols > 1000 || control.Rows > 1000 {
							continue
						}
						if authorized() == "" && write(terminal.Frame{Kind: terminal.Resize, Data: terminal.Size(control.Cols, control.Rows)}) == nil {
							continue
						}
						stopped <- "error"
						return
					}
					if control.Type == "credit" {
						creditMu.Lock()
						valid := control.Bytes > 0 && control.Bytes <= terminal.WindowSize && control.Bytes <= outstanding
						if valid {
							outstanding -= control.Bytes
						}
						creditMu.Unlock()
						if valid && authorized() == "" && write(terminal.Frame{Kind: terminal.Credit, Data: terminal.Number(control.Bytes)}) == nil {
							continue
						}
					}
				}
				stopped <- "error"
				return
			}
			if kind != websocket.BinaryMessage {
				stopped <- "error"
				return
			}
			if p.ReadOnly {
				continue
			}
			for len(body) > 0 {
				n, err := input.Take(min(len(body), 1024))
				if err != nil {
					stopped <- "error"
					return
				}
				if reason := authorized(); reason != "" {
					stopped <- reason
					return
				}
				if err = write(terminal.Frame{Kind: terminal.Input, Data: body[:n]}); err != nil {
					stopped <- "error"
					return
				}
				body = body[n:]
			}
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	reason := ""
loop:
	for {
		select {
		case reason = <-stopped:
			break loop
		case <-v.ctx.Done():
			reason = "offline"
			break loop
		case <-r.Context().Done():
			break loop
		case <-ticker.C:
			reason = gate.refresh()
			if reason != "" {
				break loop
			}
		}
	}
	// Remember the agent before the browser hears the closure: its redial
	// follows a relaunch through this memory (federation_terminal_follow.go).
	rt.rememberTerminalFollow(peer.InstanceID, p)
	if reason != "" {
		_ = control(map[string]any{"type": "closed", "reason": reason, "message": ""})
	}
	wsMu.Lock()
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, reason), time.Now().Add(time.Second))
	wsMu.Unlock()
}
