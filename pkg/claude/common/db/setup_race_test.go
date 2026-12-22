package db

import (
	"bufio"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run real separate processes: this test binary again, as
// TestSetupChildProcess, which opens the database of its HOME. A child stops
// at a chosen statement of a chosen migration and says so on stdout, so no
// test depends on timing.

const (
	setupChildEnv = "TCLAUDE_TEST_DB_SETUP_CHILD" // set in children
	setupStopEnv  = "TCLAUDE_TEST_DB_SETUP_STOP"  // "<kill|pause> <version> <statement substring>"
	setupPrefix   = "db-setup-child: "
)

func TestSetupChildProcess(t *testing.T) {
	if os.Getenv(setupChildEnv) == "" {
		t.Skip("helper process for the setup tests")
	}
	say := func(format string, args ...any) { fmt.Printf("\n"+setupPrefix+format+"\n", args...) }

	// Only a hang should end a wait here, not a slow machine or -race;
	// TestSetup_WaitIsBounded covers the real limit.
	setupLockWait = time.Hour
	step, applied := 0, 0 // step 0 is the creation of the database
	SetMigrationReporter(&MigrationReporter{
		Applying: func(v int) { step = v },
		Applied:  func(int) { applied++ },
	})
	setupLockContended = func() { say("waiting") }
	if stop := strings.SplitN(os.Getenv(setupStopEnv), " ", 3); len(stop) == 3 {
		version, err := strconv.Atoi(stop[1])
		require.NoError(t, err)
		stopped := false
		migrationStatementHook = func(query string) {
			if stopped || step != version || !strings.Contains(query, stop[2]) {
				return
			}
			stopped = true
			if stop[0] == "kill" {
				_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
				select {}
			}
			say("paused")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
	}
	if _, err := Open(); err != nil {
		say("failed: %v", err)
		return
	}
	Close()
	say("opened, applied %d", applied)
}

type setupChild struct {
	t     *testing.T
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan string
}

func startSetupChild(t *testing.T, home, stop string) *setupChild {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSetupChildProcess$")
	cmd.Env = append(os.Environ(), "HOME="+home, setupChildEnv+"=1", setupStopEnv+"="+stop)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	c := &setupChild{t: t, cmd: cmd, stdin: stdin, lines: make(chan string, 16)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(c.lines)
		out := bufio.NewScanner(stdout)
		for out.Scan() {
			if line, ok := strings.CutPrefix(out.Text(), setupPrefix); ok {
				c.lines <- line
			}
		}
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
		_ = cmd.Wait()
	})
	return c
}

// next returns the child's next message, or "" once it is gone.
func (c *setupChild) next() string {
	c.t.Helper()
	select {
	case line := <-c.lines:
		return line
	case <-time.After(5 * time.Minute):
		c.t.Fatal("the setup child said nothing for 5 minutes")
		return ""
	}
}

func (c *setupChild) resume() {
	c.t.Helper()
	_, err := io.WriteString(c.stdin, "\n")
	require.NoError(c.t, err)
}

func setupHomeDBPath(home string) string {
	return filepath.Join(home, ".tclaude", "data", "db.sqlite")
}

const setupLegacySession = `{"id":"legacy","cwd":"/work","status":"idle","created":"2025-01-01T00:00:00Z","updated":"2025-01-01T01:00:00Z"}`

func writeLegacySession(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, ".tclaude", "claude-sessions")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "legacy.json"), []byte(setupLegacySession), 0o644))
}

// writeOldDatabase puts a v180 database with one session at path. v181 then
// rebuilds most tables with foreign keys off.
func writeOldDatabase(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(fixtureTemplate(t, "setup-v180", migratedTo(t, 180)))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	d, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO sessions(id, created_at, updated_at)
		VALUES ('legacy', '2025-01-01T00:00:00Z', '2025-01-01T01:00:00Z')`)
	require.NoError(t, err)
	require.NoError(t, d.Close())
}

// requireFinishedDatabase checks that home's database is what one undisturbed
// process would have made.
func requireFinishedDatabase(t *testing.T, home string, fresh bool) {
	t.Helper()
	d, err := openSQLite(setupHomeDBPath(home))
	require.NoError(t, err)
	defer func() { _ = d.Close() }()

	version, err := readSchemaVersion(d)
	require.NoError(t, err)
	assert.Equal(t, currentVersion, version)
	got, err := SchemaSQL(d)
	require.NoError(t, err)
	want, err := os.ReadFile(schemaGoldenPath)
	require.NoError(t, err)
	assert.Equal(t, string(want), got, "schema")

	var problems, versions, sessions, freshMarks int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&problems))
	assert.Zero(t, problems, "foreign key violations")
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM schema_version`).Scan(&versions))
	assert.Equal(t, 1, versions, "schema_version rows")
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM sessions WHERE id = 'legacy'`).Scan(&sessions))
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM dashboard_prefs WHERE key = ?`, FreshInstallPrefKey).Scan(&freshMarks))
	if fresh {
		assert.Equal(t, 1, freshMarks, "a new install is recorded as one")
	} else {
		assert.Equal(t, 1, sessions, "the existing session survives")
		assert.Zero(t, freshMarks, "existing data is not a new install")
	}
}

var setupStarts = []struct {
	name    string
	fresh   bool
	prepare func(t *testing.T, home string)
	steps   int // migrations between it and head
}{
	{"fresh", true, func(*testing.T, string) {}, currentVersion - 1},
	{"legacy JSON", false, writeLegacySession, currentVersion - 1},
	{"old schema", false, func(t *testing.T, home string) {
		writeOldDatabase(t, setupHomeDBPath(home))
	}, currentVersion - 180},
	{"old schema at the pre-split path", false, func(t *testing.T, home string) {
		writeOldDatabase(t, filepath.Join(home, ".tclaude", "db.sqlite"))
	}, currentVersion - 180},
}

func TestSetup_ConcurrentProcesses(t *testing.T) {
	for _, start := range setupStarts {
		for _, holderDies := range []bool{false, true} {
			name := start.name + ", holder finishes"
			if holderDies {
				name = start.name + ", holder dies"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				start.prepare(t, home)

				// v200 is past every starting point, and well short of head.
				holder := startSetupChild(t, home, "pause 200 UPDATE schema_version")
				require.Equal(t, "paused", holder.next())
				var others []*setupChild
				for range 3 {
					others = append(others, startSetupChild(t, home, ""))
				}
				for _, other := range others {
					require.Equal(t, "waiting", other.next())
				}

				if holderDies {
					require.NoError(t, holder.cmd.Process.Kill())
				} else {
					holder.resume()
					require.Equal(t, fmt.Sprintf("opened, applied %d", start.steps), holder.next())
				}
				applied := map[string]int{}
				for _, other := range others {
					applied[other.next()]++
				}
				if holderDies {
					// v200 was rolled back; one waiter does it and the rest.
					rest := fmt.Sprintf("opened, applied %d", currentVersion-199)
					assert.Equal(t, map[string]int{rest: 1, "opened, applied 0": 2}, applied)
				} else {
					assert.Equal(t, map[string]int{"opened, applied 0": 3}, applied)
				}
				requireFinishedDatabase(t, home, start.fresh)
			})
		}
	}
}

func TestSetup_KilledProcessLeavesDatabaseTheNextOpenFinishes(t *testing.T) {
	points := []struct {
		name string
		stop string // see setupStopEnv
	}{
		{"schema created, legacy data not yet imported", "0 INSERT OR IGNORE INTO sessions"},
		{"before the first commit", "0 COMMIT"},
		{"between ALTER TABLE and its version bump", "32 UPDATE schema_version"},
		{"before a step's commit", "32 COMMIT"},
		{"before a backup", "75 VACUUM"},
		{"inside a step with a backup and no transaction of its own", "75 DROP TABLE"},
		{"inside a rebuild with foreign keys off", "181 DROP TABLE"},
		{"after a rebuild with foreign keys off", "181 COMMIT"},
		{"before the last commit", strconv.Itoa(currentVersion) + " COMMIT"},
	}
	for _, start := range setupStarts {
		for _, point := range points {
			version, err := strconv.Atoi(strings.Fields(point.stop)[0])
			require.NoError(t, err)
			if version < currentVersion-start.steps {
				continue // already behind this starting point
			}
			if version == 0 && start.fresh && !strings.HasSuffix(point.stop, "COMMIT") {
				continue // nothing to import
			}
			t.Run(start.name+", "+point.name, func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				start.prepare(t, home)
				killed := startSetupChild(t, home, "kill "+point.stop)
				require.Empty(t, killed.next(), "the child dies before it opens the database")

				next := startSetupChild(t, home, "")
				require.Regexp(t, `^opened, applied [1-9]`, next.next())
				requireFinishedDatabase(t, home, start.fresh)
			})
		}
	}
}

// Every step, not only the ones above: nothing of it may be visible to another
// connection before its single commit.
func TestSetup_EveryStepCommitsOnce(t *testing.T) {
	d := openRawMigrationDB(t)
	var path string
	require.NoError(t, d.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path))
	oldPath := globalDBPath
	globalDBPath = path // where the backups go
	t.Cleanup(func() { globalDBPath = oldPath })
	observer, err := sql.Open("sqlite", path+"?mode=ro&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	t.Cleanup(func() { _ = observer.Close() })
	observe := func() string {
		version, err := readSchemaVersion(observer)
		require.NoError(t, err)
		var schema int
		require.NoError(t, observer.QueryRow(`PRAGMA schema_version`).Scan(&schema))
		return fmt.Sprintf("v%d, schema change %d", version, schema)
	}

	step, commits := 0, 0
	before := observe()
	SetMigrationReporter(&MigrationReporter{
		Applying: func(v int) { step, commits, before = v, 0, observe() },
		Applied: func(v int) {
			assert.Equalf(t, 1, commits, "commits of v%d", v)
			version, err := readSchemaVersion(observer)
			require.NoError(t, err)
			assert.Equal(t, v, version)
		},
	})
	migrationStatementHook = func(query string) {
		if query == "COMMIT" {
			commits++
			assert.Equalf(t, before, observe(), "v%d wrote outside its transaction", step)
		}
	}
	t.Cleanup(func() { SetMigrationReporter(nil); migrationStatementHook = nil })
	require.NoError(t, migrate(d))

	var foreignKeys int
	require.NoError(t, d.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys))
	assert.Equal(t, 1, foreignKeys, "foreign keys are back on for the connection the pool keeps")
	for suffix, version := range map[string]int{
		".pre-v73-agentkey.bak": 72, ".pre-v74-agentkey.bak": 73, ".pre-v75.bak": 74,
		".pre-v181-epochns.bak": 180, ".pre-v304-mission.bak": 303,
	} {
		backup, err := sql.Open("sqlite", path+suffix+"?mode=ro")
		require.NoError(t, err)
		got, err := readSchemaVersion(backup)
		require.NoError(t, err, suffix)
		assert.Equal(t, version, got, suffix)
		require.NoError(t, backup.Close())
	}
}

// How a database got stuck for good before the setup lock: a process that had
// read v30 waited for another one's write lock until that one was killed far
// ahead, then applied v31 and recorded it. v32 has failed on its duplicate
// column ever since.
func TestSetup_StaleProcessDoesNotRewindVersion(t *testing.T) {
	d := openRawMigrationDB(t)
	step := 0
	SetMigrationReporter(&MigrationReporter{Applying: func(v int) { step = v }})
	migrationStatementHook = func(string) {
		if step == 31 {
			migrationStatementHook = nil
			_, err := d.Exec(`UPDATE schema_version SET version = 200`)
			require.NoError(t, err)
		}
	}
	t.Cleanup(func() { SetMigrationReporter(nil); migrationStatementHook = nil })

	require.ErrorContains(t, migrate(d), "database schema changed from v30 to v200 during setup")
	version, err := readSchemaVersion(d)
	require.NoError(t, err)
	assert.Equal(t, 200, version)
}

func TestRunAtomically_RefusesUnsafeOrder(t *testing.T) {
	for _, late := range []string{`VACUUM INTO 'unused'`, `PRAGMA foreign_keys = OFF`} {
		d := openRawMigrationDB(t)
		err := runAtomically(d, 0, func(d *sql.DB) error {
			if _, err := d.Exec(`CREATE TABLE early(x)`); err != nil {
				return err
			}
			_, err := d.Exec(late)
			return err
		})
		require.ErrorContains(t, err, "after its first write", late)
		var tables int
		require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&tables))
		assert.Zero(t, tables, "the failed step is rolled back")
	}
}

func holdSetupLock(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, ".tclaude", "data")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	lock := flock.New(filepath.Join(dir, "db-setup.lock"))
	locked, err := lock.TryLock()
	require.NoError(t, err)
	require.True(t, locked)
	t.Cleanup(func() { _ = lock.Close() })
}

func TestSetup_WaitIsBounded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ResetForTest()
	t.Cleanup(ResetForTest)
	holdSetupLock(t, home)
	oldWait := setupLockWait
	setupLockWait = time.Millisecond
	t.Cleanup(func() { setupLockWait = oldWait })

	_, err := Open()
	require.ErrorContains(t, err, "another tclaude process is still creating or upgrading the database")
	assert.NoFileExists(t, setupHomeDBPath(home), "nothing is created without the lock")
}

func TestSetup_CurrentDatabaseNeedsNoLock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ResetForTest()
	t.Cleanup(ResetForTest)
	_, err := Open()
	require.NoError(t, err)
	Close()
	require.NoError(t, os.Mkdir(filepath.Join(home, ".tclaude", "db.sqlite-backup"), 0o700),
		"a directory of the operator's is not a legacy database")

	holdSetupLock(t, home)
	setupLockContended = func() { t.Error("a current database asked for the setup lock") }
	t.Cleanup(func() { setupLockContended = nil })
	oldWait := setupLockWait
	setupLockWait = time.Millisecond
	t.Cleanup(func() { setupLockWait = oldWait })
	_, err = Open()
	require.NoError(t, err)
}
