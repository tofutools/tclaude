package fleetbackup

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

func openReadOnly(file string) (*sql.DB, error) {
	dsn := url.URL{Scheme: "file", Path: file, RawQuery: "mode=ro&_pragma=busy_timeout(10000)"}
	d, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	return d, nil
}

func openReadWrite(file string) (*sql.DB, error) {
	dsn := url.URL{Scheme: "file", Path: file, RawQuery: "mode=rw&_pragma=busy_timeout(10000)"}
	d, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	return d, nil
}

// copyDatabase writes one consistent copy of a live SQLite file and checks
// it. VACUUM INTO orders the pages the same way each time, so an unchanged
// table costs the repository next to nothing.
func copyDatabase(ctx context.Context, source, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	src, err := openReadOnly(source)
	if err != nil {
		return err
	}
	_, err = src.ExecContext(ctx, "VACUUM INTO ?", target)
	_ = src.Close()
	if err != nil {
		return fmt.Errorf("copy %s: %w", source, err)
	}
	if err := checkDatabase(ctx, target, "quick_check"); err != nil {
		return fmt.Errorf("the copy of %s: %w", source, err)
	}
	return os.Chmod(target, 0o600)
}

// emptyColumns removes the values of "table.column"s from a copy, also from
// its free space. Tables the database does not have are fine.
func emptyColumns(ctx context.Context, file string, columns []string) error {
	d, err := openReadWrite(file)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	if _, err := d.ExecContext(ctx, "PRAGMA secure_delete = ON"); err != nil {
		return err
	}
	for _, c := range columns {
		table, column, _ := strings.Cut(c, ".")
		var n int
		if err := d.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info(?) WHERE ? IN (name, '*')", table, column).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		change := fmt.Sprintf("UPDATE %s SET %s = ''", quoteName(table), quoteName(column))
		if column == "*" {
			change = "DELETE FROM " + quoteName(table)
		}
		if _, err := d.ExecContext(ctx, change); err != nil {
			return fmt.Errorf("take the logins out of %s: %w", c, err)
		}
	}
	return nil
}

func checkDatabase(ctx context.Context, file, pragma string) error {
	d, err := openReadOnly(file)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	var answer string
	if err := d.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&answer); err != nil {
		return err
	}
	if answer != "ok" {
		return fmt.Errorf("damaged: %s", answer)
	}
	return nil
}

// roomFor fails when copying the databases would come close to filling the
// disk: the live database shares it.
func roomFor(dir string, databases []Root) error {
	const spare = 256 << 20
	var need uint64 = spare
	for _, db := range databases {
		for _, suffix := range []string{"", "-wal"} {
			if info, err := os.Stat(db.Source + suffix); err == nil {
				need += uint64(info.Size())
			}
		}
	}
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return fmt.Errorf("read free disk space: %w", err)
	}
	if free := s.Bavail * uint64(s.Bsize); free < need {
		return fmt.Errorf("not enough free disk space to copy the databases: %d MB free, %d MB needed", free>>20, need>>20)
	}
	return nil
}
