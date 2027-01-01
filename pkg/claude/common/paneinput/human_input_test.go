package paneinput

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestHumanInputGuardRechecksBeforeSubmit(t *testing.T) {
	t.Setenv("HOME", testutil.CanonicalTempDir(t))
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	row := &db.SessionRow{ID: "guard", TmuxSession: "guard", Status: "idle", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	require.NoError(t, db.SaveSession(row))
	var keys []string
	err := InjectTextAndSubmit("guard:0.0", "/compact", Options{
		Run: func(args ...string) error {
			if args[0] == "send-keys" {
				keys = append(keys, args[len(args)-1])
				row.Status = "awaiting_permission"
				row.UpdatedAt = time.Now()
				return db.SaveSession(row)
			}
			return nil
		}, SettleDelaySet: true,
	})
	require.ErrorIs(t, err, ErrAwaitingHumanInput)
	require.Equal(t, []string{"/compact"}, keys, "a dialog raised after text must receive no submit Enter")
}

func TestHumanInputGuardScreenAndCancellation(t *testing.T) {
	t.Setenv("HOME", testutil.CanonicalTempDir(t))
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	row := &db.SessionRow{ID: "guard", TmuxSession: "guard", Status: "idle", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	require.NoError(t, db.SaveSession(row))
	called := false
	opts := Options{Run: func(...string) error { called = true; return nil }, SettleDelaySet: true,
		CapturePane: func(string) (string, error) { return "Do you want to proceed?\n1. Yes\nEsc to cancel", nil },
	}
	require.ErrorIs(t, InjectTextAndSubmit("guard:0.0", "/rename work", opts), ErrAwaitingHumanInput)
	require.False(t, called, "screen check closes the hook-lag window without any keystrokes")
	row.Status = "awaiting_input"
	require.NoError(t, db.SaveSession(row))
	require.NoError(t, SendKeys("guard:0.0", opts, "Escape", "C-c"))
	require.True(t, called, "safe cancellation stays available")
	called = false
	opts.AnswerHumanInput = true
	require.NoError(t, SendKeys("guard:0.0", opts, "Enter"))
	require.True(t, called, "explicitly authorized dialog answers are preserved")
	require.False(t, ScreenAwaitsHumanInput("model says: do you want to proceed?"))
}

func TestHumanInputGuardSubmittedTurnDoesNotRetry(t *testing.T) {
	t.Setenv("HOME", testutil.CanonicalTempDir(t))
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	row := &db.SessionRow{ID: "guard", TmuxSession: "guard", Status: "idle", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	require.NoError(t, db.SaveSession(row))
	var keys []string
	err := InjectTextAndSubmit("guard:0.0", "nudge", Options{
		SettleDelaySet: true,
		Run: func(args ...string) error {
			if args[0] == "send-keys" {
				key := args[len(args)-1]
				keys = append(keys, key)
				if key == "Enter" {
					row.Status = "awaiting_permission"
					return db.SaveSession(row)
				}
			}
			return nil
		},
	})
	require.NoError(t, err, "the submitted turn must be acknowledged rather than replayed")
	require.Equal(t, []string{"nudge", "Enter"}, keys, "the workaround Enter must not answer the new dialog")
}

// The Vibe screens are captured from Vibe 3.2.9 panes. Without a tclaude hook,
// this screen check is the only thing that keeps a pasted message and its
// Enter from answering them.
func TestScreenAwaitsHumanInputVibeDialogs(t *testing.T) {
	approval := "□ Running 1 command, thought\n" +
		"│ Permission for the file_system.bash tool (touch *)                │\n" +
		"│   1. Allow once                                                   │\n" +
		"│   4. Deny                                                         │\n" +
		"│ ↑↓/jk navigate  Enter select  Esc reject                          │\n"
	question := "⢀⣀ User input required… (0s)\n" +
		"│ Do you prefer red or blue?                                        │\n" +
		"│   1. Red                                                          │\n" +
		"│ ↑↓/jk navigate  Enter select  Esc cancel                          │\n"
	trust := "│                    Detected in current folder:                    │\n" +
		"│                            • AGENTS.md                            │\n" +
		"│                         Trust this folder?                        │\n" +
		"│                 1. Trust folder    2. Don't trust                 │\n"
	for name, screen := range map[string]string{"approval": approval, "question": question, "trust": trust} {
		require.True(t, ScreenAwaitsHumanInput(screen), name)
	}
	for _, text := range []string{
		"model says: you need permission for the deploy step",
		"> should I trust this folder? I don't trust it",
		"Enter select is a keybinding; Esc reject closes dialogs",
		"│ The Vibe dialog says User input required. Use Enter select or Esc cancel. │",
		"│ It asks Permission for the bash tool, then Enter select and Esc reject. │\n" +
			"│ Trust this folder? 1. Trust folder 2. Don't trust, it says.            │",
		"> what does ↑↓/jk navigate Enter select Esc cancel mean after User input required?",
	} {
		require.False(t, ScreenAwaitsHumanInput(text), text)
	}
}

// The screens are captured from Copilot CLI 1.0.129 panes, the narrow one at 50
// columns.
func TestScreenAwaitsHumanInputCopilotDialogs(t *testing.T) {
	approval := "│ Do you want to run this command?                                  │\n" +
		"│                                                                   │\n" +
		"│ ❯ 1. Yes                                                          │\n" +
		"│   2. No, and tell Copilot what to do differently (Esc to stop)    │\n" +
		"│                                                                   │\n" +
		"│ ↑/↓ to navigate · enter to select · esc to cancel                 │\n" +
		"╰───────────────────────────────────────────────────────────────────╯\n\n"
	narrow := "│ ❯ 1. Yes                                       │\n" +
		"│   2. No, and tell Copilot what to do           │\n" +
		"│   differently (Esc to stop)                    │\n" +
		"│                                                │\n" +
		"│ ↑/↓ to navigate · enter to select · esc to     │\n" +
		"│ cancel                                         │\n" +
		"╰────────────────────────────────────────────────╯\n"
	choice := " Copilot needs information.\n Which colour?\n Colour:\n ❯ Red\n   Blue\n" +
		"   Other (type your answer)\n ↑/↓ select · enter accept · ctrl+d decline · esc cancel\n" +
		"────────────────────────────────\n"
	words := " Copilot needs information.\n Your name?\n Name\n ───────\n ❯\n ───────\n" +
		" enter accept · ctrl+d decline · esc cancel\n────────────────────────────────\n"
	input := " ~/p\n────────────────────────────────\n❯\n────────────────────────────────\n" +
		" ← open sidebar · Interactive · Manual Approval · / commands · ? help · tab next tab\n"
	for name, screen := range map[string]string{"approval": approval, "narrow": narrow, "choice": choice, "words": words} {
		require.True(t, ScreenAwaitsHumanInput(screen), name)
		require.False(t, ScreenAwaitsHumanInput(screen+input), name+" quoted above the input box")
	}
	for _, hints := range []string{"↑/↓ to navigate · enter to select · esc to cancel", "enter accept · ctrl+d decline · esc cancel"} {
		for i, r := range hints {
			if r == ' ' {
				wrapped := "│ " + hints[:i] + "   │\n│ " + hints[i+1:] + "   │\n╰────╯\n"
				require.True(t, ScreenAwaitsHumanInput(wrapped), wrapped)
			}
		}
	}
	require.False(t, ScreenAwaitsHumanInput(input))
	require.False(t, ScreenAwaitsHumanInput(""))
}

func TestManualPaneHoldsEvenWhenIdle(t *testing.T) {
	t.Setenv("HOME", testutil.CanonicalTempDir(t))
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	row := &db.SessionRow{ID: "guard", TmuxSession: "guard", Harness: "agy", Status: "idle", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	require.NoError(t, db.SaveSession(row))
	err := InjectTextAndSubmit("guard:0.0", "message", Options{
		Run:            func(args ...string) error { t.Fatalf("unexpected input: %v", args); return nil },
		SettleDelaySet: true,
	})
	require.ErrorIs(t, err, ErrAwaitingHumanInput)
}
