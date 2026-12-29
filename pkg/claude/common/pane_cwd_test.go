package common

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tofutools/tclaude/pkg/testutil"
)

// The folder of a pane is the one it is in, whatever its name, with every tmux.
func TestLivePaneCwdOfAFolderWithADollar(t *testing.T) {
	ct, command := realControlTmux(t)
	dir := filepath.Join(testutil.CanonicalTempDir(t), `my $HOME \$x ${y} $1 dir`)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := command("new-session", "-d", "-s", "d", "-c", dir, "sleep 300").CombinedOutput(); err != nil {
		t.Fatalf("new-session: %v %s", err, out)
	}
	prev := Default
	Default = ct
	t.Cleanup(func() { Default = prev })
	waitFor(t, "the pane's folder", func() bool {
		got, err := LivePaneCwd("d")
		return err == nil && got == dir
	})
}

func TestTmuxText(t *testing.T) {
	for _, c := range []struct{ printed, length, want string }{
		{`/a/$HOME`, "8", `/a/$HOME`},
		{`/a/\$HOME`, "8", `/a/$HOME`},
		{`/a/\$HOME`, "9", `/a/\$HOME`}, // the backslash is the folder's own
		{`/a/\\$HOME`, "9", `/a/\$HOME`},
		{`/a/\$1`, "6", `/a/\$1`},
		{`/a/\$HOME`, "", `/a/\$HOME`},
	} {
		if got := TmuxText(c.printed, c.length); got != c.want {
			t.Errorf("TmuxText(%q, %q) = %q, want %q", c.printed, c.length, got, c.want)
		}
	}
}
