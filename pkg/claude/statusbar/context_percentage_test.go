package statusbar

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func ptr[T any](v T) *T { return &v }

// payload builds a statusline input with the context block Claude Code sends.
// A nil field is one the payload omits.
func payload(usedPct *float64, tokensIn, window *int64) StatusLineInput {
	var in StatusLineInput
	in.ContextWindow.UsedPercentage = usedPct
	in.ContextWindow.TotalInputTokens = tokensIn
	in.ContextWindow.ContextWindowSize = window
	return in
}

// The meter must read the same for the same context on Claude Code before and
// after 2.1.336, which moved used_percentage from context_window_size onto the
// auto-compact window. The operator-reported case: 174k tokens of a 1M model
// pinned to 400k showed a full bar, because the new 44% was re-based ×2.5.
func TestDeriveRender_ContextPercentageAcrossClaudeCodeVersions(t *testing.T) {
	const tokens, oneM, pin = int64(174_000), int64(1_000_000), int64(400_000)
	cases := []struct {
		name       string
		usedPct    *float64
		tokensIn   *int64
		window     *int64
		pin        int64
		wantPct    int
		wantWindow int64
	}{
		{"pinned, before 2.1.336 (used against the full window)", ptr(17.4), ptr(tokens), ptr(oneM), pin, 43, pin},
		{"pinned, 2.1.336+ (used against the auto-compact window)", ptr(43.5), ptr(tokens), ptr(oneM), pin, 43, pin},
		{"pinned, 2.1.336+ integer percentage", ptr(44.0), ptr(tokens), ptr(oneM), pin, 43, pin},
		// No pin: the meter measures the model's window whatever Claude Code's
		// own auto window is, so both versions agree on 17%.
		{"unpinned 1M, before 2.1.336", ptr(17.0), ptr(tokens), ptr(oneM), 0, 17, oneM},
		{"unpinned 1M on its auto 400k window, 2.1.336+", ptr(44.0), ptr(tokens), ptr(oneM), 0, 17, oneM},
		{"pin above the model window is a no-op", ptr(87.0), ptr(tokens), ptr(int64(200_000)), pin, 87, 200_000},
		{"over the pinned window clamps to 100", ptr(100.0), ptr(int64(420_000)), ptr(oneM), pin, 100, pin},
		// Claude Code before 2.1.132 sent no token counts; its percentage is
		// against the full window, so re-basing it is still right.
		{"no token count re-bases used_percentage", ptr(17.4), nil, ptr(oneM), pin, 43, pin},
		{"no window keeps used_percentage", ptr(17.4), ptr(tokens), nil, 0, 17, 0},
		{"empty context block", nil, nil, nil, pin, 0, pin},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := deriveRender(payload(c.usedPct, c.tokensIn, c.window), 0, c.pin)
			assert.Equal(t, c.wantPct, d.CtxPct)
			assert.Equal(t, c.wantWindow, d.EffectiveWindow)
			if c.window != nil {
				assert.Equal(t, *c.window, d.RawWindow, "the stored window stays the model's real one")
			}
		})
	}
}
