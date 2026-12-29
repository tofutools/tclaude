package store

import (
	"strings"
	"testing"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// A template's hash becomes part of its folder's name, so its form is checked to the letter.
func TestTemplateHashForm(t *testing.T) {
	testutil.FixedForm(t, isHexSHA256, strings.Repeat("09af", 16), func(int) string { return "0123456789abcdef" })
}
