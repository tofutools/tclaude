package ask

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

func TestAskGeminiStream(t *testing.T) {
	setupAskTestDB(t)
	forceConvExists(t, true)
	old := runner
	t.Cleanup(func() { runner = old })
	in := ttyInput("term-G", "/repo/x", "--why")
	in.Harness = harness.GeminiName
	in.NoSmoothing = true
	aio, out, stderr := io2buf()
	runner = func(p runPlan) (bool, error) {
		require.Contains(t, p.Argv, "--prompt=--why")
		require.Contains(t, p.Argv, "--session-id")
		require.Contains(t, p.Argv, "stream-json")
		const wire = `{"type":"init"}
{"type":"message","role":"user","content":"echo","delta":true}
{"type":"tool_use","content":"input"}
{"type":"tool_result","content":"private"}
{"type":"message","role":"assistant","content":"duplicate"}
{"type":"message","role":"assistant","content":"Grüße 🌍","delta":true}
`
		for i := range len(wire) {
			_, err := io.WriteString(p.Stdout, wire[i:i+1])
			require.NoError(t, err)
		}
		require.Equal(t, "Grüße 🌍", out.String())
		_, err := io.WriteString(p.Stdout, `{"type":"tool_use","tool_name":"read_file"}
{"type":"tool_result","output":"private"}
{"type":"message","role":"assistant","content":"Done!","delta":true}
{"type":"result","status":"success"}`)
		return true, err
	}
	require.NoError(t, runAsk(in, aio))
	require.Equal(t, "Grüße 🌍\nDone!\n", out.String())
	require.Empty(t, stderr.String())
	for _, tc := range []struct {
		name, wire string
		exit, want error
		diagnostic string
	}{
		{"truncated", `{"type":"res`, nil, io.ErrUnexpectedEOF, ""},
		{"interrupted", "", context.Canceled, context.Canceled, ""},
		{"provider error", `{"type":"result","status":"error","error":{"message":"quota exceeded"}}`, io.ErrClosedPipe, io.ErrClosedPipe, "quota exceeded"},
		{"error with zero exit", `{"type":"result","status":"error","error":{"message":"quota exceeded"}}`, nil, nil, "quota exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			aio, out, stderr := io2buf()
			runner = func(p runPlan) (bool, error) {
				require.Contains(t, p.Argv, "--resume")
				_, err := io.WriteString(p.Stdout, `{"type":"message","role":"assistant","content":"partial","delta":true}
`+tc.wire)
				require.NoError(t, err)
				return true, tc.exit
			}
			err := runAsk(in, aio)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
				require.Equal(t, tc.diagnostic != "", stderr.Len() > 0)
				require.Contains(t, stderr.String(), tc.diagnostic)
			} else {
				require.ErrorContains(t, err, tc.diagnostic)
			}
			require.Equal(t, "partial\n", out.String())
		})
	}
	in.StdoutIsTerminal = false
	aio, out, _ = io2buf()
	runner = func(p runPlan) (bool, error) {
		require.NotContains(t, p.Argv, "--output-format")
		_, err := io.WriteString(p.Stdout, "plain")
		return true, err
	}
	require.NoError(t, runAsk(in, aio))
	require.Equal(t, "plain", out.String())
}
