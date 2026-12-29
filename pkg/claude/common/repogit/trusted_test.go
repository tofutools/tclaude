package repogit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Git decides about a repository of somebody else, and isn't asked about one's own.
func TestTrusted(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("everything here is root's")
	}
	const others = "/usr"
	own, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	for _, tc := range []struct {
		script string
		fails  assert.ErrorAssertionFunc
	}{{"#!/bin/sh\nexit 128\n", assert.Error}, {"#!/bin/sh\nexit 0\n", assert.NoError}} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(tc.script), 0o755))
		tc.fails(t, Trusted(t.Context(), others, others))
		tc.fails(t, Trusted(t.Context(), own, others))
		assert.NoError(t, Trusted(t.Context(), own, own))
	}
}
