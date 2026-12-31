package fleetbackup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/restorehold"
	"github.com/tofutools/tclaude/pkg/common/buildversion"
)

// Tag marks this program's full backups in a repository.
const Tag = "tclaude-fleet"

// pruneEvery is the time between freeing the space of forgotten backups,
// which rewrites parts of the repository.
const pruneEvery = 24 * time.Hour

// Manifest travels in each backup and says how to put it back.
type Manifest struct {
	Version   int       `json:"version"`
	Time      time.Time `json:"time"`
	Host      string    `json:"host"`
	Home      string    `json:"home"`
	Tclaude   string    `json:"tclaude"`
	Roots     []Root    `json:"roots"`
	Databases []string  `json:"databases"`
	// The rest is for a restore on another machine. A backup made by
	// scripts/backup, or before these fields existed, lacks them.

	// HomeLink is the home folder's name when that is a link to Home.
	HomeLink string `json:"home_link,omitempty"`
	User     string `json:"user,omitempty"`
	OS       string `json:"os,omitempty"`
	// Stores are the harnesses' directories.
	Stores []ManifestStore `json:"stores,omitempty"`
	// Links are more places in the home folder for the same roots.
	Links []Link `json:"links,omitempty"`
	// Folders are where agents and groups work.
	Folders []WorkFolder `json:"folders,omitempty"`
}

// ManifestStore is one harness directory in a backup.
type ManifestStore struct {
	Harness string `json:"harness"`
	// Dest is where it is in the backup, relative to the home folder, and
	// Default the place that names it among the harness's stores.
	Dest    string `json:"dest"`
	Default string `json:"default"`
}

const manifestVersion = 1

// State is this machine's record of its own backups.
type State struct {
	// Coverage is captured from this run's plan, never the current settings.
	harnesses []string
	extra     int
	pushed    bool
	// For is a digest of the repository's address. A new address starts a new
	// record: nothing has gone there yet.
	For string `json:"for,omitempty"`
	// Started is set while a pass runs. One that was killed leaves it, until
	// the next pass.
	Started      time.Time `json:"started,omitzero"`
	LastAttempt  time.Time `json:"last_attempt,omitzero"`
	LastSuccess  time.Time `json:"last_success,omitzero"`
	LastPrune    time.Time `json:"last_prune,omitzero"`
	FirstFailure time.Time `json:"first_failure,omitzero"`
	Failures     int       `json:"failures,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
	Notified     bool      `json:"notified,omitempty"`
	Snapshot     string    `json:"snapshot,omitempty"`
	Files        int64     `json:"files,omitempty"`
	Bytes        int64     `json:"bytes,omitempty"`
	Added        int64     `json:"added,omitempty"`
	Seconds      float64   `json:"seconds,omitempty"`
	Warnings     []string  `json:"warnings,omitempty"`
	// Credentials counts, for the Git form, what looks like one: file, kind.
	Credentials map[string]map[string]int `json:"credentials,omitempty"`
	// Counted is the commit that Credentials is about.
	Counted string `json:"counted,omitempty"`
}

// Kind is one of the two forms of backup. Each has its own switch, schedule
// and record.
type Kind string

const (
	Encrypted Kind = "state"
	GitForm   Kind = "git-state"
)

// ErrRunning is returned when another backup of this machine is running.
var ErrRunning = errors.New("another backup is running")

func statePath(home string, kind Kind) string {
	return filepath.Join(home, filepath.FromSlash(stateDir), string(kind)+".json")
}

// LoadState reads this machine's record of one kind; a missing one is empty.
func LoadState(kind Kind) (State, error) {
	home, err := operatorHome()
	if err != nil {
		return State{}, err
	}
	var s State
	raw, err := os.ReadFile(statePath(home, kind))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return State{}, err // Not the part that was read before the error.
	}
	return s, nil
}

// LoadStateFor is LoadState for the repository at address: empty when the
// record is about another one. Without an address any record counts.
func LoadStateFor(kind Kind, address string) (State, error) {
	s, err := LoadState(kind)
	if address != "" && s.For != "" && s.For != addressDigest(address) {
		return State{}, err
	}
	return s, err
}

func addressDigest(address string) string {
	sum := sha256.Sum256([]byte(address))
	return hex.EncodeToString(sum[:8])
}

// isConfigured is false for a pass by hand to another repository than the
// configured one, which must not pass for a scheduled one.
func isConfigured(kind Kind, address string) bool {
	cfg, err := config.Load()
	if err != nil {
		return true
	}
	b := cfg.BackupSettings()
	configured := b.Repository
	if kind == GitForm {
		configured = b.GitSettings().Repository
	}
	return configured == "" || configured == address
}

func saveState(home string, kind Kind, s State) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(statePath(home, kind), raw)
}

func writeFileAtomic(file string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".tmp-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// recordLock is held while a record is read and written again: the operator is
// told of failures while a pass may be running.
var recordLock sync.Mutex

// MarkNotified records that the operator was told about the failures.
func MarkNotified(kind Kind) error {
	recordLock.Lock()
	defer recordLock.Unlock()
	home, err := operatorHome()
	if err != nil {
		return err
	}
	s, err := LoadState(kind)
	if err != nil {
		return err
	}
	s.Notified = true
	return saveState(home, kind, s)
}

// Run takes one full encrypted backup and records how it went.
func Run(ctx context.Context, cfg config.BackupConfig, store Store) (State, error) {
	return record(ctx, Encrypted, cfg.Repository, func(ctx context.Context, start time.Time, last *State) (State, error) {
		res, warnings, err := backupOnce(ctx, cfg, store)
		if err != nil {
			return State{}, err
		}
		state := State{harnesses: res.harnesses, extra: res.extra, Snapshot: res.SnapshotID, Files: res.Files, Bytes: res.Bytes, Added: res.Added, LastPrune: last.LastPrune}
		reportPhase(ctx, "cleanup")
		// The backup itself is good; a failed cleanup only costs space.
		prune := start.Sub(last.LastPrune) >= pruneEvery
		host, _ := os.Hostname()
		if err := store.Forget(ctx, Tag, host, *cfg.Keep, prune); err != nil {
			warnings = append(warnings, "old backups were not removed: "+err.Error())
		} else if prune {
			state.LastPrune = start
		}
		state.Warnings = warnings
		return state, nil
	})
}

// record runs one pass, unless the machine is held or another pass is
// running, and keeps its result. What a pass that fails leaves in last is kept
// too.
func record(ctx context.Context, kind Kind, address string, pass func(ctx context.Context, start time.Time, last *State) (State, error)) (State, error) {
	// A held machine may share its repository with the old one, and has
	// nothing in it that the backup it came from has not.
	if err := restorehold.Check(); err != nil {
		return State{}, err
	}
	home, err := operatorHome()
	if err != nil {
		return State{}, err
	}
	if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(stateDir)), 0o700); err != nil {
		return State{}, err
	}
	ctx, unlock, err := lockPass(ctx, home)
	if err != nil {
		return State{}, err
	}
	defer unlock()

	last, err := LoadStateFor(kind, address)
	if err != nil {
		last = State{} // An unreadable record must not stop backups.
	}
	save := func(s State) error { return saveState(home, kind, s) }
	if !isConfigured(kind, address) {
		last, save = State{}, func(State) error { return nil }
	}
	last.For = addressDigest(address)
	start := time.Now()
	last.Started = start
	_ = save(last) // Only tells that it runs; the pass matters more.
	last.Started = time.Time{}
	state, err := pass(ctx, start, &last)
	remember(ctx, home, kind, address, start, state, err)
	recordLock.Lock()
	defer recordLock.Unlock()
	if err != nil {
		if now, err := LoadStateFor(kind, address); err == nil && now.Notified {
			last.Notified = true
		}
		last.LastAttempt = start
		if !errors.Is(ctx.Err(), context.Canceled) { // Reaching a time limit is a failure.
			last.Failures++
			last.LastError = hideLoginOf(address, HideLogins(err.Error()))
			if last.FirstFailure.IsZero() {
				last.FirstFailure = start
			}
		}
		return last, errors.Join(err, save(last))
	}
	state.For = last.For
	state.LastAttempt, state.LastSuccess = start, start
	state.Seconds = time.Since(start).Seconds()
	return state, save(state)
}

func backupOnce(ctx context.Context, cfg config.BackupConfig, store Store) (BackupResult, []string, error) {
	if err := store.Init(ctx); err != nil {
		return BackupResult{}, nil, err
	}
	plan, err := BuildPlan(cfg)
	if err != nil {
		return BackupResult{}, nil, err
	}
	stage := filepath.Join(plan.Home, filepath.FromSlash(stageDir))
	if err := os.RemoveAll(stage); err != nil {
		return BackupResult{}, nil, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return BackupResult{}, nil, err
	}
	if err := roomFor(stage, plan.Databases); err != nil {
		return BackupResult{}, nil, err
	}
	manifest, err := newManifest(plan.Home)
	if err != nil {
		return BackupResult{}, nil, err
	}
	manifest.Roots, manifest.Stores, manifest.Links = plan.Roots, plan.Stores, plan.Links
	for _, db := range plan.Databases {
		target := filepath.Join(stage, filepath.FromSlash(db.Dest))
		err := copyDatabase(ctx, db.Source, target)
		if err == nil && db.Dest != mainDatabase {
			err = emptyColumns(ctx, target, plan.Secrets)
		}
		if err != nil {
			if db.Dest == mainDatabase || ctx.Err() != nil {
				return BackupResult{}, nil, err
			}
			// A harness's own database must not cost the operator the rest. It
			// is left out rather than taken as it is, logins included.
			_ = os.Remove(target)
			plan.warnf("%v; it is not in this backup", err)
			excludeDatabase(plan, db.Source)
			continue
		}
		manifest.Databases = append(manifest.Databases, db.Dest)
		excludeDatabase(plan, db.Source)
	}
	if manifest.Folders, err = foldersIn(ctx, filepath.Join(stage, filepath.FromSlash(mainDatabase))); err != nil {
		plan.warnf("the agents' working folders are not described in the backup: %v", err)
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupResult{}, nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, manifestName), raw, 0o600); err != nil {
		return BackupResult{}, nil, err
	}
	req := BackupRequest{Dir: plan.Home, Excludes: plan.Excludes, Tag: Tag, Host: manifest.Host}
	for _, r := range plan.Roots {
		req.Paths = append(req.Paths, plan.argument(r))
	}
	reportPhase(ctx, "scanning")
	res, err := store.Backup(ctx, req)
	if err != nil {
		return BackupResult{}, nil, err
	}
	reportPhase(ctx, "verifying")
	// Read the manifest back: a snapshot without it cannot be restored.
	if _, err := readManifest(ctx, store, res.SnapshotID); err != nil {
		return BackupResult{}, nil, fmt.Errorf("the new backup %s cannot be read back: %w", res.SnapshotID, err)
	}
	if res.Incomplete {
		plan.warnf("%d files could not be read, such as: %s", len(res.Problems), firstOf(res.Problems))
	}
	for _, store := range plan.Stores {
		if !slices.Contains(res.harnesses, store.Harness) {
			res.harnesses = append(res.harnesses, store.Harness)
		}
	}
	res.extra = plan.extra
	return res, plan.Warnings, nil
}

// newManifest describes this machine.
func newManifest(home string) (Manifest, error) {
	host, err := os.Hostname()
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{
		Version: manifestVersion, Time: time.Now(), Host: host, Home: home,
		Tclaude: buildversion.AppVersion(), OS: runtime.GOOS,
	}
	if u, err := user.Current(); err == nil {
		m.User = u.Username
	}
	if link, err := os.UserHomeDir(); err == nil && filepath.Clean(link) != home {
		m.HomeLink = filepath.Clean(link)
	}
	return m, nil
}

func excludeDatabase(plan *Plan, file string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		plan.exclude(file+suffix, false)
	}
}

func foldersIn(ctx context.Context, database string) ([]WorkFolder, error) {
	d, err := openReadOnly(database)
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	folders, err := workFolders(ctx, d)
	if err != nil {
		return nil, err
	}
	return describeFolders(ctx, folders), nil
}

func readManifest(ctx context.Context, store Store, snapshot string) (Manifest, error) {
	var m Manifest
	raw, err := store.Dump(ctx, snapshot, stageDir+"/"+manifestName)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("read its manifest: %w", err)
	}
	if m.Version != manifestVersion {
		return m, fmt.Errorf("it has format %d and this tclaude reads format %d", m.Version, manifestVersion)
	}
	return m, nil
}

// argument is how a root is named to restic: relative to the home folder when
// it lies where it is restored to, so that a backup does not carry the name
// of this machine's home folder.
func (p *Plan) argument(r Root) string {
	if r.Source == filepath.Join(p.Home, filepath.FromSlash(r.Dest)) {
		return filepath.FromSlash(r.Dest)
	}
	return r.Source
}

func firstOf(list []string) string {
	if len(list) == 0 {
		return "unknown"
	}
	return list[0]
}

// Overdue says why the operator should hear about the backups, or "". It leaves
// the last error out: that can name the repository, and what this says also goes
// where a peer may read it.
func Overdue(every time.Duration, s State, now time.Time) string {
	limit := max(24*time.Hour, 2*every)
	switch {
	case s.Failures >= 3:
		return fmt.Sprintf("The last %d backups failed.", s.Failures)
	case s.Failures > 0 && s.LastSuccess.IsZero() && now.Sub(s.FirstFailure) > limit:
		return "No backup has worked yet."
	case !s.LastSuccess.IsZero() && now.Sub(s.LastSuccess) > limit:
		return fmt.Sprintf("The last good backup is from %s.", s.LastSuccess.Format("2006-01-02 15:04"))
	}
	return ""
}

// Unavailable is a store that could not be opened: a backup to it fails with
// err and is recorded like any other failure.
func Unavailable(err error) Store { return unavailable{err: err} }

type unavailable struct {
	Store
	err error
}

func (u unavailable) Init(context.Context) error { return u.err }
