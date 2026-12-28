package worktree

import (
	"os"
	"testing"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/testhome"
)

func TestMain(m *testing.M) {
	confine.Main(os.Args) // a git that is about to be confined
	os.Exit(testhome.Run(m.Run))
}
