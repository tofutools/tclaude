package session

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/GiGurra/boa/pkg/boa"
	"github.com/spf13/cobra"
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/common"
	"github.com/tofutools/tclaude/pkg/common/termtext"
)

type AttachParams struct {
	ID    string `pos:"true" help:"Session ID to attach to"`
	Force bool   `short:"f" long:"force" help:"Attach even if session already has clients attached"`
}

// WebTerminalAttachEnv marks a session attach whose terminal is rendered by
// the dashboard PTY bridge. That bridge uses the first terminal output as its
// attach-ready observation, so the CLI wrapper must not emit its ordinary
// banner or OSC title before tmux has attached and drawn a screen. The env var
// is scoped to the one exec'd attach command; it never changes native attaches.
const WebTerminalAttachEnv = "TCLAUDE_WEB_TERMINAL_ATTACH"

func isWebTerminalAttach() bool {
	return os.Getenv(WebTerminalAttachEnv) == "1"
}

func AttachCmd() *cobra.Command {
	return boa.CmdT[AttachParams]{
		Use:         "attach",
		Short:       "Attach to a coding session",
		Long:        "Attach to an existing coding session. Use Ctrl+B D to detach.",
		ParamEnrich: common.DefaultParamEnricher(),
		ValidArgsFunc: func(p *AttachParams, cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return GetSessionCompletions(false), cobra.ShellCompDirectiveKeepOrder | cobra.ShellCompDirectiveNoFileComp
		},
		RunFunc: func(params *AttachParams, cmd *cobra.Command, args []string) {
			if err := runAttach(params); err != nil {
				fmt.Fprintf(cliStderr, "Error: %v\n", err)
				os.Exit(1)
			}
		},
	}.ToCobra()
}

func runAttach(params *AttachParams) error {
	if params.ID == "" {
		return fmt.Errorf("session ID required")
	}

	// Extract just the ID from completion format
	sessionID := clcommon.ExtractIDFromCompletion(params.ID)

	// Find matching session
	state, err := findSession(sessionID)
	if err != nil {
		return err
	}

	// Check if session is alive. A launch writes its row before it creates the
	// pane, so an attach right after a spawn or resume can get here first: wait
	// for that pane briefly instead of failing (and marking the launching row
	// exited, which would mislabel a healthy agent).
	if !IsTmuxSessionAlive(state.TmuxSession) {
		state = waitForLaunchingSession(state)
	}
	if !IsTmuxSessionAlive(state.TmuxSession) {
		MarkStateExited(state)
		_ = SaveSessionState(state)
		return fmt.Errorf("session %s has exited", sessionHandle(state))
	}

	// By default, don't attach if session already has clients (use --force to override)
	if !params.Force && IsTmuxSessionAttached(state.TmuxSession) && !onlyImageProbeAttached(state.TmuxSession) {
		fmt.Fprintf(cliStdout, "Session %s is already attached in another terminal\n", sessionHandle(state))
		// Try to focus the terminal window — not for a browser terminal, where
		// raising a window on the daemon's desktop would help nobody.
		if !isWebTerminalAttach() {
			TryFocusAttachedSession(state.TmuxSession)
		}
		return nil
	}

	if !isWebTerminalAttach() {
		fmt.Fprintf(cliStdout, "Attaching to session %s... (Ctrl+B D to detach)\n", sessionHandle(state))
	}
	return AttachToSession(state.ID, state.TmuxSession, params.Force)
}

// AttachToSession attaches to a tmux session.
// Sets terminal title for window focus, then replaces process with tmux attach.
// If forceAttach is true, detaches other clients before attaching (-d flag).
func AttachToSession(sessionID, tmuxSession string, forceAttach bool) error {
	// Set TCLAUDE_SESSION_ID so focus functions can find our session
	_ = os.Setenv("TCLAUDE_SESSION_ID", sessionID)

	// Set terminal title to include session ID (helps with window focus on
	// WSL/Windows). Gated on config focus.window_title (default on): an
	// explicit false leaves the terminal's own title alone. TCLAUDE_SESSION_ID
	// is still exported above so anything that does key off it keeps working.
	if windowTitleEnabledFn() && !isWebTerminalAttach() {
		// The agent's name and group may have changed since the session
		// started: each attach names it afresh, in the terminal's own title
		// and in the one tmux keeps while attached.
		setTerminalTitle(sessionWindowTitle(sessionID))
		applyTmuxWindowTitle(tmuxSession, sessionID)
	}
	// Resolve the persisted harness before blocking in tmux. The row can change
	// while the client is attached, but this attachment belongs to the launch
	// generation that was current when it began.
	var h *harness.Harness
	if state, err := LoadSessionState(sessionID); err == nil && state != nil {
		h, _ = harness.Get(state.Harness)
	}
	if err := attachToSessionWithFlags(tmuxSession, forceAttach); err != nil {
		return err
	}
	// tmux attach returns when this client detaches. Copy mode is pane state,
	// so native-scrollback harnesses must leave it here before another client
	// attaches or agentd injects input.
	CancelTmuxScrollback(tmuxSession, h)
	return nil
}

// setTerminalTitle sets the terminal window/tab title using escape sequences.
// This is used to identify our terminal window for focus operations.
func setTerminalTitle(title string) {
	// OSC 0 sets both icon and window title
	// Format: ESC ] 0 ; <title> BEL
	// The sequence is ours, so it goes to the raw terminal; the title may be
	// an agent's (it can rename itself), so it is cleaned, or a BEL in it
	// would end the sequence and the rest would reach the terminal.
	fmt.Fprintf(os.Stdout, "\033]0;%s\007", termTitle(title))
}

// termTitle is title as it may sit inside an OSC title sequence: one line,
// with nothing a terminal would interpret.
func termTitle(title string) string { return termtext.Line(title) }

// findSession finds a session by ID or prefix
func findSession(id string) (*SessionState, error) {
	states, err := ListSessionStates()
	if err != nil {
		return nil, fmt.Errorf("failed to list sessions: %w", err)
	}

	// Resolve to an exact match, preferring a LIVE row. The displayed handle is
	// the short tmux name, which diverges from the full-UUID PK and can be
	// disambiguated with a -N suffix. A stale row from before the PK
	// de-truncation (id = convID[:8]) can linger sharing a tmux name with the
	// live owner, so a match on the live owner must beat a stale namesake —
	// otherwise attach/kill lands on the row the user can't see.
	//
	// A row counts as live only if its tmux name is alive AND it isn't marked
	// exited: when an exited row and the live owner share a tmux name, the name
	// probe alone reports BOTH alive (the name belongs to the live owner), so
	// the persisted Status is what distinguishes them.
	//
	// Within a liveness tier the rendered tmux handle wins (it's what the user
	// sees in `session ls`); the exact PK is the fallback, with the
	// most-recently-updated row breaking ties among rows sharing a name. So the
	// precedence is liveTmux > liveID > deadTmux > deadID. See JOH-248/JOH-332.
	var liveID, liveTmux, deadID, deadTmux *SessionState
	for _, state := range states {
		matchesID := state.ID == id
		matchesTmux := state.TmuxSession == id
		if !matchesID && !matchesTmux {
			continue
		}
		alive := state.Status != StatusExited && IsTmuxSessionAlive(state.TmuxSession)
		if matchesID {
			if alive {
				liveID = state
			} else if deadID == nil {
				deadID = state
			}
		}
		if matchesTmux {
			if alive {
				if liveTmux == nil || state.Updated.After(liveTmux.Updated) {
					liveTmux = state
				}
			} else if deadTmux == nil || state.Updated.After(deadTmux.Updated) {
				deadTmux = state
			}
		}
	}
	for _, m := range []*SessionState{liveTmux, liveID, deadTmux, deadID} {
		if m != nil {
			return m, nil
		}
	}

	// Try prefix match (on the full id — a short conv/synthetic prefix).
	var matches []*SessionState
	for _, state := range states {
		if strings.HasPrefix(state.ID, id) {
			matches = append(matches, state)
		}
	}

	if len(matches) == 0 {
		return nil, fmt.Errorf("no session found with ID %s", id)
	}
	if len(matches) > 1 {
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = m.ID
		}
		return nil, fmt.Errorf("ambiguous ID %s, matches: %v", id, ids)
	}

	return matches[0], nil
}

// AttachStartWindow is how long after a launch began `session attach` waits
// for its pane. It matches the dashboard terminal's start window
// (agentd terminalStartWindow).
const AttachStartWindow = 30 * time.Second

// attachStartPoll is the interval between pane checks while waiting, and
// attachSleep how it waits; tests swap the latter.
var (
	attachStartPoll = 250 * time.Millisecond
	attachSleep     = time.Sleep
)

// attachNow is the clock the start wait reads; tests swap it.
var attachNow = time.Now

// launchInProgress reports whether state is a launch that began inside the
// start window and has not exited. Created is the launch's own time: a
// relaunch's row write replaces it on a reused row.
func launchInProgress(state *SessionState, now time.Time) bool {
	return state != nil && state.Status != StatusExited && !state.Created.IsZero() &&
		now.Sub(state.Created) < AttachStartWindow
}

// waitForLaunchingSession waits, while state is a launch still in progress,
// for its tmux pane to come up, re-reading the row each time so an exit or a
// relaunch is followed. It returns the latest row; the caller checks the pane.
// A row that is not launching returns at once.
func waitForLaunchingSession(state *SessionState) *SessionState {
	if !launchInProgress(state, attachNow()) {
		return state
	}
	// The web terminal's PTY bridge takes the first output as "attached", so
	// it gets no notice; its own waiting state is the dashboard's.
	if !isWebTerminalAttach() {
		fmt.Fprintf(cliStderr, "Waiting for session %s to start...\n", sessionHandle(state))
	}
	for launchInProgress(state, attachNow()) && !IsTmuxSessionAlive(state.TmuxSession) {
		attachSleep(attachStartPoll)
		if fresh, err := LoadSessionState(state.ID); err == nil && fresh != nil {
			state = fresh
		}
	}
	return state
}
