package session

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
)

// strvisPS renders an argv the way macOS `ps -o command=` prints it: BSD ps
// escapes each argument with strvis(3) and VIS_TAB | VIS_NL | VIS_NOSLASH.
// Printable ASCII passes through, a backslash too (VIS_NOSLASH); TAB and
// newline become `\^I` and `\^J` like any other control byte; a byte with
// the high bit set, which is every byte of a non-ASCII UTF-8 rune, becomes
// `\M-X`, or `\M^X` when its low seven bits are a control. cstyle renders
// controls the VIS_CSTYLE way instead (`\t`, `\n`) and doubles a
// backslash, the other flag set a BSD ps may pass: a needle must match
// both.
func strvisPS(s string, cstyle bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && cstyle:
			b.WriteString(`\\`)
		case c >= ' ' && c <= '~':
			b.WriteByte(c)
		case c == '\t' && cstyle:
			b.WriteString(`\t`)
		case c == '\n' && cstyle:
			b.WriteString(`\n`)
		default:
			if c&0x80 != 0 {
				b.WriteString(`\M`)
				c &= 0x7f
				if c >= ' ' && c <= '~' {
					b.WriteByte('-')
					b.WriteByte(c)
					continue
				}
			} else {
				b.WriteByte('\\')
			}
			b.WriteByte('^')
			b.WriteByte(c ^ 0x40) // 0x7f (DEL) comes out as '?'
		}
	}
	return b.String()
}

// TestStrvisPS_MatchesBSDps pins the fixture encoder to hand-escaped
// output, so the tests below are not checking the encoder against itself.
func TestStrvisPS_MatchesBSDps(t *testing.T) {
	in := "printf 'x\ty' å — \x01\x7f a\\b"
	assert.Equal(t, `printf 'x\^Iy' \M-C\M-% \M-b\M^@\M^T \^A\^? a\b`, strvisPS(in, false))
	assert.Equal(t, `printf 'x\ty' \M-C\M-% \M-b\M^@\M^T \^A\^? a\\b`, strvisPS(in, true))
}

// wrapperArgv is the shape of the wrapper shell's argv that carries a
// background command (see proctree.go): the command inside an eval, its
// single quotes rewritten.
func wrapperArgv(command string) string {
	return `/bin/zsh -c source /tmp/snap.sh && setopt NO_EXTENDED_GLOB && eval '` +
		strings.ReplaceAll(command, `'`, `'"'"'`) + `' < /dev/null && pwd -P >| /tmp/cwd`
}

// TestBgShellNeedle_MatchesStrvisEscapedPS is the macOS regression: a
// command holding a TAB or non-ASCII text was matched against ps output
// that had escaped those characters, never matched, and was retired while
// it still ran.
func TestBgShellNeedle_MatchesStrvisEscapedPS(t *testing.T) {
	commands := map[string]string{
		"tab":       "for i in $(seq 1 30); do printf 'x\ty\\n' | grep -q \"\ty\" ; sleep 10; done",
		"utf8":      "./scripts/deploy.sh --note \"Åsa's — release 🚀 build\" --watch --interval 30",
		"mixed":     "tail -f /var/log/app.log | grep --line-buffered \"ERROR\t—\" > /tmp/errors-å.log",
		"backslash": `grep -E "panic\|fatal" ./logs/*.log; printf "done\n"; sleep 600`,
	}
	for name, command := range commands {
		t.Run(name, func(t *testing.T) {
			needle := bgShellNeedle(command)
			require.NotEmpty(t, needle)
			for _, r := range needle {
				assert.True(t, r >= ' ' && r <= '~', "needle %q holds %q, which ps escapes", needle, r)
			}
			assert.Contains(t, wrapperArgv(command), needle, "the raw Linux argv matches too")
			for _, cstyle := range []bool{false, true} {
				escaped := strvisPS(wrapperArgv(command), cstyle)
				if name != "backslash" || cstyle { // VIS_NOSLASH leaves a backslash alone
					assert.NotContains(t, escaped, command, "the fixture really is escaped")
				}
				assert.Contains(t, escaped, needle, "cstyle=%v", cstyle)

				verdict := ReconcileBgShells(map[string]db.BgShellSeen{"bg1": {Command: command}}, procsOf(escaped))
				assert.Equal(t, []string{"bg1"}, verdict.Alive, "cstyle=%v", cstyle)
				assert.Empty(t, verdict.Dead)
			}
		})
	}
}

// TestBgShellNeedle_SplitsOnEveryEscapedRune: a command whose printable
// ASCII runs are all short stays Undecided (the TTL owns it) rather than
// matching noise, and a command truncated mid-rune when it was recorded
// still yields a clean needle.
func TestBgShellNeedle_SplitsOnEveryEscapedRune(t *testing.T) {
	assert.Equal(t, "", bgShellNeedle("ab\tcd\tef—gh"), "no run is long enough")
	assert.Equal(t, "sleep 300", bgShellNeedle("—\tsleep 300\x7f"))
	truncated := "make watch-all ÅÄ"[:len("make watch-all Å")+1] // ends inside Ä
	assert.Equal(t, "make watch-all", bgShellNeedle(truncated))
}

// TestReconcile_AgentsOwnOnlyTheirSubtree: from one host-wide table, each
// agent sees only the processes below its own harness, so two agents
// running the same command never claim each other's process, and a shell a
// sub-agent launched (deeper below the same harness, behind sandbox hops)
// is found.
func TestReconcile_AgentsOwnOnlyTheirSubtree(t *testing.T) {
	const dev = "npm run dev -- --port 5173"
	const subagent = "go test ./pkg/... -run TestFlow -count=1"
	argv := map[int]string{
		100: "claude", // agent A's harness
		101: wrapperArgv(dev),
		110: "bwrap --unshare-pid", // a sub-agent's shell, behind the sandbox
		111: "bwrap --die-with-parent",
		112: wrapperArgv(subagent),
		113: "go test ./pkg/...", // the command's own child
		200: "claude",            // agent B's harness, same command
		201: wrapperArgv(dev),
		1:   "launchd",
	}
	parent := map[int]int{100: 1, 101: 100, 110: 100, 111: 110, 112: 111, 113: 112, 200: 1, 201: 200, 1: 1}
	table := procTable{parent: parent, cmdline: func(pid int) string { return argv[pid] }}

	a := descendantsIn(table, 100)
	assert.ElementsMatch(t, []string{argv[101], argv[110], argv[111], argv[112], argv[113]}, commandLines(a))
	b := descendantsIn(table, 200)
	assert.Equal(t, []string{argv[201]}, commandLines(b))

	ledgerA := map[string]db.BgShellSeen{"dev": {Command: dev}, "sub": {Command: subagent}}
	va := ReconcileBgShells(ledgerA, a)
	assert.ElementsMatch(t, []string{"dev", "sub"}, va.Alive)
	assert.Empty(t, va.Dead)

	// B launched dev twice; only one copy runs below B. A's copy must not
	// stand in for the second, and A's sub-agent shell is not B's.
	ledgerB := map[string]db.BgShellSeen{"dev1": {Command: dev}, "dev2": {Command: dev}, "sub": {Command: subagent}}
	vb := ReconcileBgShells(ledgerB, b)
	assert.Equal(t, []string{"dev1"}, vb.Alive)
	assert.Equal(t, []string{"dev2", "sub"}, vb.Dead)
}
