package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tofutools/tclaude/pkg/testhome"
	"modernc.org/sqlite"
)

// Migrated fixture databases are expensive to build: a fresh database at the
// head version runs every migration step (~1.5s on Linux, ~3x that on the
// macOS runners), and dozens of tests and table-driven subtests each built
// their own. Each fixture is now built once per test binary by its first
// caller into one file, and every caller gets a private byte copy of that
// file. The copy is the same database
// the build produced — schema, rows, sqlite_sequence high-water marks — so
// the tests observe exactly what a fresh build gives them.

var (
	fixtureTemplateMu   sync.Mutex
	fixtureTemplateDir  string
	fixtureTemplatePath = map[string]string{}
)

// doNotWaitForTheDisk keeps SQLite from flushing every commit in the many databases that
// tests open directly, as openSQLite does for all others in a test. Each of the some 400
// migration steps is a commit. A test whose address names synchronous has what it asks for.
func doNotWaitForTheDisk() {
	sqlite.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, dsn string) error {
		if strings.Contains(dsn, "synchronous") {
			return nil
		}
		_, err := conn.ExecContext(context.Background(), "PRAGMA synchronous = OFF", nil)
		return err
	})
}

func TestMain(m *testing.M) {
	doNotWaitForTheDisk()
	code := testhome.Run(m.Run)
	if fixtureTemplateDir != "" {
		_ = os.RemoveAll(fixtureTemplateDir)
	}
	os.Exit(code)
}

// templatedFixtureDB opens a private copy of the fixture named name, building
// it with build on first use. build runs once per test binary, inside the
// first caller's test (so under that test's environment), against a
// connection opened like the callers' own.
func templatedFixtureDB(t *testing.T, name string, build func(d *sql.DB)) *sql.DB {
	t.Helper()
	return copiedFixtureDB(t, fixtureTemplate(t, name, "", build))
}

// fixtureDBAt opens a private copy of an empty database at schema version upTo.
func fixtureDBAt(t *testing.T, upTo int) *sql.DB {
	t.Helper()
	return copiedFixtureDB(t, fixtureFileAt(t, upTo))
}

func copiedFixtureDB(t *testing.T, src string) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), filepath.Base(src))
	copyFixture(t, src, path)
	d, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)")
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func copyFixture(t *testing.T, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(from)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(to, raw, 0o600))
}

// fixtureTemplate returns the captured file of the fixture named name,
// building it first if no test has yet, on a copy of the file base if there is one. The lock is released by defer so a
// failing build (require stops the test) cannot wedge later callers.
func fixtureTemplate(t *testing.T, name, base string, build func(d *sql.DB)) string {
	t.Helper()
	fixtureTemplateMu.Lock()
	defer fixtureTemplateMu.Unlock()
	if src, ok := fixtureTemplatePath[name]; ok {
		return src
	}
	if fixtureTemplateDir == "" {
		dir, err := os.MkdirTemp("", "tclaude-db-fixtures-")
		require.NoError(t, err)
		fixtureTemplateDir = dir
	}
	src := filepath.Join(fixtureTemplateDir, name+".sqlite")
	// A failed build must not leave a half-migrated file for the next caller.
	defer func() {
		if _, ok := fixtureTemplatePath[name]; !ok {
			_ = os.Remove(src)
		}
	}()
	// Hermetic: some migration steps read the home directory (the legacy
	// config import), and the template is shared by every caller whatever
	// HOME the first one runs under. Build under an empty home, restored
	// afterwards; the package runs no parallel tests, so the process-wide
	// change cannot leak into another test.
	restoreHome := isolatedHome(t)
	defer restoreHome()
	if base != "" {
		copyFixture(t, base, src)
	}
	d, err := sql.Open("sqlite", src+"?_pragma=foreign_keys(1)")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	build(d)
	// Closed, the file is the whole database: these connections use SQLite's
	// default rollback journal, never WAL. (VACUUM INTO is no substitute: it
	// rewrites sqlite_master in a new order, which the schema dumps compare.)
	require.NoError(t, d.Close(), "close fixture %s", name)
	fixtureTemplatePath[name] = src
	return src
}

// isolatedHome points HOME (and USERPROFILE) at a fresh empty directory and
// returns the function that restores them.
func isolatedHome(t *testing.T) func() {
	t.Helper()
	home := t.TempDir()
	saved := map[string]*string{}
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if v, ok := os.LookupEnv(key); ok {
			saved[key] = &v
		} else {
			saved[key] = nil
		}
		require.NoError(t, os.Setenv(key, home))
	}
	return func() {
		for key, v := range saved {
			if v == nil {
				_ = os.Unsetenv(key)
			} else {
				_ = os.Setenv(key, *v)
			}
		}
	}
}

// fixtureVersions are the old schema versions that tests start from, in order. Each
// continues from the one before it, so that the migrations up to the last run once
// for all of them.
var fixtureVersions = []int{136, 180, 183, 336, 408, 409}

// fixtureFileAt is the file of an empty database at schema version upTo, one of
// fixtureVersions: the base schema plus every migration step up to and including it.
func fixtureFileAt(t *testing.T, upTo int) string {
	t.Helper()
	at := slices.Index(fixtureVersions, upTo)
	require.GreaterOrEqual(t, at, 0, "add %d to fixtureVersions", upTo)
	base, from := "", 0
	if at > 0 {
		from = fixtureVersions[at-1]
		base = fixtureFileAt(t, from)
	}
	return fixtureTemplate(t, fmt.Sprintf("v%d", upTo), base, func(d *sql.DB) {
		if base == "" {
			require.NoError(t, createSchema(d))
		}
		for _, step := range migrationSteps {
			if step.version > from && step.version <= upTo {
				require.NoErrorf(t, step.apply(d), "migration v%d", step.version)
			}
		}
		require.Equal(t, upTo, schemaVersion(d))
	})
}
