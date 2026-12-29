package db

import "testing"

// The tests here are about the database itself (migrations, VACUUM, dumps), so
// they start from one with the page size of a real one.
func init() { testTemplatePageSize = 4096 }

func TestMigrationTemplateHasThePageSizeItWasAskedFor(t *testing.T) {
	setupTestDB(t)
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{512, 4096} {
		testTemplatePageSize = size
		path := t.TempDir() + "/template.sqlite"
		if err := vacuumTemplateInto(d, path); err != nil {
			t.Fatal(err)
		}
		copied, err := openSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		var got int
		var mode string
		if err := copied.QueryRow("PRAGMA page_size").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if err := copied.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
			t.Fatal(err)
		}
		if got != size || mode != "wal" || schemaVersion(copied) != currentVersion {
			t.Errorf("asked for pages of %d: page size %d, journal %s, schema %d", size, got, mode, schemaVersion(copied))
		}
		_ = copied.Close()
	}
}
