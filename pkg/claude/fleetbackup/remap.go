package fleetbackup

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// Change counts what a restore rewrote in one place.
type Change struct {
	Where string
	Count int
}

// remapper changes the paths in an unpacked backup to this machine's.
type remapper struct {
	paths   *PathMap
	m       Manifest
	tree    string
	home    string
	changes map[string]int
	notes   []string
}

func newRemapper(m Manifest, tree, home string, extra map[string]string) (*remapper, error) {
	folders := map[string]string{m.Home: home}
	if m.HomeLink != "" {
		folders[m.HomeLink] = home
	}
	maps.Copy(folders, extra)
	paths, err := NewPathMap(folders)
	if err != nil {
		return nil, err
	}
	return &remapper{paths: paths, m: m, tree: tree, home: home, changes: map[string]int{}}, nil
}

// addRoots maps what was a link, or lay outside the home folder, to the
// ordinary folder it is now. A folder that somebody works in is not mapped:
// it is a repository of its own, which a harness's folder linked to.
func (r *remapper) addRoots(known []string) error {
	folders := map[string]string{}
	for _, p := range r.paths.pairs {
		folders[p[0]] = p[1]
	}
	for _, root := range r.m.Roots {
		if root.Source == filepath.Join(r.m.Home, filepath.FromSlash(root.Dest)) || folders[root.Source] != "" ||
			slices.ContainsFunc(known, func(cwd string) bool { return cwd == root.Source || strings.HasPrefix(cwd, root.Source+"/") }) {
			continue
		}
		folders[root.Source] = filepath.Join(r.home, filepath.FromSlash(root.Dest))
	}
	paths, err := NewPathMap(folders)
	if err != nil {
		return err
	}
	r.paths = paths
	return nil
}

// own reports whether a file lies in the unpacked tree itself. The backup may
// hold links, and what they lead to is not the restore's to change.
func (r *remapper) own(file string) bool {
	tree, err := filepath.EvalSymlinks(r.tree)
	if err != nil {
		return false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		return false
	}
	_, in := inside(tree, dir)
	return in || dir == tree
}

func (r *remapper) report() []Change {
	var out []Change
	for _, where := range slices.Sorted(maps.Keys(r.changes)) {
		out = append(out, Change{Where: where, Count: r.changes[where]})
	}
	return out
}

func (r *remapper) in(rel string) string { return filepath.Join(r.tree, filepath.FromSlash(rel)) }

type remapStore struct {
	dest  string
	paths harness.BackupPaths
}

// stores pairs each harness directory in the backup with what its harness
// says about paths. A backup that does not name its directories has them in
// their default places.
func (r *remapper) stores() []remapStore {
	var out []remapStore
	add := func(dest string, p harness.BackupPaths) {
		if !slices.ContainsFunc(out, func(s remapStore) bool { return s.dest == dest }) {
			out = append(out, remapStore{dest, p})
		}
	}
	for _, name := range harness.Names() {
		h, _ := harness.Get(name)
		if h == nil || h.Backup == nil {
			continue
		}
		for def, paths := range h.Backup.Paths {
			for _, s := range r.m.Stores {
				if s.Harness == name && s.Default == def {
					add(s.Dest, paths)
				}
			}
			if len(r.m.Stores) == 0 {
				add(def, paths)
			}
		}
	}
	return out
}

// files rewrites everything but the databases. The working folders that the
// databases know are needed for the names of the harnesses' folders.
func (r *remapper) files(ctx context.Context, known []string) error {
	if r.paths.Same() {
		return nil
	}
	for _, s := range r.stores() {
		if s.paths.FolderID != nil {
			for _, cwd := range known {
				if to, ok := r.paths.Path(cwd); ok {
					r.paths.exact[s.paths.FolderID(cwd)] = s.paths.FolderID(to)
				}
			}
		}
		if s.paths.Folders != "" {
			if err := r.renameFolders(s, known); err != nil {
				return err
			}
		}
	}
	if err := r.links(); err != nil {
		return err
	}
	if err := r.settings(r.in(tclaudeDir + "/data/config.json")); err != nil {
		return err
	}
	for _, s := range r.stores() {
		if err := r.storeFiles(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// renameFolders renames the directories a harness names after a working
// folder, and teaches the path map the new names.
func (r *remapper) renameFolders(s remapStore, known []string) error {
	rel := path.Join(s.dest, s.paths.Folders)
	dir := r.in(rel)
	// Without the folder, or with a link in its place, nothing is renamed, but
	// the database still names what is in it.
	var entries []os.DirEntry
	if info, err := os.Lstat(dir); err == nil && info.IsDir() && r.own(dir) {
		if entries, err = os.ReadDir(dir); err != nil {
			return err
		}
	}
	names := map[string]string{}
	learn := func(cwd string) {
		if to, ok := r.paths.Path(cwd); ok {
			if from := s.paths.FolderName(cwd); names[from] == "" {
				names[from] = s.paths.FolderName(to)
			}
		}
	}
	for _, cwd := range known {
		learn(cwd)
	}
	taken := map[string]bool{}
	for _, e := range entries {
		taken[e.Name()] = true
	}
	for _, e := range entries {
		from := e.Name()
		if !e.IsDir() {
			continue
		}
		if names[from] == "" {
			if cwd := folderOf(filepath.Join(dir, from), s.paths.FolderName); cwd != "" {
				learn(cwd)
			} else {
				// Nothing in it says which folder it is for, but these names
				// are made one character at a time.
				for _, p := range r.paths.pairs {
					old, to := s.paths.FolderName(p[0]), s.paths.FolderName(p[1])
					core, end := strings.TrimRight(old, "-"), old[len(strings.TrimRight(old, "-")):]
					rest, ok := strings.CutPrefix(from, core)
					if ok && (rest == end || strings.HasPrefix(rest, "-")) {
						names[from] = strings.TrimRight(to, "-") + rest
						break
					}
				}
			}
		}
		to := names[from]
		if to == "" || to == from {
			continue
		}
		if taken[to] {
			return fmt.Errorf("two folders of the old machine would both become %s/%s here; change --map", rel, to)
		}
		if len(to) > 200 {
			r.notes = append(r.notes, fmt.Sprintf("~/%s/%s: the harness shortens names this long, and may not find the conversations in it", rel, to))
		}
		if err := os.Rename(filepath.Join(dir, from), filepath.Join(dir, to)); err != nil {
			return err
		}
		taken[to] = true
		r.changes["~/"+rel+" (folder names)"]++
	}
	parents := []string{filepath.Join(r.m.Home, filepath.FromSlash(rel))}
	if r.m.HomeLink != "" {
		parents = append(parents, filepath.Join(r.m.HomeLink, filepath.FromSlash(rel)))
	}
	for _, root := range r.m.Roots {
		if root.Dest == rel {
			parents = append(parents, root.Source)
		} else if below, ok := strings.CutPrefix(rel, root.Dest+"/"); ok {
			parents = append(parents, filepath.Join(root.Source, filepath.FromSlash(below)))
		}
	}
	for _, parent := range uniq(parents) {
		r.paths.folders = append(r.paths.folders, renamedFolder{parent: parent, names: names})
	}
	return nil
}

// folderOf reads the working folder that a harness's directory is for from
// the conversations in it.
func folderOf(dir string, name func(string) string) string {
	files, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*.jsonl"))
	for _, file := range files[:min(5, len(files))] {
		found := ""
		_ = eachLine(file, func(line []byte) error {
			if !bytes.Contains(line, []byte(`"cwd"`)) {
				return nil
			}
			_, _, _ = editJSON(line, func(p []string, isKey bool, s string) string {
				if !isKey && len(p) == 1 && p[0] == "cwd" && name(s) == filepath.Base(dir) {
					found = s
				}
				return s
			})
			return io.EOF // One look is enough.
		})
		if found != "" {
			return found
		}
	}
	return ""
}

// links points absolute links to the new places.
func (r *remapper) links() error {
	for _, dest := range r.m.destinations() {
		if _, err := os.Lstat(r.in(dest)); err != nil || !r.own(r.in(dest)) {
			continue
		}
		err := filepath.WalkDir(r.in(dest), func(file string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			} else if err != nil {
				return err
			}
			if d.Type()&fs.ModeSymlink == 0 {
				return nil
			}
			target, err := os.Readlink(file)
			if err != nil {
				return err
			}
			to, ok := r.paths.Path(target)
			if !ok {
				return nil
			}
			if err := os.Remove(file); err != nil {
				return err
			}
			r.changes["~/"+dest+" (links)"]++
			return os.Symlink(to, file)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *remapper) storeFiles(ctx context.Context, s remapStore) error {
	base := r.in(s.dest)
	glob := func(pattern string) []string {
		files, _ := filepath.Glob(filepath.Join(escapeGlob(base), filepath.FromSlash(pattern)))
		return files
	}
	for _, pattern := range s.paths.Settings {
		for _, file := range glob(pattern) {
			if err := r.settings(file); err != nil {
				return err
			}
		}
	}
	for _, pattern := range s.paths.Values {
		for _, file := range glob(pattern) {
			err := r.edit(file, func(raw string) (string, bool) {
				value := strings.TrimSpace(raw)
				to, ok := r.paths.Path(value)
				return strings.Replace(raw, value, to, 1), ok
			})
			if err != nil {
				return err
			}
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(s.paths.Records)) {
		fields := s.paths.Records[rel]
		top := filepath.Join(base, filepath.FromSlash(rel))
		if _, err := os.Lstat(top); err != nil || !r.own(top) {
			continue
		}
		err := filepath.WalkDir(top, func(file string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			} else if err != nil {
				return err
			}
			if !d.Type().IsRegular() || filepath.Ext(file) != ".jsonl" {
				return ctx.Err()
			}
			n, err := r.records(file, fields)
			if err != nil {
				return fmt.Errorf("change the folders in %s: %w", file, err)
			}
			if n > 0 {
				r.changes["~/"+path.Join(s.dest, rel)+" (files with conversations)"]++
			}
			return ctx.Err()
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// settings rewrites one settings file, by its kind.
func (r *remapper) settings(file string) error {
	ext := filepath.Ext(file)
	return r.edit(file, func(raw string) (string, bool) {
		if ext == ".yaml" || ext == ".yml" {
			return r.yaml(raw)
		}
		return r.paths.Settings(raw, ext == ".toml")
	})
}

// yaml rewrites top-level "key: /path" lines.
func (r *remapper) yaml(raw string) (string, bool) {
	lines, changed := strings.SplitAfter(raw, "\n"), false
	for i, line := range lines {
		key, value, ok := strings.Cut(line, ": ")
		if !ok || key == "" || strings.ContainsAny(key, " \t#\"'") {
			continue
		}
		bare := strings.Trim(strings.TrimSpace(value), `"'`)
		if to, ok := r.paths.Path(bare); ok {
			lines[i], changed = key+": "+strings.Replace(value, bare, to, 1), true
		}
	}
	return strings.Join(lines, ""), changed
}

func (r *remapper) edit(file string, change func(string) (string, bool)) error {
	info, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) || err == nil && (!info.Mode().IsRegular() || !r.own(file)) {
		return nil
	} else if err != nil {
		return err
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	to, ok := change(string(raw))
	if !ok {
		return nil
	}
	rel, _ := filepath.Rel(r.tree, file)
	r.changes["~/"+filepath.ToSlash(rel)]++
	return replaceFile(file, info, func(w io.Writer) error {
		_, err := io.WriteString(w, to)
		return err
	})
}

// replaceFile writes a file anew and keeps its mode and times: harnesses sort
// conversations by them.
func replaceFile(file string, info fs.FileInfo, write func(io.Writer) error) error {
	next := file + ".restoring"
	out, err := os.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()|0o200)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(out, 1<<20)
	err = errors.Join(write(w), w.Flush(), out.Close())
	if err == nil {
		err = errors.Join(os.Chmod(next, info.Mode().Perm()), os.Chtimes(next, info.ModTime(), info.ModTime()))
	}
	if err == nil {
		err = os.Rename(next, file)
	}
	if err != nil {
		_ = os.Remove(next)
	}
	return err
}

// records rewrites the named fields in a JSON-lines file, and nothing else
// in it.
func (r *remapper) records(file string, fields []string) (int, error) {
	var names [][]byte
	for _, f := range fields {
		names = append(names, []byte(`"`+f[strings.LastIndexByte(f, '.')+1:]+`"`))
	}
	change := func(line []byte) ([]byte, bool) {
		if !slices.ContainsFunc(names, func(n []byte) bool { return bytes.Contains(line, n) }) {
			return line, false
		}
		out, ok, err := editJSON(line, func(p []string, isKey bool, s string) string {
			if !isKey && slices.Contains(fields, strings.TrimSuffix(strings.Join(p, "."), ".[]")) {
				s, _ = r.paths.Path(s)
			}
			return s
		})
		return out, ok && err == nil // A torn line stays as it is.
	}
	// Most files need no change on a machine with the same folders.
	count := 0
	if err := eachLine(file, func(line []byte) error {
		if _, ok := change(line); ok {
			count = 1
			return io.EOF
		}
		return nil
	}); err != nil || count == 0 {
		return 0, err
	}
	info, err := os.Stat(file)
	if err != nil {
		return 0, err
	}
	count = 0
	return count, errors.Join(replaceFile(file, info, func(w io.Writer) error {
		return eachLine(file, func(line []byte) error {
			line, ok := change(line)
			if ok {
				count++
			}
			_, err := w.Write(line)
			return err
		})
	}))
}

// eachLine passes each line, its newline included, until fn returns an error.
// io.EOF from fn just stops.
func eachLine(file string, fn func([]byte) error) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	in := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 0 {
			if ferr := fn(line); errors.Is(ferr, io.EOF) {
				return nil
			} else if ferr != nil {
				return ferr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// mainDatabase rewrites tclaude's own database by its column table, and
// empties the tables that describe the old machine.
func (r *remapper) mainDatabase(ctx context.Context, tx *sql.Tx) error {
	for _, table := range machineTables {
		if ok, err := hasColumn(ctx, tx, table, ""); err != nil {
			return err
		} else if ok {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+quoteName(table)); err != nil {
				return err
			}
		}
	}
	if r.paths.Same() {
		return nil
	}
	for _, column := range slices.Sorted(maps.Keys(pathColumns)) {
		var change func(string) (string, bool)
		switch pathColumns[column] {
		case keep:
			continue
		case rewritePath:
			change = r.paths.Path
		case rewriteText:
			change = r.paths.Text
		case rewriteJSON:
			change = r.jsonOrPath
		}
		table, name, _ := strings.Cut(column, ".")
		n, err := rewriteColumn(ctx, tx, table, name, change)
		if err != nil {
			return fmt.Errorf("change the folders in %s: %w", column, err)
		}
		if n > 0 {
			r.changes[column] += n
		}
	}
	return nil
}

func (r *remapper) jsonOrPath(s string) (string, bool) {
	if to, ok, err := r.paths.JSON(s); err == nil {
		return to, ok
	}
	return r.paths.Path(s)
}

// harnessDatabase rewrites the values in a harness's own database that are a
// path. Its tables change with the harness's versions, so they are not named
// here, except for columns that hold JSON.
func (r *remapper) harnessDatabase(ctx context.Context, dest string) error {
	if r.paths.Same() {
		return nil
	}
	var jsonColumns []string
	for _, s := range r.stores() {
		if strings.HasPrefix(dest, s.dest+"/") {
			jsonColumns = append(jsonColumns, s.paths.JSONColumns...)
		}
	}
	if !r.own(r.in(dest)) {
		return errors.New("a link leads out of the backup")
	}
	d, err := openReadWrite(r.in(dest))
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	columns, err := textColumns(ctx, tx)
	if err != nil {
		return err
	}
	for _, c := range columns {
		change := r.paths.Path
		if slices.Contains(jsonColumns, c[0]+"."+c[1]) {
			change = r.jsonOrPath
		}
		n, err := rewriteColumn(ctx, tx, c[0], c[1], change)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", c[0], c[1], err)
		}
		if n > 0 {
			r.changes["~/"+dest] += n
		}
	}
	return tx.Commit()
}

// textColumns lists the ordinary tables' columns that may hold text.
func textColumns(ctx context.Context, tx *sql.Tx) ([][2]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT m.name, c.name FROM pragma_table_list m JOIN pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.schema = 'main' AND m.name NOT LIKE 'sqlite!_%' ESCAPE '!'
			AND upper(c.type) NOT IN ('INTEGER', 'REAL', 'BOOLEAN') ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][2]string
	for rows.Next() {
		var c [2]string
		if err := rows.Scan(&c[0], &c[1]); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// hasColumn also answers for the table itself, with an empty column.
func hasColumn(ctx context.Context, tx *sql.Tx, table, column string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info(?) WHERE ? IN ('', name)", table, column).Scan(&n)
	return n > 0, err
}

func quoteName(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// rewriteColumn changes one column and returns the number of rows. A column
// that an older database lacks has none.
func rewriteColumn(ctx context.Context, tx *sql.Tx, table, column string, change func(string) (string, bool)) (int, error) {
	if ok, err := hasColumn(ctx, tx, table, column); err != nil || !ok {
		return 0, err
	}
	t, c := quoteName(table), quoteName(column)
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("SELECT DISTINCT %s FROM %s WHERE instr(%s, '/') > 0", c, t, c))
	if err != nil {
		return 0, err
	}
	changed := map[string]string{}
	for rows.Next() {
		var v any
		if err := rows.Scan(&v); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if s, ok := v.(string); ok { // Not a blob.
			if to, ok := change(s); ok {
				changed[s] = to
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(changed) == 0 {
		return 0, err
	}
	// One pass over the table, whatever its key is.
	if _, err := tx.ExecContext(ctx, "CREATE TEMP TABLE IF NOT EXISTS restore_change(old TEXT PRIMARY KEY, new TEXT) WITHOUT ROWID"); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM restore_change"); err != nil {
		return 0, err
	}
	add, err := tx.PrepareContext(ctx, "INSERT INTO restore_change VALUES(?, ?)")
	if err != nil {
		return 0, err
	}
	defer func() { _ = add.Close() }()
	for from, to := range changed {
		if _, err := add.ExecContext(ctx, from, to); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, fmt.Sprintf(
		"UPDATE %[1]s SET %[2]s = (SELECT new FROM restore_change WHERE old = %[1]s.%[2]s) WHERE %[2]s IN (SELECT old FROM restore_change)", t, c))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
