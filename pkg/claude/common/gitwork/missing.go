package gitwork

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/gitallow"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// fetchTime is the most that fetching what is missing takes.
const fetchTime = 15 * time.Minute

// What a commit needs and the repository doesn't have is fetched in two steps, so
// that no git has the network, the user's login and a hand in the repository at
// once. The first gets it into a folder of ours that no agent reads. The second
// takes it over, within own's bounds.

func (l *looked) transfer(own *repogit.Own) *transfer {
	return &transfer{looked: l, own: own, dir: filepath.Join(filepath.Dir(own.Dir), "transfer")}
}

// fetchObjects gets the files that a partial clone left out.
func (l *looked) fetchObjects(ctx context.Context, own *repogit.Own) error {
	promisor := l.promisor()
	if l.commit == "" || promisor == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	missing, err := l.missingObjects(ctx, own)
	if err != nil { // the folders aren't here either
		if err = l.fetchFolders(ctx, own, promisor); err == nil {
			missing, err = l.missingObjects(ctx, own)
		}
	}
	if err == nil && missing != "" {
		err = l.transfer(own).objects(ctx, promisor, missing)
	}
	if err != nil {
		return fmt.Errorf("get what the partial clone lacks from %s: %w", promisor, err)
	}
	return nil
}

// fetchFolders gets the commit's folders, for a clone that has only commits. What
// lies below one that is asked for comes along.
func (l *looked) fetchFolders(ctx context.Context, own *repogit.Own, promisor string) error {
	list, err := l.repository.Ask(ctx, "rev-list", "--objects", "--missing=print", "--no-walk", "--filter=blob:none", l.commit)
	if err != nil {
		return err
	}
	var missing strings.Builder
	for line := range strings.Lines(list) {
		if id, ok := strings.CutPrefix(line, "?"); ok {
			missing.WriteString(id)
		}
	}
	if missing.Len() == 0 {
		return nil
	}
	return l.transfer(own).objects(ctx, promisor, missing.String())
}

// fetchLFS gets the files of Git LFS. Without them there is a worktree all the
// same: that's notFetched.
func (l *looked) fetchLFS(ctx context.Context, own *repogit.Own, base string) (notes []gitallow.Note, notFetched error) {
	if !slices.ContainsFunc(l.filters, func(f filter) bool {
		// With --skip they are to stay away.
		return (f.lfs || (!f.theirs && f.name == "lfs")) && !strings.Contains(string(f.program.Content), " --skip")
	}) {
		return nil, nil
	}
	if l.commit == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	if l.lockable {
		// LFS's own hook would make them read-only.
		notes = append(notes, gitallow.Note{Repo: l.repository.Common, Kind: gitallow.LFS, Name: "post-checkout"})
	}
	files, err := l.lfsFiles(ctx, own)
	if err != nil {
		return notes, err
	}
	// LFS gets its files under our folder's roof. In the repository's a name can
	// be a link to any other file.
	files, err = l.linkLFS(own, files)
	if err != nil || len(files) == 0 {
		return notes, err
	}
	for _, s := range l.settings { // programs of the repository's for LFS
		if s.Theirs && (s.Key == "lfs.standalonetransferagent" || strings.HasSuffix(s.Key, ".standalonetransferagent") ||
			(strings.HasPrefix(s.Key, "lfs.customtransfer.") && strings.HasSuffix(s.Key, ".path"))) {
			notes = append(notes, gitallow.Note{Repo: l.repository.Common, Kind: gitallow.LFS, Name: s.Key})
		}
	}
	remote := l.remoteOf(base)
	if remote == "" {
		return notes, errors.New("the repository has no remote to get Git LFS's files from")
	}
	chosen, err := l.chosenLFS(ctx, own)
	if err != nil {
		return notes, err
	}
	if err := l.transfer(own).lfs(ctx, remote, files, chosen); err != nil {
		return notes, fmt.Errorf("get Git LFS's files from %s: %w", remote, err)
	}
	return notes, nil
}

// chosenLFS are the settings by which only some of LFS's files are fetched. Those
// of the configuration go before the ones of the commit's .lfsconfig.
func (l *looked) chosenLFS(ctx context.Context, own *repogit.Own) (chosen []repogit.Setting, err error) {
	content, found, _, err := l.file(ctx, ".lfsconfig", false)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(own.Dir, "lfsconfig")
	if found {
		if err := os.WriteFile(file, content, 0o600); err != nil {
			return nil, err
		}
	}
	for _, key := range []string{"lfs.fetchinclude", "lfs.fetchexclude"} {
		s, ok := l.get(key)
		if !ok && found {
			// Without the key it's an error to git.
			value, err := own.Run(ctx, "config", "--file", file, "--get", key)
			ok, s = err == nil, repogit.Setting{Key: key, Value: strings.TrimSuffix(value, "\n")}
		}
		if ok && s.Value != "" {
			chosen = append(chosen, s)
		}
	}
	return chosen, nil
}

// promisor is the remote that has what a partial clone left out.
func (l *looked) promisor() (name string) {
	for _, s := range l.settings {
		if !s.Theirs {
			continue
		}
		if s.Key == "extensions.partialclone" {
			return s.Value
		}
		if remote, ok := strings.CutPrefix(s.Key, "remote."); ok && isTrue(s.Value) {
			if remote, ok = strings.CutSuffix(remote, ".promisor"); ok && name == "" {
				name = remote
			}
		}
	}
	return name
}

// remoteOf is the remote that base is a branch of, or else the usual one.
func (l *looked) remoteOf(base string) string {
	var names []string
	for _, s := range l.settings {
		if name, ok := strings.CutPrefix(s.Key, "remote."); ok {
			if name, ok = strings.CutSuffix(name, ".url"); ok && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	for _, name := range names {
		if strings.HasPrefix(strings.TrimPrefix(base, "refs/remotes/"), name+"/") {
			return name
		}
	}
	switch {
	case len(names) == 0:
		return ""
	case slices.Contains(names, "origin"):
		return "origin"
	}
	return names[0]
}

// missingObjects are the ids of the commit's files that aren't here, a line
// each; of a sparse work tree only of those that it has.
func (l *looked) missingObjects(ctx context.Context, own *repogit.Own) (string, error) {
	list, err := l.repository.Ask(ctx, "ls-tree", "-r", "-z", l.commit)
	if err != nil {
		return "", err
	}
	wanted, err := l.wantedPaths(ctx, own, list)
	if err != nil {
		return "", err
	}
	var ids strings.Builder
	for entry := range strings.SplitSeq(list, "\x00") {
		about, name, _ := strings.Cut(entry, "\t")
		if f := strings.Fields(about); len(f) == 3 && f[1] == "blob" && (wanted == nil || wanted[name] || path.Base(name) == ".gitattributes") {
			ids.WriteString(f[2] + "\n")
		}
	}
	here, err := l.repository.AskWith(ctx, ids.String(), "cat-file", "--batch-check")
	if err != nil {
		return "", err
	}
	var missing strings.Builder
	for line := range strings.Lines(here) {
		if id, ok := strings.CutSuffix(line, " missing\n"); ok {
			missing.WriteString(id + "\n")
		}
	}
	return missing.String(), nil
}

// sparseOf takes over which files a sparse work tree has. Git takes those of the
// work tree in which it's asked for a new one; a linked one has its own.
func (l *looked) sparseOf(ctx context.Context, own *repogit.Own, root string) error {
	l.root = root
	from, settings := []string{"info", "sparse-checkout"}, []string{"config.worktree"}
	name := repogit.WorktreeName(root)
	if name != "" {
		settings = []string{"worktrees", name, "config.worktree"}
	}
	if l.perWorktree() {
		if err := own.Copy("asked-in", settings...); err != nil {
			return err
		}
		if err := l.readPerTree(ctx, own); err != nil {
			return err
		}
	}
	if name != "" {
		from = append([]string{"worktrees", name}, from...)
		l.settings = slices.DeleteFunc(l.settings, func(s repogit.Setting) bool { return s.Theirs && s.PerWorktree })
		for _, key := range []string{"core.sparsecheckout", "core.sparsecheckoutcone"} {
			// Without the file or the key it's an error to git.
			value, err := own.Run(ctx, "config", "--file", filepath.Join(own.Dir, "asked-in"), "--type=bool", "--get", key)
			if err == nil {
				l.settings = append(l.settings, repogit.Setting{Key: key, Value: strings.TrimSpace(value), Theirs: true})
			}
		}
		if value, err := own.Run(ctx, "config", "--file", filepath.Join(own.Dir, "asked-in"), "--get", "core.excludesfile"); err == nil {
			l.settings = append(l.settings, repogit.Setting{Key: "core.excludesfile", Value: strings.TrimSuffix(value, "\n"), Theirs: true})
		}
	}
	if sparse, _ := l.get("core.sparsecheckout"); !isTrue(sparse.Value) {
		return nil
	}
	return own.Copy("info/sparse-checkout", from...)
}

// perWorktree: each work tree of the repository has settings of its own.
func (l *looked) perWorktree() bool {
	s, _ := l.get("extensions.worktreeconfig")
	return s.Theirs && isTrue(s.Value)
}

// readPerTree reads the settings of the work tree that the new one is made from:
// but for where that one is, and before anything runs.
func (l *looked) readPerTree(ctx context.Context, own *repogit.Own) error {
	file := filepath.Join(own.Dir, "asked-in")
	if _, err := os.Stat(file); err != nil {
		return nil // it has none
	}
	for _, key := range []string{"core.bare", "core.worktree"} {
		_, _ = own.Run(ctx, "config", "--file", file, "--unset-all", key) // an error when it isn't there
	}
	var err error
	l.perTree, err = os.ReadFile(file)
	return err
}

// giveWorktreeSettings gives them to the new worktree at path, as git does.
func (l *looked) giveWorktreeSettings(own *repogit.Own, path string) error {
	if len(l.perTree) == 0 {
		return nil
	}
	return own.GiveWorktree(repogit.WorktreeName(path), "config.worktree", l.perTree)
}

// wantedPaths are those of the list's that a sparse checkout has; nil is all of
// them, also for a git before 2.41, which can't tell.
func (l *looked) wantedPaths(ctx context.Context, own *repogit.Own, list string) (map[string]bool, error) {
	if sparse, _ := l.get("core.sparsecheckout"); !isTrue(sparse.Value) {
		return nil, nil
	}
	rules := filepath.Join(own.Dir, "info", "sparse-checkout")
	if _, err := os.Stat(rules); err != nil {
		return nil, nil
	}
	var names strings.Builder
	for entry := range strings.SplitSeq(list, "\x00") {
		if _, name, ok := strings.Cut(entry, "\t"); ok {
			names.WriteString(name + "\x00")
		}
	}
	mode := "--cone"
	if cone, set := l.get("core.sparsecheckoutcone"); set && !isTrue(cone.Value) {
		mode = "--no-cone"
	}
	out, err := l.repository.AskWith(ctx, names.String(), "sparse-checkout", "check-rules", "-z", mode, "--rules-file", rules)
	if err != nil {
		if strings.Contains(err.Error(), "exit status 129") {
			return nil, nil
		}
		return nil, err
	}
	wanted := map[string]bool{}
	for name := range strings.SplitSeq(out, "\x00") {
		wanted[name] = true
	}
	return wanted, nil
}

// lfsFile is a file of the commit that LFS keeps elsewhere.
type lfsFile struct{ oid, path string }

func (f lfsFile) below(folder string) string {
	return filepath.Join(folder, f.oid[:2], f.oid[2:4], f.oid)
}

var (
	blobHeader = regexp.MustCompile(`^([0-9a-f]{40,64}) blob [0-9]+$`)
	lfsOID     = regexp.MustCompile(`^oid sha256:([0-9a-f]{64})$`)
)

// lfsFiles are the commit's files that are with LFS, by their form alone; of a
// sparse work tree only those that it has.
func (l *looked) lfsFiles(ctx context.Context, own *repogit.Own) ([]lfsFile, error) {
	list, err := l.repository.Ask(ctx, "ls-tree", "-r", "-z", "-l", l.commit)
	if err != nil {
		return nil, err
	}
	wanted, err := l.wantedPaths(ctx, own, list)
	if err != nil {
		return nil, err
	}
	var ids strings.Builder
	paths := map[string]string{}
	for entry := range strings.SplitSeq(list, "\x00") {
		about, name, _ := strings.Cut(entry, "\t")
		if f := strings.Fields(about); len(f) == 4 && f[1] == "blob" && (wanted == nil || wanted[name]) {
			// LFS itself reads no more as one of its notes. A size of "BAD" is a file
			// that isn't here.
			if size, err := strconv.Atoi(f[3]); err == nil && size <= 1024 {
				ids.WriteString(f[2] + "\n")
				paths[f[2]] = name
			}
		}
	}
	if ids.Len() == 0 {
		return nil, nil
	}
	content, err := l.repository.AskWith(ctx, ids.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	var files []lfsFile
	name, seen := "", map[string]bool{}
	for line := range strings.Lines(content) {
		line = strings.TrimSuffix(line, "\n")
		if header := blobHeader.FindStringSubmatch(line); header != nil {
			name = paths[header[1]]
		} else if oid := lfsOID.FindStringSubmatch(line); oid != nil && !seen[oid[1]] {
			seen[oid[1]] = true
			files = append(files, lfsFile{oid: oid[1], path: name})
		}
	}
	return files, nil
}

// linkLFS puts the files that the repository has into our git directory, and
// returns the others.
func (l *looked) linkLFS(own *repogit.Own, files []lfsFile) (missing []lfsFile, err error) {
	for _, f := range files {
		target := f.below(filepath.Join(own.Dir, "lfs", "objects"))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return nil, err
		}
		if _, err := os.Lstat(target); err == nil {
			continue // for another commit
		}
		if err := own.LinkFile(target, "lfs", "objects", f.oid[:2], f.oid[2:4], f.oid); err != nil {
			missing = append(missing, f)
		}
	}
	return missing, nil
}

// transfer is a git directory of ours for the network. It borrows the
// repository's objects and names nothing else of it.
type transfer struct {
	*looked
	own *repogit.Own
	dir string
	// whole: git checks that nothing is missing, as in a repository that isn't a
	// partial clone.
	whole bool
	// ssh is what git gets for the repository's own core.sshCommand, once allowed;
	// see useSSH.
	ssh      []string
	sshWaits bool
	// programs is git's folder of them for an agent; see repogit.Own.Programs.
	programs string
}

func (t *transfer) prepare(ctx context.Context, remote string, more ...repogit.Setting) error {
	t.programs = ""
	if err := os.RemoveAll(t.dir); err != nil {
		return err
	}
	for _, name := range []string{"objects/info", "objects/pack", "refs", "lfs"} {
		if err := os.MkdirAll(filepath.Join(t.dir, name), 0o700); err != nil {
			return err
		}
	}
	borrowed := t.own.Objects()
	if strings.ContainsAny(borrowed, "\n\"") {
		return fmt.Errorf("git can't borrow from %q", borrowed)
	}
	version := "[core]\n\tbare = true\n\trepositoryformatversion = 1\n"
	if !t.whole {
		version += "[extensions]\n\tpartialClone = here\n"
	}
	if t.repository.ObjectFormat == "sha256" {
		version += "[extensions]\n\tobjectFormat = sha256\n"
	}
	head := t.commit
	if head == "" {
		head = "ref: refs/heads/none"
	}
	for name, content := range map[string]string{"HEAD": head + "\n", "config": version, "objects/info/alternates": borrowed + "\n"} {
		if err := os.WriteFile(filepath.Join(t.dir, name), []byte(content), 0o600); err != nil {
			return err
		}
	}
	// With the repository's own url.<…>.insteadOf; the user's come again below.
	address, err := t.repository.Ask(ctx, "remote", "get-url", "--", remote)
	if err != nil {
		return err
	}
	address = t.absolute(strings.TrimSuffix(address, "\n"))
	if err := t.useSSH(ctx, address); err != nil {
		return err
	}
	settings := t.users()
	settings = append(settings, repogit.Setting{Key: "remote.here.url", Value: address})
	config := filepath.Join(t.dir, "config")
	if err := repogit.WriteSettings(config, append(settings, more...)); err != nil || t.mayFetch == nil {
		return err
	}
	// Git says itself where it goes, by the settings that it has when it does. No
	// one else writes here.
	last, err := t.ask(ctx, "", "remote", "get-url", "--all", "here")
	if err != nil {
		return err
	}
	last = strings.TrimSuffix(last, "\n")
	if err := t.mayFetch(last); err != nil {
		return err
	}
	if t.programs, err = t.own.Programs(ctx, t.dir); err != nil {
		return err
	}
	// LFS goes where git does. An address in the repository's configuration or in
	// a file of the commit's could be any other. This one is added, and counts.
	return repogit.WriteSettings(config, []repogit.Setting{{Key: "lfs.url", Value: lfsAddress(last)}})
}

// lfsAddress is where LFS finds the files of a remote, as it does it itself.
func lfsAddress(remote string) string {
	if isSSH(remote) {
		return remote // the server is asked for it
	}
	return strings.TrimSuffix(strings.TrimSuffix(remote, "/"), ".git") + ".git/info/lfs"
}

// objects gets the objects of these ids, and gives them to the repository.
func (t *transfer) objects(ctx context.Context, remote, ids string) error {
	if err := t.prepare(ctx, remote, repogit.Setting{Key: "remote.here.promisor", Value: "true"},
		repogit.Setting{Key: "remote.here.partialclonefilter", Value: "blob:none"},
		repogit.Setting{Key: "fetch.unpackLimit", Value: "1"}, // one pack, never single objects
		repogit.Setting{Key: "fetch.negotiationAlgorithm", Value: "noop"}); err != nil {
		return err
	}
	if err := t.run(ctx, ids, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules",
		"--filter=blob:none", "--stdin", "--", "here"); err != nil {
		return err
	}
	return t.givePacks(ctx)
}

// givePacks gives what was fetched to the repository.
func (t *transfer) givePacks(ctx context.Context) error {
	packs, err := filepath.Glob(filepath.Join(t.dir, "objects", "pack", "*.pack"))
	if err != nil {
		return err
	}
	for _, name := range packs {
		if err := t.give(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

func (t *transfer) give(ctx context.Context, pack string) error {
	file, err := os.Open(pack)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	args := []string{"index-pack", "--stdin"}
	if !t.whole {
		args = append(args, "--promisor=tclaude")
	}
	// For an agent git reads only what was shown: a pack may leave out what the
	// repository has already.
	_, err = t.own.RunWith(ctx, repogit.RunOptions{Given: true, Input: file, Shown: t.mayFetch != nil}, args...)
	return err
}

// lfs gets these files, and gives them to our git directory and the repository.
// With chosen, only those that it leaves; that others stay away is no error.
func (t *transfer) lfs(ctx context.Context, remote string, files []lfsFile, chosen []repogit.Setting) error {
	more := slices.Clone(chosen)
	for _, s := range t.settings { // an address of its own for LFS
		if s.Theirs && (s.Key == "lfs.url" || s.Key == "remote."+remote+".lfsurl") {
			more = append(more, repogit.Setting{Key: "lfs.url", Value: s.Value})
		}
	}
	if err := t.prepare(ctx, remote, more...); err != nil {
		return err
	}
	args := []string{"lfs", "fetch"}
	if only := onlyThese(files); only != "" && len(chosen) == 0 {
		args = append(args, "--include", only)
	}
	fetched := t.run(ctx, "", append(args, "here", t.commit)...)
	// What it could get is of use also when it couldn't get all.
	give := filepath.Join(t.dir, "give", "objects")
	some := false
	for _, f := range files {
		got := f.below(filepath.Join(t.dir, "lfs", "objects"))
		// LFS looks into the repository for them, too, and may have found a link.
		if err := hasContent(got, f.oid); err != nil {
			if _, statErr := os.Lstat(got); len(chosen) > 0 && errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			fetched = errors.Join(fetched, err)
			continue
		}
		for _, folder := range []string{filepath.Join(t.own.Dir, "lfs", "objects"), give} {
			if err := os.MkdirAll(filepath.Dir(f.below(folder)), 0o700); err != nil {
				return err
			}
			if err := os.Link(got, f.below(folder)); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		some = true
	}
	if !some {
		return fetched
	}
	if err := t.own.Mkdir("lfs"); err != nil {
		return errors.Join(fetched, err)
	}
	_, err := t.own.RunWith(ctx, repogit.RunOptions{Program: "cp"}, "-R", give, filepath.Join(t.own.Common(), "lfs")+"/")
	return errors.Join(fetched, err)
}

// onlyThese is LFS's pattern for these files' paths, or "" for all of the commit
// when they can't be said so.
func onlyThese(files []lfsFile) string {
	var paths []string
	length := 0
	for _, f := range files {
		if f.path == "" || strings.ContainsAny(f.path, ",*?[]\\!\n") {
			return ""
		}
		length += len(f.path) + 2
		paths = append(paths, "/"+f.path)
	}
	if length > 64<<10 {
		return ""
	}
	return strings.Join(paths, ",")
}

func hasContent(name, oid string) error {
	info, err := os.Lstat(name)
	if err != nil {
		return errors.New("a file is still missing: " + oid)
	}
	if !info.Mode().IsRegular() {
		return errors.New("not an ordinary file: " + oid)
	}
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != oid {
		return errors.New("a file has another content than the commit says: " + oid)
	}
	return nil
}

// users are the user's and the system's settings: also who logs in, and how ssh
// is started.
func (l *looked) users() []repogit.Setting {
	return slices.DeleteFunc(slices.Clone(l.settings), func(s repogit.Setting) bool { return s.Theirs || notGiven(s) })
}

// absolute is a remote's address as it's meant in the work tree, such as ../other.
func (t *transfer) absolute(address string) string {
	before, _, colon := strings.Cut(address, ":")
	if address == "" || strings.HasPrefix(address, "~") || filepath.IsAbs(address) || colon && !strings.Contains(before, "/") {
		return address
	}
	return filepath.Join(t.root, address)
}

// loginSettings are those of the repository's own that somebody can need to reach
// the remote and that aren't used, for an error to name: a helper gets the login,
// and a proxy can lead it elsewhere.
func (l *looked) loginSettings() string {
	var names []string
	for _, s := range l.settings {
		section, _, _ := strings.Cut(s.Key, ".")
		name := section + s.Key[strings.LastIndex(s.Key, "."):] // what's between can be an address
		if s.Theirs && (section == "credential" || section == "http") && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

// loginInAddress is a name and password in an address, such as a proxy's.
var loginInAddress = regexp.MustCompile(`://[^\s'"]*@`)

// run runs git with the network and the user's login, but nothing of the
// repository's: not in its folder, nor with its settings.
func (t *transfer) run(ctx context.Context, input string, args ...string) error {
	_, err := t.ask(ctx, input, args...)
	return err
}

// ask is run with git's answer.
func (t *transfer) ask(ctx context.Context, input string, args ...string) (string, error) {
	argv := []string{"--no-pager", "--git-dir", t.dir}
	for _, pin := range repogit.Pins(os.DevNull) {
		if !strings.HasPrefix(pin, "credential.") {
			argv = append(argv, "-c", pin)
		}
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.Dir, cmd.Stdin = t.dir, strings.NewReader(input)
	allowed := "file:git:http:https:ssh"
	for _, s := range t.settings { // others only by the user's own word
		if name, ok := strings.CutPrefix(s.Key, "protocol."); ok && !s.Theirs && s.Value == "always" {
			allowed += ":" + strings.TrimSuffix(name, ".allow")
		}
	}
	if t.mayFetch != nil {
		allowed = "https:ssh" // what is asked about is a server
	}
	variables := slices.Concat(logins, network)
	if t.ssh != nil {
		variables = network // a program of the repository's runs, and needs no more
	}
	cmd.Env = append(append(repogit.Env(), fromEnv(variables...)...), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL="+allowed)
	if t.ssh != nil {
		cmd.Env = append(cmd.Env, t.ssh...)
	} else if _, own := (&looked{settings: t.users()}).get("core.sshcommand"); !own {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh"+sshAlways)
	}
	if t.programs != "" {
		cmd.Env = append(cmd.Env, "GIT_EXEC_PATH="+t.programs)
	}
	cmd.WaitDelay = 2 * time.Second
	problem := &lastOf{limit: 4 << 10}
	cmd.Stderr = problem
	var answer strings.Builder
	cmd.Stdout = &answer
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		said := loginInAddress.ReplaceAllString(strings.TrimSpace(string(problem.text)), "://")
		if t.ssh != nil {
			said = t.sshFailed(err, said)
		}
		if t.sshWaits {
			said += "\nThis repository's core.sshCommand wasn't used: it waits for you to allow it."
		}
		if t.sshNotHeld {
			said += "\nThis repository's core.sshCommand can't be used: it names a file in the repository that can change. Commit the script, or name a file elsewhere by its whole path."
		}
		if names := t.loginSettings(); names != "" {
			said += "\nNot used, as this repository's own configuration has it: " + names + ". It counts in your ~/.gitconfig, also for one folder with includeIf."
		}
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, said)
	}
	return answer.String(), nil
}
