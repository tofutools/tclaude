package proxy

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGitProxyOutcome_ShowsTheNote(t *testing.T) {
	var stdout, stderr bytes.Buffer
	assert.Equal(t, rcOK, (&gitProxyOutcome{Note: "Not checked: x."}).render(&stdout, &stderr, "push"))
	assert.Equal(t, "Note: Not checked: x.\n", stderr.String())
	stderr.Reset()
	assert.Equal(t, rcOK, (&gitProxyOutcome{}).render(&stdout, &stderr, "push"))
	assert.Empty(t, stderr.String())
	assert.Empty(t, stdout.String())
}
