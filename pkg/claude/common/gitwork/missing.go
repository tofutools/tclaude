package gitwork

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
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
func (l *looked) fetchLFS(ctx context.Context, own *repogit.Own, base string) (notes []gitallow.Note, notFetched, err error) {
	if !slices.ContainsFunc(l.filters, func(f filter) bool { return f.lfs || (!f.theirs && f.name == "lfs") }) {
		return nil, nil, nil
	}
	if l.commit == "" {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	if l.lockable {
		// LFS's own hook would make them read-only.
		notes = append(notes, gitallow.Note{Repo: l.repository.Common, Kind: gitallow.LFS, Name: "post-checkout"})
	}
	missing, err := l.missingLFS(ctx)
	if err != nil || !missing {
		return notes, nil, err
	}
	for _, s := range l.settings { // programs of the repository's for LFS
		if s.Theirs && (s.Key == "lfs.standalonetransferagent" || strings.HasSuffix(s.Key, ".standalonetransferagent") ||
			(strings.HasPrefix(s.Key, "lfs.customtransfer.") && strings.HasSuffix(s.Key, ".path"))) {
			notes = append(notes, gitallow.Note{Repo: l.repository.Common, Kind: gitallow.LFS, Name: s.Key})
		}
	}
	remote := l.remoteOf(base)
	if remote == "" {
		return notes, errors.New("the repository has no remote to get Git LFS's files from"), nil
	}
	if err := l.transfer(own).lfs(ctx, remote); err != nil {
		return notes, fmt.Errorf("get Git LFS's files from %s: %w", remote, err), nil
	}
	return notes, nil, nil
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
	sparse, _ := l.get("core.sparsecheckout")
	var wanted map[string]bool
	if isTrue(sparse.Value) {
		if wanted, err = l.sparsePaths(ctx, own, list); err != nil {
			return "", err
		}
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

// sparsePaths are those of the list's that the sparse checkout has; nil, all of
// them, for a git before 2.41, which can't tell.
func (l *looked) sparsePaths(ctx context.Context, own *repogit.Own, list string) (map[string]bool, error) {
	if err := own.Copy("info", "sparse-checkout"); err != nil {
		return nil, err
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

// missingLFS is whether a file that the commit has with LFS isn't here. By their
// form alone; one more only means that LFS is asked, which knows.
func (l *looked) missingLFS(ctx context.Context) (bool, error) {
	list, err := l.repository.Ask(ctx, "ls-tree", "-r", "-z", "-l", l.commit)
	if err != nil {
		return false, err
	}
	var ids strings.Builder
	for entry := range strings.SplitSeq(list, "\x00") {
		about, _, _ := strings.Cut(entry, "\t")
		if f := strings.Fields(about); len(f) == 4 && f[1] == "blob" {
			// LFS itself reads no more as one of its notes. A size of "BAD" is a file
			// that isn't here, which a sparse work tree doesn't need.
			if size, err := strconv.Atoi(f[3]); err == nil && size <= 1024 {
				ids.WriteString(f[2] + "\n")
			}
		}
	}
	content, err := l.repository.AskWith(ctx, ids.String(), "cat-file", "--batch")
	if err != nil {
		return false, err
	}
	for line := range strings.Lines(content) {
		oid, ok := strings.CutPrefix(strings.TrimSpace(line), "oid sha256:")
		if !ok || len(oid) != 64 || strings.Trim(oid, "0123456789abcdef") != "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(l.repository.Common, "lfs", "objects", oid[:2], oid[2:4], oid)); err != nil {
			return true, nil
		}
	}
	return false, nil
}

// transfer is a git directory of ours for the network. It borrows the
// repository's objects and names nothing else of it.
type transfer struct {
	*looked
	own *repogit.Own
	dir string
}

func (t *transfer) prepare(ctx context.Context, remote string, more ...repogit.Setting) error {
	if err := os.RemoveAll(t.dir); err != nil {
		return err
	}
	for _, name := range []string{"objects/info", "objects/pack", "refs", "lfs"} {
		if err := os.MkdirAll(filepath.Join(t.dir, name), 0o700); err != nil {
			return err
		}
	}
	borrowed := filepath.Join(t.own.Common(), "objects")
	if strings.ContainsAny(borrowed, "\n\"") {
		return fmt.Errorf("git can't borrow from %q", borrowed)
	}
	version := "[core]\n\tbare = true\n\trepositoryformatversion = 1\n[extensions]\n\tpartialClone = here\n"
	if len(t.commit) == 64 {
		version += "\tobjectFormat = sha256\n"
	}
	for name, content := range map[string]string{"HEAD": t.commit + "\n", "config": version, "objects/info/alternates": borrowed + "\n"} {
		if err := os.WriteFile(filepath.Join(t.dir, name), []byte(content), 0o600); err != nil {
			return err
		}
	}
	// With the repository's own url.<…>.insteadOf; the user's come again below.
	address, err := t.repository.Ask(ctx, "remote", "get-url", "--", remote)
	if err != nil {
		return err
	}
	settings := t.users()
	settings = append(settings, repogit.Setting{Key: "remote.here.url", Value: strings.TrimSuffix(address, "\n")})
	return repogit.WriteSettings(filepath.Join(t.dir, "config"), append(settings, more...))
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
	_, err = t.own.RunWith(ctx, repogit.RunOptions{Given: true, Input: file}, "index-pack", "--stdin", "--promisor=tclaude")
	return err
}

// lfs gets the commit's files of LFS that aren't here, and gives them to the
// repository.
func (t *transfer) lfs(ctx context.Context, remote string) error {
	var more []repogit.Setting
	for _, s := range t.settings { // an address of its own for LFS
		if s.Theirs && (s.Key == "lfs.url" || s.Key == "remote."+remote+".lfsurl") {
			more = append(more, repogit.Setting{Key: "lfs.url", Value: s.Value})
		}
	}
	if err := t.prepare(ctx, remote, more...); err != nil {
		return err
	}
	if err := t.run(ctx, "", "lfs", "fetch", "here", t.commit); err != nil {
		return err
	}
	from := filepath.Join(t.dir, "lfs", "objects")
	empty := true
	if err := filepath.WalkDir(from, func(_ string, entry fs.DirEntry, err error) error {
		empty = empty && (err != nil || entry.IsDir())
		return nil
	}); err != nil || empty {
		return err
	}
	if err := t.own.Mkdir("lfs"); err != nil {
		return err
	}
	_, err := t.own.RunWith(ctx, repogit.RunOptions{Program: "cp"}, "-R", from, filepath.Join(t.own.Common(), "lfs")+"/")
	return err
}

// users are the user's and the system's settings: also who logs in, and how ssh
// is started.
func (l *looked) users() []repogit.Setting {
	return slices.DeleteFunc(slices.Clone(l.settings), func(s repogit.Setting) bool { return s.Theirs || notGiven(s) })
}

// run runs git with the network and the user's login, but nothing of the
// repository's: not in its folder, nor with its settings.
func (t *transfer) run(ctx context.Context, input string, args ...string) error {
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
	cmd.Env = append(repogit.Env(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL="+allowed)
	if _, own := (&looked{settings: t.users()}).get("core.sshcommand"); !own {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes") // it can't ask anybody
	}
	cmd.WaitDelay = 2 * time.Second
	problem := &lastOf{limit: 4 << 10}
	cmd.Stderr = problem
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(problem.text)))
	}
	return nil
}
