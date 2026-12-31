package fleetbackup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/common/configbundle"
)

// The Git form is a second, readable kind of backup: an ordinary local Git
// repository with one commit for each pass that found a change. Nothing in it
// is encrypted.

const (
	gitReadme   = "README.md"
	gitManifest = "manifest.json"
	gitDatabase = "database"
)

const gitReadmeText = `# tclaude backup

Written by tclaude, one commit for each pass that found a change. Do not edit
it: the next pass puts it back.

**This is not encrypted.** Messages between agents and with you, task boards
and settings are readable by anyone who can read this repository, and they stay
in its history.

- database/schema.sql and database/tables: tclaude's database, one JSON object
  a line. Caches and columns that hold secrets are left out.
- manifest.json: which machine it came from, and where its working folders are
  from.

Restore it with: tclaude backup restore --git FOLDER
`

// GitResult says what a pass over the Git form did.
type GitResult struct {
	Commit string // The one it is at, whether or not anything had changed.
	Files  int
	Bytes  int64
	// Credentials counts text that looks like a credential, by kind.
	Credentials map[string]int
}

// gitRepository is a folder that only backups write to.
type gitRepository struct{ dir string }

// gitMark is a setting in the repository's own .git/config that says that
// tclaude made it, or found it empty: nothing in it is anybody else's.
const gitMark = "tclaude.backup"

// openGitRepository creates the repository, or accepts one with gitMark, or
// one that has nothing in it.
func openGitRepository(ctx context.Context, dir string) (*gitRepository, error) {
	r := &gitRepository{dir: dir}
	// A new repository is made on the side, so that it is never seen without
	// its mark.
	fresh := &gitRepository{dir: filepath.Join(dir, ".tclaude-new")}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	refused := fmt.Errorf("%s has something in it that is not a tclaude backup; choose an empty or a new folder", dir)
	if len(entries) == 1 && entries[0].Name() == filepath.Base(fresh.dir) {
		// Left by a pass that was killed here: it holds a new .git at most.
		left, err := os.ReadDir(fresh.dir)
		if err != nil || len(left) > 1 || len(left) == 1 && left[0].Name() != ".git" {
			return nil, refused
		}
		if err := os.RemoveAll(fresh.dir); err != nil {
			return nil, err
		}
		entries = nil
	}
	if len(entries) == 0 {
		if err := os.MkdirAll(fresh.dir, 0o700); err != nil {
			return nil, err
		}
		if _, err := fresh.git(ctx, "init", "-q", "-b", "main"); err != nil {
			return nil, err
		}
		if _, err := fresh.git(ctx, "config", "--local", gitMark, "true"); err != nil {
			return nil, err
		}
		// Git does not do it here, and never writes HEAD again.
		for _, name := range []string{"config", "HEAD"} {
			if err := syncFile(filepath.Join(fresh.dir, ".git", name)); err != nil {
				return nil, err
			}
		}
		if err := os.Rename(filepath.Join(fresh.dir, ".git"), filepath.Join(dir, ".git")); err != nil {
			return nil, err
		}
		return r, os.Remove(fresh.dir)
	} else if info, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !info.IsDir() {
		return nil, refused
	} else if mark, err := r.git(ctx, "config", "--local", "--default", "", "--get", gitMark); err != nil {
		return nil, fmt.Errorf("%w (%w)", refused, err)
	} else if mark == "true" {
		_ = os.Remove(fresh.dir) // Empty, or not ours.
		return r, r.removeStaleLocks()
	} else if refs, err := r.git(ctx, "for-each-ref"); err != nil || refs != "" || len(entries) > 1 {
		return nil, refused
	}
	if _, err := r.git(ctx, "config", "--local", gitMark, "true"); err != nil {
		return nil, err
	}
	return r, errors.Join(syncFile(filepath.Join(dir, ".git", "config")), syncFile(filepath.Join(dir, ".git", "HEAD")))
}

// syncFile makes sure that a file is on the disk.
func syncFile(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// removeStaleLocks removes the lock files of a Git that was killed, which
// would make every later pass fail. The pass has the lock (passlock.go) and
// the repository is tclaude's own, so none of them is in use.
func (r *gitRepository) removeStaleLocks() error {
	return filepath.WalkDir(filepath.Join(r.dir, ".git"), func(file string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case d.IsDir() && filepath.Base(filepath.Dir(file)) == "objects" && len(d.Name()) == 2:
			return filepath.SkipDir // Thousands of objects, and never a lock.
		case d.Type().IsRegular() && strings.HasSuffix(d.Name(), ".lock"):
			return os.Remove(file)
		}
		return nil
	})
}

func readGitManifest(dir string) (Manifest, error) {
	var m Manifest
	raw, err := os.ReadFile(filepath.Join(dir, gitManifest))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("read %s: %w", gitManifest, err)
	}
	if m.Version != manifestVersion {
		return m, fmt.Errorf("the backup has format %d and this tclaude reads format %d", m.Version, manifestVersion)
	}
	return m, nil
}

// git runs one command in the repository, without the operator's hooks,
// filters, signing and identity.
func (r *gitRepository) git(ctx context.Context, args ...string) (string, error) {
	base := []string{
		// Named outright, or Git would look for a repository further up.
		"-C", r.dir, "--git-dir=" + filepath.Join(r.dir, ".git"), "--work-tree=" + r.dir,
		"-c", "core.hooksPath=/dev/null", "-c", "core.attributesFile=/dev/null", "-c", "core.excludesFile=/dev/null",
		"-c", "core.autocrlf=false", "-c", "commit.gpgSign=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
		// Or a power cut soon after a commit could leave it empty, and every
		// later pass would fail on it.
		"-c", "core.fsync=all",
		"-c", "user.name=tclaude", "-c", "user.email=tclaude@localhost",
	}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Env = gitEnviron()
	holdPassLock(ctx, cmd)
	// Killed outright, it would leave its lock files.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("git is not installed")
		}
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, HideLogins(firstLine(problem.String())))
	}
	return strings.TrimSpace(out.String()), nil
}

// gitEnviron is this process's environment without what would point Git at
// another repository.
func gitEnviron() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "GIT_SSH")
	})
	return append(env, "GIT_TERMINAL_PROMPT=0")
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// RunGit brings the readable copy up to date and records how it went.
func RunGit(ctx context.Context, cfg config.BackupGitConfig) (State, error) {
	return record(ctx, GitForm, cfg.Repository, func(ctx context.Context, start time.Time, last *State) (State, error) {
		home, err := operatorHome()
		if err != nil {
			return State{}, err
		}
		if cfg.Repository == "" {
			return State{}, errors.New("no Git repository is set (backup.git.repository)")
		}
		live := Root{Dest: mainDatabase, Source: filepath.Join(home, filepath.FromSlash(mainDatabase))}
		if _, err := os.Stat(live.Source); err != nil {
			return State{}, fmt.Errorf("no tclaude database in %s: %w", home, err)
		}
		dir := config.ExpandHome(cfg.Repository, home)
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		if _, in := inside(filepath.Join(home, tclaudeDir), dir); in || !filepath.IsAbs(dir) {
			return State{}, fmt.Errorf("the Git repository %s must be a local folder outside ~/.tclaude", cfg.Repository)
		}
		repo, err := openGitRepository(ctx, dir)
		if err != nil {
			return State{}, err
		}
		stage := filepath.Join(home, filepath.FromSlash(stateDir), "git-stage")
		if err := os.RemoveAll(stage); err != nil {
			return State{}, err
		}
		defer func() { _ = os.RemoveAll(stage) }()
		if err := roomFor(filepath.Dir(stage), []Root{live}); err != nil {
			return State{}, err
		}
		database := filepath.Join(stage, "db.sqlite")
		if err := copyDatabase(ctx, live.Source, database); err != nil {
			return State{}, err
		}
		m, err := newManifest(home)
		if err != nil {
			return State{}, err
		}
		m.Roots = []Root{{Dest: tclaudeDir, Source: filepath.Join(home, tclaudeDir)}}
		m.Databases = []string{mainDatabase}
		if m.Folders, err = foldersIn(ctx, database); err != nil {
			return State{}, err
		}
		// The counts hold for the files of one commit. After a pass that did
		// not get to the end, all files are read again.
		head, err := repo.git(ctx, "rev-parse", "-q", "--verify", "HEAD")
		if err != nil {
			head = "" // No commit yet.
		}
		changed, err := repo.git(ctx, "status", "--porcelain")
		if err != nil {
			return State{}, err
		}
		if head == "" || head != last.Counted || changed != "" {
			last.Credentials, last.Counted = nil, ""
		}
		if last.Credentials == nil { // Also what a count of nothing is saved as.
			last.Credentials = map[string]map[string]int{}
		}
		reportPhase(ctx, "exporting")
		res, err := repo.writeGitForm(ctx, database, m, last.Credentials, last.Counted == "")
		if err != nil {
			last.Counted = ""
			return State{}, err
		}
		last.Counted = res.Commit
		if n := total(res.Credentials); n > 0 {
			last.Warnings = []string{fmt.Sprintf("%d places in the readable copy look like a credential (%s)", n, kindList(res.Credentials))}
		} else {
			last.Warnings = nil
		}
		// Each commit holds whole changed files until Git packs them.
		if start.Sub(last.LastPrune) >= pruneEvery {
			if _, err := repo.git(ctx, "gc", "-q"); err != nil {
				last.Warnings = append(last.Warnings, err.Error())
			} else {
				last.LastPrune = start
			}
		}
		if cfg.Push {
			reportPhase(ctx, "pushing")
			if _, err := repo.git(ctx, "push", "-q", "origin", "HEAD"); err != nil {
				return State{}, fmt.Errorf("the copy in %s is up to date, but was not pushed: %w", dir, err)
			}
		}
		state := State{
			pushed: cfg.Push, Snapshot: res.Commit, Files: int64(res.Files), Bytes: res.Bytes, Warnings: last.Warnings,
			LastPrune: last.LastPrune, Credentials: last.Credentials, Counted: last.Counted,
		}
		return state, nil
	})
}

func total(kinds map[string]int) int {
	n := 0
	for _, k := range kinds {
		n += k
	}
	return n
}

func kindList(kinds map[string]int) string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		out = append(out, fmt.Sprintf("%s: %d", k, kinds[k]))
	}
	return strings.Join(out, ", ")
}

// OpenGitForm is a readable copy to restore from: the folder itself, or a
// clone of it. It only answers what a restore asks.
func OpenGitForm(dir string) (Store, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if _, err := readGitManifest(dir); err != nil {
		return nil, fmt.Errorf("%s is not a readable tclaude backup: %w", dir, err)
	}
	return gitStore{Store: Unavailable(errors.New("a readable copy can only be restored")), repo: &gitRepository{dir: dir}}, nil
}

type gitStore struct {
	Store
	repo *gitRepository
}

func (g gitStore) Snapshots(ctx context.Context, _ string) ([]Snapshot, error) {
	m, err := readGitManifest(g.repo.dir)
	if err != nil {
		return nil, err
	}
	out, err := g.repo.git(ctx, "log", "--reverse", "--format=%H %cI")
	if err != nil {
		return nil, err
	}
	var snaps []Snapshot
	for line := range strings.Lines(out) {
		id, when, _ := strings.Cut(strings.TrimSpace(line), " ")
		t, err := time.Parse(time.RFC3339, when)
		if err != nil {
			return nil, err
		}
		snaps = append(snaps, Snapshot{ID: id, Time: t, Hostname: m.Host, Tags: []string{Tag}})
	}
	return snaps, nil
}

func (g gitStore) Dump(ctx context.Context, id, name string) ([]byte, error) {
	if name != stageDir+"/"+manifestName {
		return nil, errors.New("no such file: " + name)
	}
	out, err := g.repo.git(ctx, "show", id+":"+gitManifest)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		return nil, err
	}
	when, err := g.repo.git(ctx, "show", "-s", "--format=%cI", id)
	if err != nil {
		return nil, err
	}
	if m.Time, err = time.Parse(time.RFC3339, when); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}

// List has nothing to say: a restore makes one file, the database.
func (g gitStore) List(context.Context, string, func(string)) error { return nil }

// Restore builds the database where an encrypted backup would have it.
func (g gitStore) Restore(ctx context.Context, id, _ string, _ []string, target string) error {
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	files, err := os.MkdirTemp(filepath.Dir(target), "git-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(files) }()
	packed := filepath.Join(files, "files.tar")
	if _, err := g.repo.git(ctx, "archive", "--format=tar", "-o", packed, id, gitDatabase); err != nil {
		return err
	}
	if err := untar(packed, files); err != nil {
		return err
	}
	return loadText(ctx, filepath.Join(files, gitDatabase), filepath.Join(target, filepath.FromSlash(stageDir), filepath.FromSlash(mainDatabase)))
}

func untar(packed, dir string) error {
	f, err := os.Open(packed)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	in := tar.NewReader(f)
	for {
		h, err := in.Next()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if !filepath.IsLocal(h.Name) {
			return fmt.Errorf("the backup names %q", h.Name)
		}
		file := filepath.Join(dir, h.Name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
}

// syncer writes files into the repository and removes those of the last pass
// that are gone.
type syncer struct {
	dir     string
	written map[string]bool
	result  *GitResult
	// credentials counts what looks like one in each file, kept between
	// passes so that only changed files are read for it.
	credentials map[string]map[string]int
	countAll    bool
}

// put writes one file, unless it is the same already.
func (s *syncer) put(name string, content []byte) error {
	file := filepath.Join(s.dir, filepath.FromSlash(name))
	s.written[name] = true
	s.result.Files++
	s.result.Bytes += int64(len(content))
	old, err := os.ReadFile(file)
	same := err == nil && bytes.Equal(old, content)
	if !same || s.countAll {
		delete(s.credentials, name)
		if kinds := configbundle.CredentialKinds(string(content)); len(kinds) > 0 {
			s.credentials[name] = kinds
		}
	}
	if same {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, content, 0o600)
}

func (s *syncer) removeOthers(below string) error {
	top := filepath.Join(s.dir, below)
	return filepath.WalkDir(top, func(file string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil || d.IsDir() {
			return err
		}
		if name, ok := inside(s.dir, file); ok && !s.written[name] {
			return os.Remove(file)
		}
		return nil
	})
}

// commit records the pass, if anything had changed, and returns the commit
// that the files are now at.
func (r *gitRepository) commit(ctx context.Context, m Manifest, when time.Time) (string, error) {
	if _, err := r.git(ctx, "add", "-A", "--", gitReadme, gitManifest, gitDatabase); err != nil {
		return "", err
	}
	changed, err := r.git(ctx, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", err
	}
	if changed == "" {
		return r.git(ctx, "rev-parse", "HEAD")
	}
	if _, err := r.git(ctx, "commit", "-q", "-m", "Backup of "+m.Host+", "+when.Format("2006-01-02 15:04")); err != nil {
		return "", err
	}
	return r.git(ctx, "rev-parse", "HEAD")
}

// writeGitForm brings the repository up to date with a database that nobody
// writes to, and commits.
func (r *gitRepository) writeGitForm(ctx context.Context, database string, m Manifest, credentials map[string]map[string]int, countAll bool) (GitResult, error) {
	var res GitResult
	d, err := openReadOnly(database)
	if err != nil {
		return res, err
	}
	defer func() { _ = d.Close() }()
	s := &syncer{dir: r.dir, written: map[string]bool{}, result: &res, credentials: credentials, countAll: countAll}
	when := m.Time
	m.Time = time.Time{} // The commit has it; here it would change every time.
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return res, err
	}
	if err := s.put(gitManifest, append(raw, '\n')); err != nil {
		return res, err
	}
	if err := s.put(gitReadme, []byte(gitReadmeText)); err != nil {
		return res, err
	}
	err = dumpText(ctx, d, func(name string, content []byte) error { return s.put(gitDatabase+"/"+name, content) })
	if err != nil {
		return res, err
	}
	if err := s.removeOthers(gitDatabase); err != nil {
		return res, err
	}
	res.Credentials = map[string]int{}
	for name, kinds := range credentials {
		if !s.written[name] {
			delete(credentials, name)
			continue
		}
		for kind, n := range kinds {
			res.Credentials[kind] += n
		}
	}
	res.Commit, err = r.commit(ctx, m, when)
	return res, err
}
