package noderun

import (
	"strings"
	"testing"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// A job's id becomes the name of its folder, so its form is checked to the letter.
func TestValidIDForm(t *testing.T) {
	testutil.FixedForm(t, ValidID, strings.Repeat("09af", 8), func(int) string { return "0123456789abcdef" })
}
