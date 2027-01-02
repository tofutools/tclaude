package paneinput

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestOpenCode2Notice(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	const id = "ses_eb20f3d2-3823-4142-a457-b73a486016b2"
	const text = "[system: message #12]"
	row := &db.SessionRow{ID: "guard", TmuxSession: "guard", Harness: harness.OpenCode2Name, ConvID: id, Status: "idle", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	require.NoError(t, db.SaveSession(row))
	path := filepath.Join(home, ".local/share/tclaude-opencode2/opencode/opencode.db")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	c, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer c.Close()
	_, err = c.Exec(`CREATE TABLE session_v2(id TEXT,time_busy INT,time_idle INT,time_archived INT,parent_id TEXT,idle_outcome TEXT)`)
	require.NoError(t, err)
	_, err = c.Exec(`INSERT INTO session_v2 VALUES(?,11,10,NULL,NULL,'succeeded')`, id)
	require.NoError(t, err)
	var created int64
	slow := 0
	ready := true
	pasted := false
	var sent []string
	opts := Options{SettleDelaySet: true, Run: func(a ...string) error {
		switch a[0] {
		case "paste-buffer":
			pasted = true
			sent = append(sent, "paste")
		case "send-keys":
			sent = append(sent, a[len(a)-1])
		}
		return nil
	}, Notice: &GuardedNotice{ConvID: id, Capture: func() harness.NoticePane {
		p := harness.NoticePane{SessionCreated: created, Lines: []string{"  ┃", "  ┃", "  ┃", "  ┃  Build · Mock lab", "  ╹▀▀▀", "  /tmp  ctrl+p commands", ""}, X: 5, Y: 1}
		if pasted {
			p.Lines[1] += "  " + text
			p.X += len(text)
		}
		if pasted && slow > 0 {
			slow--
			p.Lines[1] = "  ┃"
			p.X = 5
		}
		if !ready && pasted {
			p.Lines[1] = "  ┃  △ Permission required"
		}
		return p
	}}}
	inject := func() error { return InjectTextAndSubmit("guard:0.0", text, opts) }
	require.ErrorIs(t, inject(), ErrAwaitingHumanInput, "the old outcome survives a new busy turn")
	_, err = c.Exec("UPDATE session_v2 SET time_idle=12")
	require.NoError(t, err)
	opts.Notice.ConvID = "other"
	require.ErrorIs(t, inject(), ErrAwaitingHumanInput)
	opts.Notice.ConvID = id
	require.Empty(t, sent)
	ready = false
	require.ErrorIs(t, inject(), ErrAwaitingHumanInput)
	require.Equal(t, []string{"paste"}, sent, "never submit into a changed prompt")
	ready = true
	require.ErrorIs(t, inject(), ErrAwaitingHumanInput, "never take over a stale draft")
	require.Equal(t, []string{"paste"}, sent)
	pasted = false // human clears the draft
	slow = 2
	sent = nil
	require.NoError(t, inject())
	require.Equal(t, []string{"paste", "Enter"}, sent)
	_, err = c.Exec("UPDATE session_v2 SET time_busy=1555, time_idle=NULL")
	require.NoError(t, err)
	pasted = false
	sent = nil
	created = 1
	require.ErrorIs(t, inject(), ErrAwaitingHumanInput)
	created = 2
	require.NoError(t, inject())
	require.Equal(t, []string{"paste", "Enter"}, sent)
}
