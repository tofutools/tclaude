// Package fleetbackup backs up everything one machine knows about its agents
// and groups, and restores it on a new one. It copies the whole state (the
// database and the files beside it) rather than going agent by agent, so ids
// and links hold. Storage, encryption and retention are restic's.
package fleetbackup

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

const (
	// tclaudeDir is tclaude's own directory, relative to the home folder.
	tclaudeDir = ".tclaude"
	// stageDir holds the consistent database copies while a backup runs, each
	// under the path it is restored to, and the manifest.
	stageDir = ".tclaude/data/backup-stage"
	// stateDir holds this machine's own record of its backups.
	stateDir     = ".tclaude/data/backup"
	manifestName = "manifest.json"
	mainDatabase = ".tclaude/data/db.sqlite"
)

// Root is one file or directory that goes into a backup.
type Root struct {
	// Dest is where a restore puts it, relative to the home folder, with
	// forward slashes.
	Dest string `json:"dest"`
	// Source is its real path on this machine, links resolved.
	Source string `json:"source"`
}

// Link is a second place for what a root already holds: two harnesses may
// share a folder through links. A restore makes it a link to that root.
type Link struct {
	Dest string `json:"dest"`
	To   string `json:"to"`
}

// Plan is what one backup copies.
type Plan struct {
	Home string
	// Roots are what restic is given, the stage included (through .tclaude).
	Roots []Root
	// Links are more places for the same roots.
	Links []Link
	// Secrets are columns to empty in the copies of harness databases.
	Secrets []string
	// Stores are the harnesses' directories, whole or in part among Roots.
	Stores []ManifestStore
	// Databases are live SQLite files. Each is copied into the stage and its
	// live files are excluded.
	Databases []Root
	// Excludes are restic exclusion patterns.
	Excludes []string
	// Warnings say what could not be planned.
	Warnings []string

	// Extra folders added after discovering the harnesses.
	extra int

	outside []string // links to folders that are not backed up
}

// tclaudeExcludes are the parts of ~/.tclaude that are rebuilt, only mean
// something to the running daemon, or hold a harness's login.
var tclaudeExcludes = []string{
	"data/updates", "data/chat-files-there", "data/chat-files-on-the-way", "data/profiles", "data/knowledge", "data/pane-input-locks",
	"data/output.log*", "data/debug.log*",
	"data/agentd.lock", "data/db.sqlite*", "data/backup", "data/backup-by-hand", "data/one-shot",
	// A launch script may hold the daemon's environment, API keys included.
	"data/launch-scripts", "data/exit-launch", "data/spawn-readiness", "data/opencode-launch-handshakes",
	"data/claude-subscription.token", "data/.claude-subscription-*",
	"data/harness-operations/credential-backups", "db.sqlite*",
}

// tclaudeOwnAuth has a harness login's file name but is tclaude's own.
const tclaudeOwnAuth = ".tclaude/data/remote-access/auth.json"

// BuildPlan resolves what a backup of home copies.
func BuildPlan(cfg config.BackupConfig) (*Plan, error) {
	home, err := operatorHome()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(mainDatabase))); err != nil {
		return nil, fmt.Errorf("no tclaude database in %s: %w", home, err)
	}
	p := &Plan{Home: home, Excludes: []string{"*.sock"}}
	p.addRoot(tclaudeDir, filepath.Join(home, tclaudeDir))
	tclaudeReal := p.Roots[0].Source
	for _, rel := range tclaudeExcludes {
		p.exclude(filepath.Join(tclaudeReal, rel), true)
	}

	loginDirs := []string{tclaudeReal}
	var loginNames []string
	var databases []string
	dirs := map[string]string{} // by where a restore puts them
	for _, name := range harness.Names() {
		h, _ := harness.Get(name)
		if h == nil || h.Backup == nil {
			continue
		}
		loginNames = append(loginNames, h.Backup.LoginFiles...)
		p.Secrets = append(p.Secrets, h.Backup.SecretColumns...)
		for _, store := range h.Backup.Stores() {
			dir, err := filepath.EvalSymlinks(store.Dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				p.warnf("%s: %v", store.Dir, err)
				continue
			}
			loginDirs = append(loginDirs, dir, store.Dir)
			dest := p.destFor(store.Dir, store.Default)
			if other, ok := dirs[dest]; ok && other == dir {
				continue // The same folder by another name.
			} else if ok {
				// Whole, so that it can be used as it was.
				p.warnf("%s: a restore puts it in ~/%s-configured, as ~/%s is backed up too", store.Dir, dest, dest)
				dest += "-configured"
			}
			dirs[dest] = dir
			p.Stores = append(p.Stores, ManifestStore{Harness: name, Dest: dest, Default: store.Default})
			if len(store.Include) == 0 {
				p.addRoot(dest, store.Dir)
			}
			for _, rel := range store.Include {
				p.addRoot(path.Join(dest, rel), filepath.Join(store.Dir, rel))
			}
			for _, rel := range store.Exclude {
				p.exclude(filepath.Join(dir, rel), false)
			}
			for _, pattern := range store.Databases {
				matches, _ := filepath.Glob(filepath.Join(escapeGlob(dir), pattern))
				for _, m := range matches {
					databases = append(databases, m)
					p.Databases = append(p.Databases, Root{Dest: path.Join(dest, filepath.Base(m)), Source: m})
				}
			}
		}
	}
	scanned := slices.Clone(p.Roots)
	if err := p.addExtraFolders(cfg.ExtraFolders, loginDirs); err != nil {
		return nil, err
	}

	// Logins, by name, wherever a harness or tclaude keeps them, and where a
	// link in a harness's folder leads.
	for _, root := range scanned {
		loginDirs = append(loginDirs, root.Source)
	}
	loginNames = uniq(loginNames)
	for _, dir := range uniq(loginDirs) {
		for _, name := range loginNames {
			p.Excludes = append(p.Excludes, escapeGlob(dir)+"/**/"+name)
		}
	}
	p.Excludes = append(p.Excludes, "!"+escapeGlob(filepath.Join(tclaudeReal, strings.TrimPrefix(tclaudeOwnAuth, tclaudeDir+"/"))))

	// A live SQLite file must not be copied as it is, wherever it is found.
	p.Databases = append(p.Databases, Root{Dest: mainDatabase, Source: filepath.Join(tclaudeReal, "data", "db.sqlite")})
	for _, root := range scanned {
		for _, db := range p.findDatabases(root) {
			if !slices.Contains(databases, db.Source) {
				p.Databases = append(p.Databases, db)
			}
		}
	}
	if n := len(p.outside); n > 0 {
		p.warnf("%d links lead to folders that are not backed up, such as %s", n, p.outside[0])
	}
	if dest := p.ambiguous(); dest != "" {
		return nil, fmt.Errorf("two different things would be restored to ~/%s", dest)
	}
	// A repository inside a backed-up folder must not back up itself.
	if repo := localRepository(cfg.Repository); repo != "" {
		p.exclude(repo, false)
	}
	// A pattern that covers a whole root would quietly empty the backup.
	filter := NewFilter(p.Excludes)
	for _, r := range p.Roots {
		if filter.Excluded(r.Source) {
			return nil, fmt.Errorf("%s is both backed up and excluded", r.Source)
		}
	}
	return p, nil
}

func operatorHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(home)
}

func (p *Plan) warnf(format string, args ...any) {
	p.Warnings = append(p.Warnings, fmt.Sprintf(format, args...))
}

// destFor is where dir is restored: its own place when it is in the home
// folder, the harness's default place otherwise.
func (p *Plan) destFor(dir, def string) string {
	candidates := []string{dir}
	if real, err := filepath.EvalSymlinks(filepath.Dir(dir)); err == nil {
		candidates = append(candidates, filepath.Join(real, filepath.Base(dir)))
	}
	for _, c := range candidates {
		if rel, ok := inside(p.Home, c); ok {
			return rel
		}
	}
	return def
}

// inside returns file's slash-separated path relative to dir when it is
// strictly below it.
func inside(dir, file string) (string, bool) {
	rel, err := filepath.Rel(dir, file)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// ambiguous returns a destination that two different things would be restored
// to, which no restore could do.
func (p *Plan) ambiguous() string {
	seen := map[string]bool{}
	var dests []string
	for _, r := range slices.Concat(p.Roots, p.Databases) {
		dests = append(dests, r.Dest)
	}
	for _, l := range p.Links {
		dests = append(dests, l.Dest)
	}
	for _, dest := range dests {
		if seen[dest] {
			return dest
		}
		seen[dest] = true
	}
	return ""
}

// addRoot adds what is at file, following links, or nothing when it is
// missing. The first root for a destination wins.
func (p *Plan) addRoot(dest, file string) {
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		if _, lerr := os.Lstat(file); lerr == nil {
			p.warnf("%s is a link to something that cannot be read: %v", file, err)
		} else if !errors.Is(lerr, os.ErrNotExist) {
			p.warnf("%s: %v", file, lerr)
		}
		return
	}
	for _, r := range p.Roots {
		if r.Source == real {
			if r.Dest != dest {
				p.Links = append(p.Links, Link{Dest: dest, To: r.Dest})
			}
			return
		}
		if r.Dest == dest {
			p.warnf("%s is not backed up: %s already takes its place in a restore", file, r.Source)
			return
		}
	}
	p.Roots = append(p.Roots, Root{Dest: dest, Source: real})
}

// exclude adds one exact path, or a path whose last element may hold a glob.
func (p *Plan) exclude(file string, glob bool) {
	if glob {
		file = filepath.Join(escapeGlob(filepath.Dir(file)), filepath.Base(file))
	} else {
		file = escapeGlob(file)
	}
	p.Excludes = append(p.Excludes, file)
}

func (p *Plan) addExtraFolders(folders, loginDirs []string) error {
	for _, folder := range folders {
		real, err := filepath.EvalSymlinks(config.ExpandHome(folder, p.Home))
		if errors.Is(err, os.ErrNotExist) {
			p.warnf("extra folder %s does not exist", folder)
			continue
		} else if err != nil {
			return fmt.Errorf("extra folder %s: %w", folder, err)
		}
		rel, ok := inside(p.Home, real)
		if !ok {
			return fmt.Errorf("extra folder %s is not inside the home folder", folder)
		}
		if info, err := os.Stat(real); err != nil || !info.IsDir() {
			return fmt.Errorf("extra folder %s is not a folder", folder)
		}
		// One that holds or sits in a harness's directory would bring in what
		// was left out on purpose.
		for _, dir := range loginDirs {
			_, in := inside(dir, real)
			_, holds := inside(real, dir)
			if in || holds || dir == real {
				return fmt.Errorf("extra folder %s overlaps %s, which is backed up on its own terms", folder, dir)
			}
		}
		p.addRoot(rel, real)
		p.extra++
	}
	return nil
}

// findDatabases lists the live SQLite files under root that are backed up.
func (p *Plan) findDatabases(root Root) []Root {
	filter := NewFilter(p.Excludes)
	var found []Root
	err := filepath.WalkDir(root.Source, func(file string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			p.warnf("%s: %v", file, err)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if filter.Excluded(file) || file == filepath.Join(root.Source, "data", "backup-stage") && root.Dest == tclaudeDir {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 && root.Dest != tclaudeDir && !filter.Excluded(file) {
			p.noteLink(file)
		}
		ext := filepath.Ext(file)
		if !d.Type().IsRegular() || (ext != ".db" && ext != ".sqlite") || filter.Excluded(file) || !isSQLite(file) {
			return nil
		}
		dest := root.Dest
		if rel, ok := inside(root.Source, file); ok {
			dest = path.Join(dest, rel)
		}
		found = append(found, Root{Dest: dest, Source: file})
		return nil
	})
	if err != nil {
		p.warnf("%s: %v", root.Source, err)
	}
	return found
}

// noteLink remembers a link to a folder that no root holds.
func (p *Plan) noteLink(file string) {
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		return // Broken here too.
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return
	}
	for _, r := range p.Roots {
		if _, in := inside(r.Source, real); in || r.Source == real {
			return
		}
	}
	p.outside = append(p.outside, file)
}

func isSQLite(file string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 16)
	n, _ := f.Read(head)
	return n == 16 && string(head) == "SQLite format 3\x00"
}

// localRepository is the folder of a local repository, or "".
func localRepository(repository string) string {
	repository = strings.TrimPrefix(repository, "local:")
	if !filepath.IsAbs(repository) {
		return ""
	}
	if real, err := filepath.EvalSymlinks(repository); err == nil {
		return real
	}
	return filepath.Clean(repository)
}

func uniq(in []string) []string {
	out := slices.Clone(in)
	sort.Strings(out)
	return slices.Compact(out)
}
