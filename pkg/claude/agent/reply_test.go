package agent

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/federation/proto"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestReplyCmdSupportsBodyFlag(t *testing.T) {
	cmd := replyCmd()
	flag := cmd.Flags().Lookup("body")
	require.NotNil(t, flag, "reply should accept --body like message does")
	assert.Equal(t, "string", flag.Value.Type())
	assert.Contains(t, cmd.UseLine(), "[text]")
}

// The -b shorthand is not declared in the struct tag: ParamEnricherShort
// derives it from the field name, in field order. That makes it silently
// mutable — inserting another b-initial field ahead of Body, or renaming
// Body, would reassign or drop -b while --body kept working and every
// long-flag test stayed green. `message` exposes -b for the same reason,
// so the two subcommands only stay in step if both are pinned.
func TestReplyAndMessageCmdBodyShorthandIsB(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  *cobra.Command
	}{
		{name: "reply", cmd: replyCmd()},
		{name: "message", cmd: messageCmd()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flag := tc.cmd.Flags().Lookup("body")
			require.NotNil(t, flag, "--body must exist")
			assert.Equal(t, "b", flag.Shorthand, "--body must be reachable as -b")

			// Registered under -b specifically, not merely carrying the
			// letter in its Shorthand field.
			byShort := tc.cmd.Flags().ShorthandLookup("b")
			require.NotNil(t, byShort, "-b must be registered")
			assert.Equal(t, "body", byShort.Name, "-b must resolve to --body")

			// And it actually parses: `-b <value>` lands in --body. This is
			// the assertion that survives a shorthand mutation — retagging
			// the short to -x leaves --body working but fails here.
			require.NoError(t, tc.cmd.ParseFlags([]string{"-b", "short flag value"}))
			assert.Equal(t, "short flag value", tc.cmd.Flags().Lookup("body").Value.String())
		})
	}
}

// TestRunReplyBodySources covers the four interchangeable body sources on
// `reply`, which must behave exactly as they do on `message`. Each case
// runs through runReply so the adapter that feeds readBody is exercised,
// not just readBody itself.
func TestRunReplyBodySources(t *testing.T) {
	// Written into a temp file for the --file case, which is otherwise
	// only reachable through the adapter's File field.
	const fileBody = "body loaded from a file\n"
	fileDir := t.TempDir()
	bodyFile := filepath.Join(fileDir, "reply.md")
	require.NoError(t, os.WriteFile(bodyFile, []byte(fileBody), 0o600))

	tests := []struct {
		name        string
		params      replyParams
		stdin       string
		wantBody    string
		wantSubject string
		wantRC      int
		wantErrSub  string
	}{
		{name: "positional", params: replyParams{ID: "42", Text: "positional text"}, wantBody: "positional text", wantRC: rcOK},
		{name: "body flag", params: replyParams{ID: "42", Body: "flag text"}, wantBody: "flag text", wantRC: rcOK},
		{name: "stdin", params: replyParams{ID: "42", Stdin: true}, stdin: "from stdin", wantBody: "from stdin", wantRC: rcOK},
		{name: "file", params: replyParams{ID: "42", File: bodyFile}, wantBody: fileBody, wantRC: rcOK},
		{name: "file dash reads stdin", params: replyParams{ID: "42", File: "-"}, stdin: "piped in", wantBody: "piped in", wantRC: rcOK},
		{
			// --subject rides alongside the body rather than replacing it;
			// the adapter passes it on a separate path from readBody.
			name:        "subject forwarded with body",
			params:      replyParams{ID: "42", Body: "flag text", Subject: "rollback plan"},
			wantBody:    "flag text",
			wantSubject: "rollback plan",
			wantRC:      rcOK,
		},
		{
			name:       "body flag and file conflict",
			params:     replyParams{ID: "42", Body: "flag", File: bodyFile},
			wantRC:     rcInvalidArg,
			wantErrSub: "only one",
		},
		{
			name:       "positional and body flag conflict",
			params:     replyParams{ID: "42", Text: "positional", Body: "flag"},
			wantRC:     rcInvalidArg,
			wantErrSub: "only one",
		},
		{
			name:       "no source",
			params:     replyParams{ID: "42"},
			wantRC:     rcInvalidArg,
			wantErrSub: "--body",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prevAvail := DaemonAvailableImpl
			prevReq := agentwire.DaemonRequestImpl
			t.Cleanup(func() {
				DaemonAvailableImpl = prevAvail
				agentwire.DaemonRequestImpl = prevReq
			})
			DaemonAvailableImpl = func() bool { return true }

			var gotBody, gotSubject string
			agentwire.DaemonRequestImpl = func(_, _ string, in, _ any, _ agentwire.DaemonOpts) error {
				payload, ok := in.(map[string]any)
				require.True(t, ok, "reply payload should be map[string]any, got %T", in)
				gotBody, _ = payload["body"].(string)
				gotSubject, _ = payload["subject"].(string)
				return nil
			}

			var stdout, stderr bytes.Buffer
			rc := runReply(&tt.params, &stdout, &stderr, strings.NewReader(tt.stdin))
			assert.Equal(t, tt.wantRC, rc, "stderr=%s", stderr.String())
			assert.Equal(t, tt.wantBody, gotBody)
			assert.Equal(t, tt.wantSubject, gotSubject, "--subject must reach the daemon payload")
			if tt.wantErrSub != "" {
				assert.Contains(t, stderr.String(), tt.wantErrSub)
			}
		})
	}
}

func TestRunReplySendsOnlyFilesTheCallerCanRead(t *testing.T) {
	prevAvail := DaemonAvailableImpl
	prevReq := agentwire.DaemonRequestImpl
	t.Cleanup(func() {
		DaemonAvailableImpl = prevAvail
		agentwire.DaemonRequestImpl = prevReq
	})
	DaemonAvailableImpl = func() bool { return true }
	var sent []proto.AttachmentPayload
	agentwire.DaemonRequestImpl = func(method, _ string, in, _ any, _ agentwire.DaemonOpts) error {
		if method == http.MethodGet {
			return nil // a daemon from before large files, which says nothing of them
		}
		sent, _ = in.(map[string]any)["attachments"].([]proto.AttachmentPayload)
		return nil
	}

	dir := testutil.CanonicalTempDir(t)
	readable := filepath.Join(dir, "mock.png")
	require.NoError(t, os.WriteFile(readable, []byte("png"), 0o600))
	var stdout, stderr bytes.Buffer
	rc := runReply(&replyParams{ID: "42", Text: "see this", Attach: []string{readable}}, &stdout, &stderr, strings.NewReader(""))
	require.Equal(t, rcOK, rc, "stderr=%s", stderr.String())
	require.Len(t, sent, 1)
	assert.Equal(t, "mock.png", sent[0].Name)
	assert.Equal(t, []byte("png"), sent[0].Data)

	// The daemon never sees the path: a file the caller can't open stops here.
	sent = nil
	stderr.Reset()
	rc = runReply(&replyParams{ID: "42", Text: "see this", Attach: []string{filepath.Join(dir, "missing.png")}}, &stdout, &stderr, strings.NewReader(""))
	assert.Equal(t, rcInvalidArg, rc)
	assert.Nil(t, sent)
}
