package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tofutools/tclaude/pkg/common"
)

// Test-only migration template.
//
// A fresh database is built by createSchema + replaying the entire
// v0->vN migration chain. On pure-Go sqlite (modernc) that costs ~290ms,
// and the test suite opens a brand-new database per test (each test resets
// $HOME + the singleton), so that 290ms is paid hundreds of times and
// dominates total wall-clock.
//
// These helpers cache the first fully-migrated *empty* database produced in
// a test process and let sibling tests seed their db file from that snapshot,
// so migrate() sees the current version and returns immediately. Net effect:
// the migration chain runs once per `go test` process instead of once per
// test. The mechanism is inert in production — the gate (testTemplateEnabled)
// is only flipped by ResetForTest, which is documented test-only.
var (
	testTemplateMu      sync.Mutex
	testTemplateEnabled bool
	testTemplateBytes   []byte
)

// enableMigrationTemplate arms the template fast-path for the current
// process. Called from ResetForTest so every test that resets the DB opts in
// transparently.
func enableMigrationTemplate() {
	testTemplateMu.Lock()
	testTemplateEnabled = true
	testTemplateMu.Unlock()
}

// legacySourcesPresent reports whether the importLegacyData inputs exist under
// the .tclaude dir. When they do we must run the real createSchema +
// importLegacyData path (see TestLegacyImport), never the template short-cut.
func legacySourcesPresent(tcDir string) bool {
	for _, sub := range []string{"claude-sessions", "notify-state"} {
		if fi, err := os.Stat(filepath.Join(tcDir, sub)); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// maybeSeedFromTemplate writes the cached migrated snapshot to dbPath when one
// is available and safe to use, so the subsequent migrate() is a no-op.
// Returns true when it seeded (and thus capture should be skipped).
func maybeSeedFromTemplate(dbPath string) bool {
	testTemplateMu.Lock()
	defer testTemplateMu.Unlock()
	if !testTemplateEnabled || len(testTemplateBytes) == 0 {
		return false
	}
	// Legacy import inputs live at the tclaude ROOT (~/.tclaude/claude-sessions,
	// ~/.tclaude/notify-state), one level above the DB's data/ dir. Check there,
	// not filepath.Dir(dbPath) (which is ~/.tclaude/data).
	if legacySourcesPresent(common.TclaudeDir()) {
		return false
	}
	if _, err := os.Stat(dbPath); err == nil {
		return false // a real db is already present; don't clobber it
	}
	if err := os.WriteFile(dbPath, testTemplateBytes, 0600); err != nil {
		return false
	}
	return true
}

// maybeCaptureTemplate snapshots a freshly-migrated empty database into the
// process-wide template cache via VACUUM INTO (which yields a self-contained
// single-file copy regardless of WAL state). No-op unless the fast-path is
// armed, the cache is empty, and no legacy data was imported into this db.
func maybeCaptureTemplate(d *sql.DB) {
	testTemplateMu.Lock()
	defer testTemplateMu.Unlock()
	if !testTemplateEnabled || len(testTemplateBytes) > 0 {
		return
	}
	if legacySourcesPresent(common.TclaudeDir()) {
		return
	}
	tmp, err := os.CreateTemp("", "tclaude-dbtmpl-*.sqlite")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath) // VACUUM INTO requires the target not to exist
	if err := vacuumTemplateInto(d, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	b, err := os.ReadFile(tmpPath)
	_ = os.Remove(tmpPath)
	if err == nil {
		testTemplateBytes = b
	}
}

// testTemplatePageSize is the page size of the databases tests start from. Each
// table and index takes a page of its own even when it is empty, and SQLite writes
// whole pages, to the WAL and at the checkpoint. With hundreds of empty tables and
// thousands of tests, SQLite's usual 4096 made a run of the daemon's tests write tens
// of GB. No query depends on it. This package's own tests, which are about the
// database itself, keep 4096 (migration_template_test.go).
var testTemplatePageSize = 512

// vacuumTemplateInto writes d's content to path with the template's page size. The
// setting belongs to the connection, which is not used again afterwards.
func vacuumTemplateInto(d *sql.DB, path string) error {
	ctx := context.Background()
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA page_size = %d", testTemplatePageSize)); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// PrepareMigrationTemplateForTest builds one empty migrated database before
// m.Run and shares its immutable snapshot with child test binaries. The parent
// owns cleanup after all child processes have stopped. Production ignores it.
func PrepareMigrationTemplateForTest() (func(), error) {
	if !testing.Testing() {
		return nil, fmt.Errorf("migration templates are test-only")
	}
	const env = "TCLAUDE_TEST_DB_TEMPLATE"
	if path := os.Getenv(env); path != "" {
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) || os.IsPermission(err) {
			// Sandbox helpers can hide the parent's private temporary directory.
			// Leave their cache lazy: their first DB open migrates and captures
			// a template inside their own namespace, if they need a DB at all.
			return func() {}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read inherited test DB template: %w", err)
		}
		d, err := sql.Open("sqlite", path+"?mode=ro&immutable=1")
		if err != nil {
			return nil, err
		}
		version := schemaVersion(d)
		_ = d.Close()
		if version != currentVersion {
			return nil, fmt.Errorf("test DB template schema %d, want %d", version, currentVersion)
		}
		testTemplateMu.Lock()
		testTemplateBytes, testTemplateEnabled = b, true
		testTemplateMu.Unlock()
		return func() {}, nil
	}
	root, err := os.MkdirTemp("", "tclaude-test-db-")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (func(), error) { _ = os.RemoveAll(root); return nil, err }
	home, homeSet := os.LookupEnv("HOME")
	restoreHome := func() {
		if homeSet {
			_ = os.Setenv("HOME", home)
		} else {
			_ = os.Unsetenv("HOME")
		}
	}
	if err := os.Setenv("HOME", root); err != nil {
		return fail(err)
	}
	ResetForTest()
	_, err = Open()
	Close()
	restoreHome()
	if err != nil {
		return fail(err)
	}
	testTemplateMu.Lock()
	b := append([]byte(nil), testTemplateBytes...)
	testTemplateMu.Unlock()
	if len(b) == 0 {
		return fail(fmt.Errorf("empty migrated test DB template"))
	}
	path := filepath.Join(root, "template.sqlite")
	if err := os.WriteFile(path, b, 0600); err != nil {
		return fail(err)
	}
	if err := os.Setenv(env, path); err != nil {
		return fail(err)
	}
	return func() { _ = os.Unsetenv(env); _ = os.RemoveAll(root) }, nil
}
