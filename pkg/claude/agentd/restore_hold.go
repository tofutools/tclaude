package agentd

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
)

// restore_hold.go is the daemon's side of a machine restored from a backup
// (package restorehold). While it is held, runServe starts none of its
// background work and every surface answers reads only. The launchers,
// federation and the scheduler also check the hold themselves, so that
// reaching one some other way changes nothing.

const restoreHoldPoll = time.Second

func announceRestoreHold(out io.Writer) {
	from := "a backup"
	if info, err := restorehold.Load(); err != nil {
		slog.Warn("restore hold: its record cannot be read; staying held", "error", err)
	} else {
		from = fmt.Sprintf("a backup of %s from %s", info.Host, info.BackupTime.Local().Format("2006-01-02 15:04"))
	}
	slog.Warn("agentd is held: this machine was restored from "+from, "release", "tclaude backup release-hold")
	fmt.Fprintf(out, "  ⚠ HELD: this machine was restored from %s.\n"+
		"    No agents, schedules or federation until `tclaude backup release-hold`.\n", from)
}

// restartOnRelease restarts the daemon once the hold is gone. A restart, not
// a late start: the work that was left out expects to start before the daemon
// serves its first request.
func restartOnRelease(stop <-chan struct{}) {
	go func() {
		t := time.NewTicker(restoreHoldPoll)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			}
			if restorehold.Held() {
				continue
			}
			slog.Info("restore hold released; restarting agentd")
			if _, err := requestDaemonRestart("restore hold released", false); err != nil {
				slog.Error("restore hold: could not restart; restart agentd by hand", "error", err)
			}
			return
		}
	}()
}

// heldAllowed are the requests that change nothing but who is signed in.
var heldAllowed = map[string]bool{
	"/dashboard/login":   true,
	"/api/auth/session":  true,
	"/v1/dashboard/open": true,
}

// refuseWhileHeld answers every request that could change something with 423
// while the machine is held. A WebSocket counts too: the ones agentd serves
// are terminals, which are opened with a GET and can start a shell.
func refuseWhileHeld(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (isMutatingMethod(r.Method) || websocket.IsWebSocketUpgrade(r)) && !heldAllowed[r.URL.Path] {
			if err := restorehold.Check(); err != nil {
				writeError(w, http.StatusLocked, "restore_held", err.Error())
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}
