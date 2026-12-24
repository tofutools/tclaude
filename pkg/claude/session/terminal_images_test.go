//go:build !windows

package session

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

type scriptedPTY struct {
	reads [][]byte
	wrote bytes.Buffer
}

func (s *scriptedPTY) Read(p []byte) (int, error) {
	if len(s.reads) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.reads[0])
	s.reads = s.reads[1:]
	return n, nil
}
func (s *scriptedPTY) Write(p []byte) (int, error) { return s.wrote.Write(p) }

func TestAnswerTerminalName(t *testing.T) {
	want := "\x1bP>|" + imageProbeTerminal + "\x1b\\"
	for name, tc := range map[string]struct {
		reads []string
		want  string
	}{
		"short form":              {[]string{"\x1b[?1049h\x1b[>q\x1b[c"}, want},
		"numbered form":           {[]string{"\x1b[>0q"}, want},
		"split across reads":      {[]string{"x\x1b[", ">0", "q"}, want},
		"asked twice, named once": {[]string{"\x1b[>q", "\x1b[>q"}, want},
		"never asked":             {[]string{"\x1b[c", "\x1b[>c"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := &scriptedPTY{}
			for _, r := range tc.reads {
				p.reads = append(p.reads, []byte(r))
			}
			answerTerminalName(p)
			assert.Equal(t, tc.want, p.wrote.String())
		})
	}
}

// The probe leaves only a settle period after the harness has drawn, and never
// outstays a client that is gone or the overall limit.
func TestWaitForImageProbe(t *testing.T) {
	fired := make(chan time.Time)
	close(fired)
	var waits []time.Duration
	after := func(d time.Duration) <-chan time.Time { waits = append(waits, d); return fired }

	polls := 0
	waitForImageProbe(nil, func() bool { polls++; return polls == 3 }, nil, after)
	assert.Equal(t, []time.Duration{imageProbePoll, imageProbePoll, imageProbeSettle}, waits)

	never := func(time.Duration) <-chan time.Time { return nil }
	gone := make(chan struct{})
	close(gone)
	waitForImageProbe(gone, func() bool { return false }, nil, never)
	waitForImageProbe(gone, func() bool { return true }, nil, never)
	waitForImageProbe(nil, func() bool { return false }, fired, never)
}

func TestEnableTerminalImagesOnlyForOptedInDetachedClaude(t *testing.T) {
	prevTmux, prevOn, prevStart := clcommon.Default, terminalImagesEnabledFn, startImageProbeFn
	t.Cleanup(func() { clcommon.Default, terminalImagesEnabledFn, startImageProbeFn = prevTmux, prevOn, prevStart })
	clcommon.Default = fakeTmux{} // every tmux command fails
	started := 0
	startImageProbeFn = func(string) error { started++; return nil }
	asked := 0
	on := false
	terminalImagesEnabledFn = func() bool { asked++; return on }

	claude := harness.MustGet(harness.DefaultName)
	enableTerminalImages("s", claude, true)
	assert.Equal(t, 1, asked)
	on = true
	enableTerminalImages("s", claude, false)
	enableTerminalImages("s", harness.MustGet(harness.CodexName), true)
	assert.Equal(t, 1, asked, "an attached launch and other harnesses are left alone")
	enableTerminalImages("s", claude, true)
	assert.Zero(t, started, "without focus events Claude Code draws nothing, so no probe starts")
}
