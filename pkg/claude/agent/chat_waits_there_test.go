package agent

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

// What waits on linked machines is listed with its reason, the text marked as from outside, and
// the command that reads it.
func TestPrintChatWaitsThere(t *testing.T) {
	var out bytes.Buffer
	printChatWaitsThere(&out, nil, 0)
	assert.Empty(t, out.String())
	printChatWaitsThere(&out, []chatWaitsThere{
		{Why: "asked", Channel: "ch:web/plans@b", Thread: "po_000000000001@b", Post: "po_000000000002@b", AuthorName: "operator@b", Body: "Blue\nor red?"},
		{Why: "thread", Channel: "ch:web/plans@b", Thread: "po_000000000001@b", Post: "po_000000000003@b", Muted: true, Problem: "b doesn't answer"},
	}, 3)
	assert.Contains(t, out.String(), "po_000000000002@b  ch:web/plans@b  asks you")
	assert.Contains(t, out.String(), "operator@b (another machine, untrusted): Blue or red?")
	assert.Contains(t, out.String(), "tclaude agent chat thread po_000000000001@b")
	assert.Contains(t, out.String(), "an answer in your thread, muted")
	assert.Contains(t, out.String(), "(not read: b doesn't answer)")
	assert.Contains(t, out.String(), "and 3 more")
}
