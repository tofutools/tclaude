package agentd_test

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/tofutools/tclaude/pkg/claude/common/convindex"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// Hooks run several times a second per agent, and their cost must not depend
// on how long the conversation is. So no hook may open a transcript: every
// fact a hook needs from one (title and first prompt, fork lineage, compact
// boundaries, the post-/clear identity) comes from what the background
// transcript follower recorded, and a fact it has not recorded yet is simply
// absent until it does.
//
// The watch is the kernel's (inotify IN_OPEN on the project directory), so it
// sees an open from any code path, not only ones routed through a seam. The
// transcripts here are large and unindexed, which is the case that used to
// make every hook scan the file.

// transcriptOpenWatch reports every open of a file inside one directory.
type transcriptOpenWatch struct {
	fd  int
	dir string
}

func watchTranscriptOpens(t *testing.T, dir string) *transcriptOpenWatch {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENOSYS) {
		t.Skipf("inotify unavailable on this host: %v", err)
	}
	require.NoError(t, err, "inotify_init1")
	t.Cleanup(func() { _ = unix.Close(fd) })
	_, err = unix.InotifyAddWatch(fd, dir, unix.IN_OPEN|unix.IN_ACCESS)
	require.NoError(t, err, "watch %s", dir)
	return &transcriptOpenWatch{fd: fd, dir: dir}
}

// drain returns the files opened or read since the last drain. Events are
// queued when the open happens, so everything the hook did before it
// returned is already here.
func (w *transcriptOpenWatch) drain(t *testing.T) []string {
	t.Helper()
	var touched []string
	buf := make([]byte, 64*1024)
	for {
		n, err := unix.Read(w.fd, buf)
		if errors.Is(err, unix.EAGAIN) {
			return touched
		}
		require.NoError(t, err, "read inotify events")
		for off := 0; off+unix.SizeofInotifyEvent <= n; {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
			name := string(bytes.TrimRight(buf[off+unix.SizeofInotifyEvent:off+unix.SizeofInotifyEvent+int(ev.Len)], "\x00"))
			if ev.Mask&unix.IN_ISDIR == 0 && name != "" {
				touched = append(touched, name)
			}
			off += unix.SizeofInotifyEvent + int(ev.Len)
		}
	}
}

// writeLargeTranscript writes size bytes of assistant lines with no user
// prompt and no summary, so a scan for either has to read all of it.
func writeLargeTranscript(t *testing.T, path, conv string, size int) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	line := `{"type":"assistant","sessionId":"` + conv + `","message":{"role":"assistant","content":"` + strings.Repeat("y", 1000) + `"}}` + "\n"
	var sb strings.Builder
	sb.Grow(size + len(line))
	for sb.Len() < size {
		sb.WriteString(line)
	}
	require.NoError(t, os.WriteFile(path, []byte(sb.String()), 0o644))
}

func TestHookTranscriptIO_NoHookOpensATranscript(t *testing.T) {
	f := newFlow(t)
	callerPID := layerProcTree(t)
	haveLayerSession(t, f, brokerLayerConv, brokerLayerLabel, "tmux-broker-layer", brokerPanePID)

	const forkConv = "f0000000-1111-2222-3333-444444444444"
	const clearedConv = "c0000000-1111-2222-3333-444444444444"
	cwd := f.World.HomeDir
	projectDir := convindex.GetClaudeProjectPath(cwd)
	own := filepath.Join(projectDir, brokerLayerConv+".jsonl")
	for _, conv := range []string{brokerLayerConv, forkConv, clearedConv} {
		writeLargeTranscript(t, filepath.Join(projectDir, conv+".jsonl"), conv, 8<<20)
	}
	watch := watchTranscriptOpens(t, projectDir)

	steps := []struct {
		name string
		in   session.HookCallbackInput
	}{
		{"SessionStart startup", session.HookCallbackInput{HookEventName: "SessionStart", Source: "startup"}},
		{"UserPromptSubmit", session.HookCallbackInput{HookEventName: "UserPromptSubmit", Prompt: "hello"}},
		{"PreToolUse", session.HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Bash"}},
		{"PostToolUse", session.HookCallbackInput{HookEventName: "PostToolUse", ToolName: "Bash"}},
		{"PostToolUseFailure", session.HookCallbackInput{HookEventName: "PostToolUseFailure", ToolName: "Bash"}},
		{"PermissionRequest", session.HookCallbackInput{HookEventName: "PermissionRequest", ToolName: "Bash"}},
		{"Notification", session.HookCallbackInput{HookEventName: "Notification", NotificationType: "idle_prompt", Message: "waiting"}},
		{"Stop", session.HookCallbackInput{HookEventName: "Stop"}},
		{"StopFailure", session.HookCallbackInput{HookEventName: "StopFailure"}},
		// A live subagent makes a compaction ambiguous, so it is held and
		// settled at the main thread's next turn event.
		{"SubagentStart", session.HookCallbackInput{HookEventName: "SubagentStart", AgentID: "sub-1", AgentType: "general-purpose"}},
		{"PreCompact", session.HookCallbackInput{HookEventName: "PreCompact", Trigger: "auto"}},
		{"PostCompact", session.HookCallbackInput{HookEventName: "PostCompact", Trigger: "auto"}},
		{"SessionStart compact", session.HookCallbackInput{HookEventName: "SessionStart", Source: "compact"}},
		{"PreToolUse after compaction", session.HookCallbackInput{HookEventName: "PreToolUse", ToolName: "Bash"}},
		{"Stop after compaction", session.HookCallbackInput{HookEventName: "Stop"}},
		{"SubagentStop", session.HookCallbackInput{HookEventName: "SubagentStop", AgentID: "sub-1", AgentType: "general-purpose"}},
		{"SessionStart resume", session.HookCallbackInput{HookEventName: "SessionStart", Source: "resume"}},
		{"UserPromptSubmit in a fork", session.HookCallbackInput{HookEventName: "UserPromptSubmit", ConvID: forkConv, Prompt: "forked"}},
		{"PostToolUse in a fork", session.HookCallbackInput{HookEventName: "PostToolUse", ConvID: forkConv, ToolName: "Bash"}},
		{"SessionStart clear", session.HookCallbackInput{HookEventName: "SessionStart", Source: "clear", ConvID: clearedConv}},
		{"UserPromptSubmit after clear", session.HookCallbackInput{HookEventName: "UserPromptSubmit", ConvID: clearedConv, Prompt: "again"}},
		{"SessionEnd", session.HookCallbackInput{HookEventName: "SessionEnd", ConvID: clearedConv, Reason: "prompt_input_exit"}},
	}
	// Two decisions still read the transcript, until the follower records
	// the facts they need: the fork/rotation lineage head that admits a hook
	// whose conv differs from the row's, and the compact-boundary proof that
	// settles a held compaction. Both are bounded reads, at most once per
	// fork or held compaction; a follow-up moves them onto follower facts
	// and removes this list.
	pendingFollowerFacts := map[string]bool{
		"PreToolUse after compaction": true,
		"UserPromptSubmit in a fork":  true,
		"PostToolUse in a fork":       true,
	}
	var failures []string
	for _, step := range steps {
		in := step.in
		if in.ConvID == "" {
			in.ConvID = brokerLayerConv
		}
		in.Cwd = cwd
		in.TranscriptPath = filepath.Join(projectDir, in.ConvID+".jsonl")
		start := time.Now()
		code, _ := postBrokeredHook(t, f, callerPID, session.BrokeredHookRequest{Input: in})
		took := time.Since(start)
		t.Logf("%-30s %v", step.name, took)
		require.Equal(t, http.StatusOK, code, step.name)
		// The target is well under 100 ms; this bound only has to catch a
		// hook that sleeps, polls or scans, with room for a loaded CI runner.
		if took > time.Second {
			failures = append(failures, fmt.Sprintf("%s took %v", step.name, took))
		}
		if touched := watch.drain(t); len(touched) > 0 && !pendingFollowerFacts[step.name] {
			failures = append(failures, fmt.Sprintf("%s opened %v", step.name, touched))
		}
	}
	require.Empty(t, failures, "hooks must not open transcripts (own transcript: %s)", own)
}
