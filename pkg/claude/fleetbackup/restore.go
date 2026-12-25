package fleetbackup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
)

// RestoreOptions says what to restore, and where.
type RestoreOptions struct {
	// Snapshot is a backup's id, or a prefix of it. Empty means the newest.
	Snapshot string
	// Host picks the newest backup of one machine, for a repository that
	// holds several.
	Host string
	// Home is the home folder to restore into; empty means this user's.
	Home string
	// Map says where folders of the old machine outside its home folder, or
	// moved within it, are on this one. The home folder needs no entry.
	Map map[string]string
	// Preview works out what would change and writes nothing to Home.
	Preview bool
	// Progress is told what is happening.
	Progress func(string)
}

// RestoreReport says what a restore did, and what the operator has to see to.
type RestoreReport struct {
	Snapshot Snapshot
	Manifest Manifest
	Home     string
	Agents   int
	Groups   int
	// Changes are the places where folders of the old machine were replaced.
	Changes []Change
	// Notes are things to know about single files.
	Notes []string
	// MissingFolders are folders agents and groups work in that are not on
	// this machine.
	MissingFolders []MissingFolder
	// Interrupted are folders with what an earlier restore, which was
	// stopped half-way, had put in place.
	Interrupted []string
	// OpenRuns are process runs that were under way, as "id (template)".
	OpenRuns []string
	// BrokenLinks point to something that was not in the backup.
	BrokenLinks []string
	// SetAside is where an unused ~/.tclaude was moved, if there was one.
	SetAside string
	// RestoredAsFolders were links, or lay outside the home folder.
	RestoredAsFolders []Root
}

// FindSnapshot resolves which backup to restore.
func FindSnapshot(ctx context.Context, store Store, id, host string) (Snapshot, error) {
	snaps, err := store.Snapshots(ctx, Tag)
	if err != nil {
		return Snapshot{}, err
	}
	if id != "" && id != "latest" {
		snaps = slices.DeleteFunc(snaps, func(s Snapshot) bool { return !strings.HasPrefix(s.ID, id) })
		if len(snaps) != 1 {
			return Snapshot{}, fmt.Errorf("%d backups match %q; `tclaude backup ls` lists them", len(snaps), id)
		}
		return snaps[0], nil
	}
	var hosts []string
	for _, s := range snaps {
		hosts = append(hosts, s.Hostname)
	}
	hosts = uniq(hosts)
	if host != "" {
		snaps = slices.DeleteFunc(snaps, func(s Snapshot) bool { return s.Hostname != host })
	} else if len(hosts) > 1 {
		return Snapshot{}, fmt.Errorf("the repository holds backups of several machines (%s); choose one with --host", strings.Join(hosts, ", "))
	}
	if len(snaps) == 0 {
		return Snapshot{}, errors.New("no backup found in the repository")
	}
	return snaps[len(snaps)-1], nil
}

// Restore unpacks a backup into a home folder that holds nothing it would
// replace, and leaves it held (package restorehold). Everything is unpacked
// and checked in a folder of its own first, and ~/.tclaude is moved into place
// last, with the hold already in it: at no moment is there a restored node
// that is not held.
func Restore(ctx context.Context, store Store, opts RestoreOptions) (_ *RestoreReport, err error) {
	say := opts.Progress
	if say == nil {
		say = func(string) {}
	}
	home := opts.Home
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = h
	}
	if !opts.Preview { // A preview writes nothing there.
		if err := os.MkdirAll(home, 0o700); err != nil {
			return nil, err
		}
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	} else if !opts.Preview || !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if home, err = filepath.Abs(home); err != nil {
		return nil, err
	}
	snap, err := FindSnapshot(ctx, store, opts.Snapshot, opts.Host)
	if err != nil {
		return nil, err
	}
	m, err := readManifest(ctx, store, snap.ID)
	if err != nil {
		return nil, fmt.Errorf("backup %s: %w", snap.ID, err)
	}
	for _, dest := range m.destinations() {
		if !filepath.IsLocal(filepath.FromSlash(dest)) || dest == "." {
			return nil, fmt.Errorf("backup %s names %q, which is not inside a home folder", snap.ID, dest)
		}
	}
	// Before anything is moved: this home may be in use by now.
	if err := unusedTclaude(ctx, home); err != nil {
		return nil, err
	}
	aside, err := earlierRestores(home, opts.Preview)
	defer func() {
		if err != nil && len(aside) > 0 {
			err = fmt.Errorf("%w\nWhat an earlier, interrupted restore had put in place is now in %s", err, strings.Join(aside, ", "))
		}
	}()
	if err != nil {
		return nil, err
	}
	if err := refuseUsedHome(ctx, home, m); err != nil {
		return nil, err
	}

	parent := home
	if opts.Preview {
		parent = "" // The system's place for temporary files.
	}
	work, err := os.MkdirTemp(parent, restorePrefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	lock := flock.New(filepath.Join(work, restoreLock))
	if err := lock.Lock(); err != nil {
		return nil, err
	}
	defer func() { _ = lock.Unlock() }()
	tree := filepath.Join(work, "home")
	report := &RestoreReport{Snapshot: snap, Manifest: m, Home: home, Interrupted: aside}
	change, err := newRemapper(m, tree, home, opts.Map)
	if err != nil {
		return nil, err
	}
	look := ignoresCase
	if opts.Preview {
		look = seemsToIgnoreCase
	}
	if blind, err := look(home); err != nil {
		return nil, err
	} else if blind {
		if err := refuseClashes(ctx, store, snap.ID); err != nil {
			return nil, err
		}
	}

	say(fmt.Sprintf("Unpacking backup %.8s of %s from %s", snap.ID, m.Host, m.Time.Local().Format("2006-01-02 15:04")))
	if opts.Preview {
		// The database is enough to say what would change.
		m.Databases = []string{mainDatabase}
		err = store.Restore(ctx, snap.ID, "", []string{stageDir}, tree)
	} else {
		err = unpack(ctx, store, snap.ID, m, work, change, report)
	}
	if err != nil {
		return nil, err
	}
	say("Checking the databases")
	if err := placeDatabases(ctx, m, change); err != nil {
		return nil, err
	}
	if !change.paths.Same() {
		say("Changing the old machine's folders to this one's")
	}
	folders, err := settle(ctx, change, report)
	if err != nil {
		return nil, err
	}
	for _, name := range m.Databases {
		if name != mainDatabase {
			if err := change.harnessDatabase(ctx, name); err != nil {
				return nil, fmt.Errorf("change the folders in ~/%s: %w", name, err)
			}
		}
	}
	report.Changes, report.Notes = change.report(), change.notes
	if opts.Preview {
		report.MissingFolders = missingFolders(folders, change.paths)
		return report, nil
	}
	for _, l := range m.Links {
		at := change.in(l.Dest)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return nil, err
		}
		if !change.own(at) {
			return nil, fmt.Errorf("restore %s: a link leads out of the backup", l.Dest)
		}
		if err := os.Symlink(filepath.Join(home, filepath.FromSlash(l.To)), at); err != nil {
			return nil, err
		}
	}
	hold := restorehold.Info{RestoredAt: time.Now(), BackupTime: m.Time, Host: m.Host, Snapshot: snap.ID}
	if err := restorehold.Write(filepath.Join(tree, tclaudeDir, "data"), hold); err != nil {
		return nil, fmt.Errorf("write the hold: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	say("Moving everything into place")
	if err := moveIntoPlace(home, tree, m, report); err != nil {
		return nil, err
	}
	report.MissingFolders = missingFolders(folders, change.paths)
	report.BrokenLinks = brokenLinks(home, m)
	return report, nil
}

// ignoresCase reports whether dir is on a disk where names that differ only
// in case are the same file, as on most Macs. A variable for tests.
var ignoresCase = func(dir string) (bool, error) {
	probe, err := os.CreateTemp(dir, ".tclaude-case-*-a")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(probe.Name()) }()
	_ = probe.Close()
	_, err = os.Lstat(filepath.Join(dir, strings.ToUpper(filepath.Base(probe.Name()))))
	return err == nil, nil
}

// seemsToIgnoreCase answers the same without writing, from how the folder's
// own name reads. It can miss such a disk; the restore itself does not.
func seemsToIgnoreCase(dir string) (bool, error) {
	here, err := os.Stat(dir)
	if err != nil {
		return false, nil
	}
	base := filepath.Base(dir)
	other := strings.ToUpper(base)
	if other == base {
		other = strings.ToLower(base)
	}
	there, err := os.Stat(filepath.Join(filepath.Dir(dir), other))
	return err == nil && other != base && os.SameFile(here, there), nil
}

// refuseClashes fails when the backup holds names that such a disk cannot
// keep apart: one of the two files would silently replace the other.
func refuseClashes(ctx context.Context, store Store, snapshot string) error {
	seen := map[string]string{}
	var clashes []string
	fold := cases.Fold()
	err := store.List(ctx, snapshot, func(name string) {
		key := fold.String(norm.NFC.String(name))
		if other, ok := seen[key]; ok && other != name {
			// Below two such folders everything clashes; the folders say it.
			if path.Dir(other) == path.Dir(name) {
				clashes = append(clashes, other+" and "+name)
			}
			return
		}
		seen[key] = name
	})
	if err != nil {
		return err
	}
	if len(clashes) == 0 {
		return nil
	}
	slices.Sort(clashes)
	more := ""
	if len(clashes) > 10 {
		more = fmt.Sprintf(" and %d more", len(clashes)-10)
		clashes = clashes[:10]
	}
	return fmt.Errorf("this disk does not tell upper from lower case, and the backup has names that differ only in that: %s%s. Restore onto a case-sensitive volume with --home",
		strings.Join(clashes, "; "), more)
}

// destinations are the places a restore fills, outermost only, with
// ~/.tclaude last.
func (m Manifest) destinations() []string {
	var all []string
	for _, r := range m.Roots {
		all = append(all, path.Clean(r.Dest))
	}
	for _, d := range m.Databases {
		all = append(all, path.Clean(d))
	}
	for _, l := range m.Links {
		all = append(all, path.Clean(l.Dest))
	}
	all = uniq(all)
	outer := slices.DeleteFunc(slices.Clone(all), func(d string) bool {
		return slices.ContainsFunc(all, func(o string) bool { return strings.HasPrefix(d, o+"/") })
	})
	return append(slices.DeleteFunc(outer, func(d string) bool { return d == tclaudeDir }), tclaudeDir)
}

const (
	restorePrefix = ".tclaude-restore-"
	// restoreLock is held while a restore works in its folder, and
	// restoreMoves lists, from just before the first move, what goes where.
	restoreLock  = "lock"
	restoreMoves = "moves.json"
	setAside     = "interrupted-restore-"
)

// earlierRestores clears up after restores that were killed. One that was
// still unpacking leaves only its own copy, which is removed. One that was
// moving things into place is taken back, and what it had put there is kept,
// because somebody may have used it since.
func earlierRestores(home string, preview bool) ([]string, error) {
	dirs, err := filepath.Glob(filepath.Join(escapeGlob(home), restorePrefix+"*"))
	if err != nil || preview {
		return nil, err
	}
	var kept []string
	for _, dir := range dirs {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			continue
		}
		lock := flock.New(filepath.Join(dir, restoreLock))
		if free, err := lock.TryLock(); err != nil {
			return kept, err
		} else if !free {
			return kept, errors.New("another restore is running")
		}
		_ = lock.Unlock()
		raw, err := os.ReadFile(filepath.Join(dir, restoreMoves))
		if errors.Is(err, os.ErrNotExist) {
			if err := os.RemoveAll(dir); err != nil {
				return kept, err
			}
			continue
		} else if err != nil {
			return kept, err
		}
		// ~/.tclaude goes last: with it in place, that restore was complete.
		if _, err := os.Lstat(filepath.Join(dir, "home", tclaudeDir)); errors.Is(err, os.ErrNotExist) {
			if err := os.RemoveAll(dir); err != nil {
				return kept, err
			}
			continue
		}
		var dests []string
		if err := json.Unmarshal(raw, &dests); err != nil {
			return kept, fmt.Errorf("an earlier restore was interrupted, and its record %s cannot be read: %w", filepath.Join(dir, restoreMoves), err)
		}
		for _, dest := range dests {
			if !filepath.IsLocal(filepath.FromSlash(dest)) {
				return kept, fmt.Errorf("%s names %q", filepath.Join(dir, restoreMoves), dest)
			}
			from, to := filepath.Join(home, filepath.FromSlash(dest)), filepath.Join(dir, "home", filepath.FromSlash(dest))
			if _, err := os.Lstat(to); err == nil {
				continue // It had not been moved yet.
			}
			if _, err := os.Lstat(from); err != nil {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return kept, err
			}
			if err := os.Rename(from, to); err != nil {
				return kept, fmt.Errorf("take back an interrupted restore: %w", err)
			}
		}
		aside := filepath.Join(home, setAside+time.Now().Format("20060102-150405"))
		if err := os.Rename(dir, aside); err != nil {
			return kept, err
		}
		kept = append(kept, aside)
	}
	return kept, nil
}

// refuseUsedHome fails when the home folder already holds something the
// restore would fill.
func refuseUsedHome(ctx context.Context, home string, m Manifest) error {
	var taken []string
	for _, dest := range m.destinations() {
		if dest == tclaudeDir {
			continue
		}
		if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(dest))); err == nil {
			taken = append(taken, "~/"+dest)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if len(taken) > 0 {
		return fmt.Errorf("a restore needs an empty home folder, and %s already has: %s. Restore before you set up tclaude or log in to a harness, or move these away", home, strings.Join(taken, ", "))
	}
	return unusedTclaude(ctx, home)
}

// unusedTclaude accepts a missing ~/.tclaude, or one that has never had an
// agent: running tclaude at all creates it.
func unusedTclaude(ctx context.Context, home string) error {
	dir := filepath.Join(home, tclaudeDir)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lockFile := filepath.Join(dir, "data", "agentd.lock")
	if _, err := os.Stat(lockFile); err == nil {
		lock := flock.New(lockFile)
		ok, err := lock.TryLock()
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("agentd is running on %s; stop it first", dir)
		}
		_ = lock.Unlock()
	}
	database := filepath.Join(home, filepath.FromSlash(mainDatabase))
	if _, err := os.Stat(database); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	d, err := openReadOnly(database)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	var used bool
	err = d.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agents) OR EXISTS(SELECT 1 FROM agent_groups)").Scan(&used)
	if err != nil {
		return fmt.Errorf("%s holds a database that cannot be read, so it is left alone: %w", dir, err)
	}
	if used {
		return fmt.Errorf("a restore needs an empty home folder, and %s already has agents or groups", dir)
	}
	return nil
}

func unpack(ctx context.Context, store Store, snapshot string, m Manifest, work string, change *remapper, report *RestoreReport) error {
	tree := change.tree
	var inPlace []string
	var moved []Root
	for _, r := range m.Roots {
		if r.Source == filepath.Join(m.Home, filepath.FromSlash(r.Dest)) {
			inPlace = append(inPlace, r.Dest)
		} else {
			moved = append(moved, r)
		}
	}
	if err := store.Restore(ctx, snapshot, "", inPlace, tree); err != nil {
		return err
	}
	// The outer folders first, so that one inside another finds its place.
	slices.SortFunc(moved, func(a, b Root) int { return strings.Compare(a.Dest, b.Dest) })
	for i, r := range moved {
		// pi's session folder may be named although it is inside pi's folder.
		if slices.ContainsFunc(moved, func(outer Root) bool {
			rel, ok := inside(filepath.FromSlash(outer.Dest), filepath.FromSlash(r.Dest))
			return ok && filepath.Join(outer.Source, filepath.FromSlash(rel)) == r.Source
		}) {
			continue
		}
		out := filepath.Join(work, fmt.Sprintf("moved-%d", i))
		base := filepath.Base(r.Source)
		if err := store.Restore(ctx, snapshot, filepath.Dir(r.Source), []string{base}, out); err != nil {
			return err
		}
		target := filepath.Join(tree, filepath.FromSlash(r.Dest))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if !change.own(target) {
			return fmt.Errorf("restore %s: a link leads out of the backup", r.Dest)
		}
		// An outer folder may have the link that led to this one.
		if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(target); err != nil {
				return err
			}
		}
		if err := os.Rename(filepath.Join(out, base), target); err != nil {
			return fmt.Errorf("restore %s: %w", r.Dest, err)
		}
		report.RestoredAsFolders = append(report.RestoredAsFolders, r)
	}
	return nil
}

// placeDatabases moves the consistent copies from the stage to where they
// belong, and checks them.
func placeDatabases(ctx context.Context, m Manifest, change *remapper) error {
	tree := change.tree
	if !slices.Contains(m.Databases, mainDatabase) {
		return errors.New("the backup has no tclaude database")
	}
	stage := filepath.Join(tree, filepath.FromSlash(stageDir))
	for _, dest := range m.Databases {
		from := filepath.Join(stage, filepath.FromSlash(dest))
		check := "quick_check"
		if dest == mainDatabase {
			check = "integrity_check"
		}
		if err := checkDatabase(ctx, from, check); err != nil {
			return fmt.Errorf("%s in the backup: %w", dest, err)
		}
		to := filepath.Join(tree, filepath.FromSlash(dest))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if !change.own(to) {
			return fmt.Errorf("%s in the backup: a link leads out of it", dest)
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return os.RemoveAll(stage)
}

// settle makes the unpacked files this machine's: the old one's folders are
// replaced, and every session is marked as ended, because its pane and process
// id belong to the old machine, and here an id may be anybody's. It returns
// the folders that agents and groups work in, as the old machine had them.
func settle(ctx context.Context, change *remapper, report *RestoreReport) ([]WorkFolder, error) {
	d, err := openReadWrite(change.in(mainDatabase))
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	var version int
	if err := d.QueryRowContext(ctx, "SELECT version FROM schema_version").Scan(&version); err != nil {
		return nil, fmt.Errorf("read the database's version: %w", err)
	}
	if version > db.SchemaVersion() {
		return nil, fmt.Errorf("the backup was made by a newer tclaude (%s, database version %d; this one reads up to %d). Update tclaude first",
			report.Manifest.Tclaude, version, db.SchemaVersion())
	}
	folders := report.Manifest.Folders
	if len(folders) == 0 {
		names, err := workFolders(ctx, d)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			folders = append(folders, WorkFolder{Path: name})
		}
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var known []string
	for _, c := range [][2]string{
		{"sessions", "cwd"}, {"conv_index", "project_path"}, {"agent_workspace", "cwd"},
		{"agent_workdir", "dir"}, {"agent_groups", "default_cwd"}, {"ask_threads", "cwd"},
	} {
		_, err := rewriteColumn(ctx, tx, c[0], c[1], func(s string) (string, bool) {
			known = append(known, s)
			return s, false
		})
		if err != nil {
			return nil, err
		}
	}
	if err := change.addRoots(known); err != nil {
		return nil, err
	}
	if err := change.files(ctx, uniq(known)); err != nil {
		return nil, err
	}
	if err := change.mainDatabase(ctx, tx); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sessions SET status = 'exited', pid = 0 WHERE status <> 'exited' OR pid <> 0"); err != nil {
		return nil, fmt.Errorf("mark the old machine's sessions as ended: %w", err)
	}
	if err := tx.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM agents WHERE retired_at IS NULL), (SELECT count(*) FROM agent_groups)").
		Scan(&report.Agents, &report.Groups); err != nil {
		return nil, err
	}
	if report.OpenRuns, err = openRuns(ctx, tx); err != nil {
		return nil, err
	}
	return folders, tx.Commit()
}

// openRuns lists the process runs that go on after the hold is released. A
// restore does not change the folders in them.
func openRuns(ctx context.Context, tx *sql.Tx) ([]string, error) {
	if ok, err := hasColumn(ctx, tx, "process_runs", "template_ref"); err != nil || !ok {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id, template_ref FROM process_runs WHERE status NOT IN (?, ?, ?) ORDER BY id",
		db.ProcessRunStatusCompleted, db.ProcessRunStatusFailed, db.ProcessRunStatusCanceled)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var runs []string
	for rows.Next() {
		var id, ref string
		if err := rows.Scan(&id, &ref); err != nil {
			return nil, err
		}
		name, _, _ := strings.Cut(ref, "@")
		runs = append(runs, id+" ("+name+")")
	}
	return runs, rows.Err()
}

// moveIntoPlace moves the finished tree into the home folder, ~/.tclaude
// last. A failure moves back what was moved.
func moveIntoPlace(home, tree string, m Manifest, report *RestoreReport) (err error) {
	type move struct{ from, to string }
	var done []move
	rename := func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		done = append(done, move{from, to})
		return nil
	}
	defer func() {
		if err == nil {
			return
		}
		for _, mv := range slices.Backward(done) {
			err = errors.Join(err, os.Rename(mv.to, mv.from))
		}
	}()
	raw, err := json.Marshal(m.destinations())
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(filepath.Dir(tree), restoreMoves), raw); err != nil {
		return err
	}
	for _, dest := range m.destinations() {
		from, to := filepath.Join(tree, filepath.FromSlash(dest)), filepath.Join(home, filepath.FromSlash(dest))
		if _, err := os.Lstat(from); errors.Is(err, os.ErrNotExist) {
			continue // It vanished while the backup ran.
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if _, err := os.Lstat(to); err == nil {
			if dest != tclaudeDir {
				return fmt.Errorf("%s appeared while restoring", to)
			}
			aside := fmt.Sprintf("%s.before-restore-%s", to, time.Now().Format("20060102-150405"))
			if err := rename(to, aside); err != nil {
				return err
			}
			report.SetAside = aside
		}
		if err := rename(from, to); err != nil {
			return err
		}
	}
	return nil
}

// brokenLinks lists links in the restored folders that lead nowhere here. The
// per-agent folders of sandboxed pi agents are rebuilt at each launch.
func brokenLinks(home string, m Manifest) []string {
	var broken []string
	for _, dest := range m.destinations() {
		_ = filepath.WalkDir(filepath.Join(home, filepath.FromSlash(dest)), func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // A list for the operator, as far as it can be read.
			}
			if d.IsDir() && (d.Name() == "pi-agent" || d.Name() == "pi-walled-agents") {
				return filepath.SkipDir
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if _, err := os.Stat(file); err != nil {
					broken = append(broken, file)
				}
			}
			return nil
		})
	}
	return broken
}
