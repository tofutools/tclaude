package repogit

import (
	"os"
	"testing"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
)

func TestMain(m *testing.M) {
	confine.Main(os.Args) // a git that is about to be confined
	os.Exit(m.Run())
}
