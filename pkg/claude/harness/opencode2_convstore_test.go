package harness

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/testutil"
)

func TestOpenCode2History(t *testing.T) {
	home := testutil.CanonicalTempDir(t)
	t.Setenv("HOME", home)
	db.ResetForTest()
	t.Cleanup(db.ResetForTest)
	v1 := filepath.Join(home, ".local/share/opencode/opencode.db")
	require.NoError(t, os.MkdirAll(filepath.Dir(v1), 0700))
	require.NoError(t, os.WriteFile(v1, []byte("V1 sentinel"), 0600))
	v2 := filepath.Join(home, ".local/share/tclaude-opencode2/opencode/opencode.db")
	store := openCode2ConvStore{}
	entries, err := store.ListConvs("")
	require.NoError(t, err)
	require.Empty(t, entries)
	require.NoFileExists(t, v2)
	require.NoError(t, os.MkdirAll(filepath.Dir(v2), 0700))
	conn, err := sql.Open("sqlite", v2)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	const a = "ses_eb20f3d2-3823-4142-a457-b73a486016b2"
	const b = "ses_eb20f3d2-3823-4142-a457-b73a486016b3"
	require.Error(t, store.SetTitle("ses_opaque", "foreign"))
	require.NoError(t, store.SetTitle(b, "early"))
	early, err := store.Title(b)
	require.NoError(t, err)
	require.Equal(t, "early", early)
	_, err = conn.Exec(`CREATE TABLE session_v2(id TEXT, directory TEXT,title TEXT,time_created INT,time_updated INT,parent_id TEXT,time_archived INT);
 CREATE TABLE session_message(session_id TEXT,seq INT,type TEXT,data TEXT);
 INSERT INTO session_v2 VALUES
 ('` + a + `','/one',NULL,1000,3000,NULL,NULL),
 ('` + b + `','/two','Second',1000,2000,NULL,NULL),
 ('ses_eb20f3d2-3823-4142-a457-b73a486016b4','/one',NULL,1000,4000,'parent',NULL),
 ('ses_eb20f3d2-3823-4142-a457-b73a486016b5','/one',NULL,1000,4000,NULL,5000),
 ('ses_opaque','/one',NULL,1000,5000,NULL,NULL);
 INSERT INTO session_message VALUES
 ('` + a + `',4,'user','{"text":"later"}'),('` + a + `',1,'user','{"text":"first"}'),
 ('` + a + `',2,'assistant','{}'),('` + a + `',3,'idle','{}'),('` + b + `',1,'user','malformed');`)
	require.NoError(t, err)
	entries, err = store.ListConvs("")
	require.NoError(t, err)
	require.Len(t, entries, 2)
	require.Equal(t, a, entries[0].SessionID)
	require.Equal(t, OpenCode2Name, entries[0].Harness)
	require.Equal(t, 3, entries[0].MessageCount)
	require.Equal(t, "first", entries[0].DisplayTitle())
	require.Equal(t, "Second", entries[1].Summary)
	require.Equal(t, "early", entries[1].DisplayTitle())
	_, err = store.Resolve("ses_eb", "/one", true)
	require.ErrorContains(t, err, "ambiguous")
	ref, err := store.Resolve("ses_eb", "/one", false)
	require.NoError(t, err)
	require.Equal(t, &ConvRef{ConvID: a, ProjectPath: "/one", Harness: OpenCode2Name}, ref)
	require.NoError(t, store.SetTitle(a, "local"))
	title, err := store.Title(a)
	require.NoError(t, err)
	require.Equal(t, "local", title)
	entries, err = store.ListConvs("/one")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "local", entries[0].DisplayTitle())
	var native sql.NullString
	require.NoError(t, conn.QueryRow("SELECT title FROM session_v2 WHERE id=?", a).Scan(&native))
	require.False(t, native.Valid)
	data, err := os.ReadFile(v1)
	require.NoError(t, err)
	require.Equal(t, "V1 sentinel", string(data))
}
