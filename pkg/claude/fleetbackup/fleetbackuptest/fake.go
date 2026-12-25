// Package fleetbackuptest is a backup store in memory, for tests that are
// about tclaude rather than about restic.
package fleetbackuptest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/fleetbackup"
)

// IsolateHarnessDirs clears every variable that points a harness away from
// the home folder. A test that sets only HOME would otherwise back up the real
// conversations of whoever runs it.
func IsolateHarnessDirs(t testing.TB) {
	t.Helper()
	for _, name := range []string{
		"CLAUDE_CONFIG_DIR", "CODEX_HOME", "COPILOT_HOME", "GEMINI_CLI_HOME", "XDG_DATA_HOME",
		"XDG_CONFIG_HOME", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR",
	} {
		t.Setenv(name, "")
	}
}

type file struct {
	mode fs.FileMode
	data []byte
	link string
	time time.Time
}

type snapshot struct {
	fleetbackup.Snapshot
	files map[string]file
}

// Store keeps whole snapshots in memory.
type Store struct {
	mu        sync.Mutex
	snapshots []snapshot
	// AllowOutside lets a backup read folders outside its home folder.
	AllowOutside bool
	// EditManifest, when set, changes the manifest in a new backup, to make
	// it another machine's.
	EditManifest func(*fleetbackup.Manifest)
	// Err, when set, fails every call.
	Err error
	// Forgets counts applied retentions; Prunes those that freed space.
	Forgets, Prunes int
}

func (s *Store) Init(context.Context) error { return s.err() }

func (s *Store) err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Err
}

func (s *Store) Backup(_ context.Context, req fleetbackup.BackupRequest) (fleetbackup.BackupResult, error) {
	if err := s.err(); err != nil {
		return fleetbackup.BackupResult{}, err
	}
	filter := fleetbackup.NewFilter(req.Excludes)
	files := map[string]file{}
	for _, p := range req.Paths {
		source := p
		if !filepath.IsAbs(p) {
			source = filepath.Join(req.Dir, p)
		} else if !s.AllowOutside {
			return fleetbackup.BackupResult{}, fmt.Errorf("the test would back up %s, outside its home folder %s", p, req.Dir)
		}
		err := filepath.WalkDir(source, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if filter.Excluded(name) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			entry := file{mode: info.Mode(), time: info.ModTime()}
			switch {
			case info.Mode().IsRegular():
				if entry.data, err = os.ReadFile(name); err != nil {
					return err
				}
			case info.Mode()&fs.ModeSymlink != 0:
				if entry.link, err = os.Readlink(name); err != nil {
					return err
				}
			case !d.IsDir():
				return nil
			}
			rel, err := filepath.Rel(source, name)
			if err != nil {
				return err
			}
			files[path.Join("/", filepath.ToSlash(p), filepath.ToSlash(rel))] = entry
			return nil
		})
		if err != nil {
			return fleetbackup.BackupResult{}, err
		}
	}
	const manifest = "/.tclaude/data/backup-stage/manifest.json"
	if f, ok := files[manifest]; ok && s.EditManifest != nil {
		var m fleetbackup.Manifest
		if err := json.Unmarshal(f.data, &m); err != nil {
			return fleetbackup.BackupResult{}, err
		}
		s.EditManifest(&m)
		var err error
		if f.data, err = json.Marshal(m); err != nil {
			return fleetbackup.BackupResult{}, err
		}
		files[manifest] = f
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := snapshot{files: files}
	snap.ID = fmt.Sprintf("fake%04d", len(s.snapshots)+1)
	snap.Time, snap.Hostname, snap.Tags = time.Now(), req.Host, []string{req.Tag}
	s.snapshots = append(s.snapshots, snap)
	return fleetbackup.BackupResult{SnapshotID: snap.ID, Files: int64(len(files))}, nil
}

// AddFile puts a file, and the folders it is in, into the newest backup:
// names that the disk the test runs on may not be able to hold.
func (s *Store) AddFile(name, data string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files := s.snapshots[len(s.snapshots)-1].files
	name = path.Join("/", name)
	files[name] = file{mode: 0o600, data: []byte(data), time: time.Now()}
	for dir := path.Dir(name); dir != "/"; dir = path.Dir(dir) {
		if _, ok := files[dir]; !ok {
			files[dir] = file{mode: fs.ModeDir | 0o700, time: time.Now()}
		}
	}
}

func (s *Store) Snapshots(_ context.Context, tag string) ([]fleetbackup.Snapshot, error) {
	if err := s.err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []fleetbackup.Snapshot
	for _, snap := range s.snapshots {
		if slices.Contains(snap.Tags, tag) {
			out = append(out, snap.Snapshot)
		}
	}
	return out, nil
}

func (s *Store) Forget(_ context.Context, _, _ string, _ config.BackupKeepConfig, prune bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Forgets++
	if prune {
		s.Prunes++
	}
	return s.Err
}

func (s *Store) Check(context.Context, string) (string, error) {
	return "no errors were found\n", s.err()
}

func (s *Store) find(id string) (snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, snap := range s.snapshots {
		if snap.ID == id {
			return snap, s.Err
		}
	}
	return snapshot{}, errors.New("no such snapshot: " + id)
}

func (s *Store) List(_ context.Context, id string, fn func(string)) error {
	snap, err := s.find(id)
	if err != nil {
		return err
	}
	for name := range snap.files {
		fn(name)
	}
	return nil
}

func (s *Store) Dump(_ context.Context, id, name string) ([]byte, error) {
	snap, err := s.find(id)
	if err != nil {
		return nil, err
	}
	f, ok := snap.files[path.Join("/", name)]
	if !ok {
		return nil, errors.New("no such file: " + name)
	}
	return f.data, nil
}

func (s *Store) Restore(_ context.Context, id, folder string, include []string, target string) error {
	snap, err := s.find(id)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(snap.files))
	for name := range snap.files {
		names = append(names, name)
	}
	slices.Sort(names)
	under := func(dir, name string) (string, bool) {
		if dir = path.Join("/", dir); dir == "/" {
			return name, true
		}
		rest, ok := strings.CutPrefix(name, dir)
		return rest, ok && (rest == "" || rest[0] == '/')
	}
	for _, name := range names {
		rel, ok := under(folder, name)
		if !ok {
			continue
		}
		if len(include) > 0 && !slices.ContainsFunc(include, func(i string) bool { _, ok := under(i, rel); return ok }) {
			continue
		}
		f, out := snap.files[name], filepath.Join(target, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		switch {
		case f.mode.IsDir():
			err = os.MkdirAll(out, f.mode.Perm()|0o700)
		case f.link != "":
			err = os.Symlink(f.link, out)
		default:
			if err = os.WriteFile(out, f.data, f.mode.Perm()); err == nil {
				err = os.Chtimes(out, f.time, f.time)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
