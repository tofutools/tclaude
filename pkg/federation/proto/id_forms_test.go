package proto

import (
	"strings"
	"testing"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// These ids become file names, so their form is checked to the letter.
func TestValidInstanceIDForm(t *testing.T) {
	testutil.FixedForm(t, ValidInstanceID, "inst_"+strings.Repeat("az27", 6)+"bc", func(i int) string {
		if i < len("inst_") {
			return "inst_"[i : i+1]
		}
		return "abcdefghijklmnopqrstuvwxyz234567"
	})
}

func TestValidStreamIDForm(t *testing.T) {
	testutil.FixedForm(t, ValidStreamID, strings.Repeat("09af", 8), func(int) string { return "0123456789abcdef" })
}
