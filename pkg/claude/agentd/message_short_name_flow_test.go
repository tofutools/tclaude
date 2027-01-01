package agentd_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/agentd"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testdata/testharness"
)

// Ann's ID starts with b, and there is an agent called b. Ann's message to b,
// and a copy, go to that agent, not to Ann herself.
func TestMessageToAShortNameBeforeAnIDThatStartsWithIt(t *testing.T) {
	f := newFlow(t)
	const ann, b, cat = "b7434c80-1111-4222-8333-444444444444", "03f9dc56-1111-4222-8333-444444444444", "c340a42a-1111-4222-8333-444444444444"
	f.HaveGroup("alpha")
	for conv, name := range map[string]string{ann: "ann", b: "b", cat: "cat"} {
		f.HaveConvWithTitle(conv, name)
		f.HaveMember("alpha", conv)
	}
	for _, body := range []map[string]any{
		{"to": "b", "body": "for b"},
		{"to": "cat", "cc": []string{"b"}, "body": "a copy for b"},
	} {
		rec := testharness.Serve(f.Mux, agentd.AsAgentPeer(testharness.JSONRequest(t, http.MethodPost, "/v1/messages", body), ann))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	rows, err := db.ListAgentMessagesForConv(b, 10)
	require.NoError(t, err)
	assert.Len(t, rows, 2)
	rows, err = db.ListAgentMessagesForConv(ann, 10)
	require.NoError(t, err)
	assert.Empty(t, rows)
}
