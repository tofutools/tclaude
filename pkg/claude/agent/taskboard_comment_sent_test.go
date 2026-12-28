package agent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPrintCommentSentTo(t *testing.T) {
	for want, names := range map[string][]string{
		"": nil,
		"Also sent as a message to lead: no need to send it to them as well.\n":              {"lead"},
		"Also sent as a message to ann, bob and lead: no need to send it to them as well.\n": {"ann", "bob", "lead"},
	} {
		var out strings.Builder
		printCommentSentTo(&out, names)
		assert.Equal(t, want, out.String())
	}
}
