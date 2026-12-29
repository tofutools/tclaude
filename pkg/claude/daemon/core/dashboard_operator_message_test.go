package core

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidAttachmentToken(t *testing.T) {
	for _, good := range []string{
		"0b0c7c4e-5d0a-4a56-9d0e-6f0f2f1f7a11", "batch-1", "a_B-9", "-", "é５", strings.Repeat("a", 80),
	} {
		assert.True(t, ValidAttachmentToken(good), "%q", good)
	}
	for _, bad := range []string{
		"", ".", "..", "../a", "a/..", "a/b", "/a", "a.b", `a\b`, "a b", "a\n", "\na", "a\x00", "a\xff", "½", "a\u0301",
		strings.Repeat("a", 81), strings.Repeat("é", 41),
	} {
		assert.False(t, ValidAttachmentToken(bad), "%q", bad)
	}
}
