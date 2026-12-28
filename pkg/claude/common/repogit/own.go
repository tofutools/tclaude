package repogit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	tclcommon "github.com/tofutools/tclaude/pkg/common"
)

// own.go is for a git that writes in a repository. It gets a git directory of
// our own, in which only the refs and what else it needs are the repository's,
// through links. So nothing of the repository's configuration is read, whoever
// rewrites it meanwhile, and what git writes stays in the repository; see
// confine.

// Repository is what has to be known of a repository for that.
type Repository struct {
	Common           string // where its refs are, also for a linked worktree
	Bare             bool
	LogAllRefUpdates string // core.logAllRefUpdates as it's written there
	SharedRepository string // core.sharedRepository
}

// Look reads that from the repository that dir lies in.
func Look(ctx context.Context, dir string) (Repository, error) {
	common, err := local(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	common = strings.TrimSuffix(common, "\n")
	if err != nil {
		return Repository{}, err
	}
	if !filepath.IsAbs(common) || strings.ContainsAny(common, "\r\n") {
		return Repository{}, fmt.Errorf("git names %q as this repository's directory", common)
	}
	bare, err := local(ctx, dir, "rev-parse", "--is-bare-repository")
	if err != nil {
		return Repository{}, err
	}
	// Absent is an error to git and none here.
	setting := func(key string) string {
		value, _ := local(ctx, dir, "config", "--get", key)
		return strings.TrimSpace(value)
	}
	return Repository{
		Common: common, Bare: strings.TrimSpace(bare) == "true",
		LogAllRefUpdates: setting("core.logAllRefUpdates"), SharedRepository: setting("core.sharedRepository"),
	}, nil
}

// Own is such a git directory.
type Own struct {
	Dir   string
	Umask string // for new files, as umask(1) reads it; "" is ours
	// NoLockWait: git (2.55 and newer) doesn't wait for a lock on the
	// repository's configuration that somebody holds.
	NoLockWait bool

	common     string
	repository *confine.Folder
	own        *confine.Folder
	reftable   bool
	made       bool // the folder around Dir goes with Close
}

// Own makes the git directory dir, whose parent is there and ours; what was at
// dir goes. belongs, if there is one, says whether the repository's directory is
// the right one, by the path without links of the folder that is open now. links
// are names in it that are to be linked, besides the refs and their logs.
func (r Repository) Own(dir string, belongs func(common string) bool, links ...string) (own *Own, err error) {
	repository, err := confine.Open(r.Common)
	if err != nil {
		return nil, fmt.Errorf("could not open the repository's git directory: %w", err)
	}
	own = &Own{Dir: dir, Umask: sharedUmask(r.SharedRepository), repository: repository}
	defer func() {
		if err != nil {
			_ = own.Close()
			own = nil
		}
	}()
	if own.common, err = repository.RealPath(); err != nil {
		return own, err
	}
	if belongs != nil && !belongs(own.common) {
		return own, &NotOwnError{own.common}
	}
	settings := "[core]\n\tbare = true\n"
	version := "0"
	links = append(links, "refs")
	if isDirectory(filepath.Join(own.common, "reftable")) && !isDirectory(filepath.Join(own.common, "refs", "heads")) {
		own.reftable = true
		version = "1"
		settings = "[extensions]\n\trefStorage = reftable\n" + settings
		links = append(links, "reftable") // the logs are in there
	} else {
		links = append(links, "logs", "packed-refs")
		// Git can't make this one through a link that leads nowhere yet.
		if err = repository.Mkdir("logs"); err != nil {
			return own, err
		}
	}
	settings += "\trepositoryformatversion = " + version + "\n"
	// A bare repository has no logs by default, any other has.
	logs := map[bool]string{false: "true"}[r.Bare]
	if plainSetting.MatchString(r.LogAllRefUpdates) {
		logs = r.LogAllRefUpdates
	}
	if logs != "" {
		settings += "\tlogAllRefUpdates = " + logs + "\n"
	}
	if err = os.RemoveAll(dir); err != nil {
		return own, err
	}
	if err = os.Mkdir(dir, 0o700); err != nil {
		return own, err
	}
	// HEAD can't be a link.
	for name, content := range map[string]string{"HEAD": "ref: refs/heads/none\n", "config": settings} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			return own, err
		}
	}
	for _, name := range links {
		if err = os.Symlink(filepath.Join(own.common, name), filepath.Join(dir, name)); err != nil {
			return own, err
		}
	}
	own.own, err = confine.Open(dir)
	return own, err
}

// NotOwnError: the repository's git directory isn't the one that was looked at.
type NotOwnError struct{ Common string }

func (e *NotOwnError) Error() string {
	return "the git directory " + e.Common + " isn't the one of this work tree"
}

var plainSetting = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// Writes are the folders in which a git with this directory writes, for
// confine.Command.
func (o *Own) Writes() []*confine.Folder { return []*confine.Folder{o.repository, o.own} }

// Written is for after a git that wrote refs: others can read them again where
// the repository is shared.
func (o *Own) Written() error {
	if !o.reftable {
		return nil
	}
	return o.repository.ShareLike("reftable", "tables.list", ".ref")
}

// Close closes the folders, and removes the directory where OwnFor made it.
func (o *Own) Close() error {
	err := o.repository.Close()
	if o.own != nil {
		err = errors.Join(err, o.own.Close())
	}
	if o.made {
		err = errors.Join(err, os.RemoveAll(filepath.Dir(o.Dir)))
	}
	return err
}

// OwnFor makes one for the repository that dir lies in, among tclaude's private
// data, where no agent reads.
func OwnFor(ctx context.Context, dir string, links ...string) (*Own, error) {
	repository, err := Look(ctx, dir)
	if err != nil {
		return nil, err
	}
	base := tclcommon.TclaudeDataDir()
	if base == "" {
		return nil, errors.New("could not determine tclaude's private data directory")
	}
	base = filepath.Join(base, "git-own")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	sweep(base)
	parent, err := os.MkdirTemp(base, "o")
	if err != nil {
		return nil, err
	}
	own, err := repository.Own(filepath.Join(parent, "git"), nil, links...)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(parent))
	}
	own.made = true
	return own, nil
}

// sweep removes what a daemon left there that was stopped in between.
func sweep(base string) {
	entries, _ := os.ReadDir(base)
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(base, entry.Name()))
		}
	}
}

// Run runs git there, without a network. The error holds what git said.
func (o *Own) Run(ctx context.Context, args ...string) (string, error) {
	return o.run(ctx, o.Umask, args...)
}

func (o *Own) run(ctx context.Context, umask string, args ...string) (string, error) {
	argv := []string{"--no-pager", "--git-dir", o.Dir}
	for _, pin := range append(Pins(os.DevNull), "core.sshCommand=false") {
		argv = append(argv, "-c", pin)
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	cmd.Dir = o.Dir
	// The first says so to the git that this one starts, too.
	cmd.Env = append(Env(), "GIT_COMMON_DIR="+o.Dir, noTransport, newerNoFetch)
	cmd.WaitDelay = 2 * time.Second
	if umask != "" {
		if err := confine.Umask(cmd, umask); err != nil {
			return "", err
		}
	}
	// Where it isn't possible at all, git runs all the same; the doctor says so.
	if err := confine.Command(cmd, o.Writes()...); err != nil && !errors.Is(err, confine.ErrUnavailable) {
		return "", err
	}
	out, problem := atMost{left: maxOutput}, atMost{left: 4 << 10}
	cmd.Stdout, cmd.Stderr = &out, &problem
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, bytes.TrimSpace(problem.text.Bytes()))
	}
	return out.text.String(), o.Written()
}

// SetConfig sets a value in the repository's own configuration.
func (o *Own) SetConfig(ctx context.Context, key, value string) error {
	args, umask, err := o.ConfigEdit("--replace-all", key, value)
	if err == nil {
		_, err = o.run(ctx, umask, args...)
	}
	return err
}

// ConfigEdit is what git has to be run with to change the repository's own
// configuration: `git config` with this option and these operands. The file
// keeps its mode by the umask: git writes a new one and gives it the old one's
// mode by path, which a confined git doesn't, and it may hold a password.
func (o *Own) ConfigEdit(option string, operands ...string) (args []string, umask string, err error) {
	umask = o.Umask
	file, err := o.repository.OpenFile("config")
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, "", err
	default:
		info, err := file.Stat()
		_ = file.Close()
		if err != nil {
			return nil, "", err
		}
		umask = fmt.Sprintf("%03o", 0o777&^info.Mode().Perm())
	}
	if o.NoLockWait {
		args = []string{"-c", "core.configLockTimeout=0"}
	}
	args = append(args, "config", "--file", filepath.Join(o.common, "config"), option, "--")
	return append(args, operands...), umask, nil
}

// CopyFetch copies what the repository that dir lies in says its remotes'
// branches are called here (remote.<name>.fetch), so that git finds the remote
// that a branch belongs to.
func (o *Own) CopyFetch(ctx context.Context, dir string) error {
	found, err := local(ctx, dir, "config", "--null", "--name-only", "--get-regexp", `^remote\..*\.fetch$`)
	if found == "" {
		return nil // none is an error to git
	}
	if err != nil {
		return err
	}
	text := ""
	seen := map[string]bool{}
	for key := range strings.SplitSeq(strings.TrimSuffix(found, "\x00"), "\x00") {
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".fetch")
		if seen[name] || strings.ContainsAny(name, "\r\n") {
			continue
		}
		seen[name] = true
		values, err := local(ctx, dir, "config", "--null", "--get-all", key)
		if err != nil {
			return err
		}
		text += "[remote " + quoted(name) + "]\n"
		for value := range strings.SplitSeq(strings.TrimSuffix(values, "\x00"), "\x00") {
			if !strings.ContainsAny(value, "\r\n") {
				text += "\tfetch = " + quoted(value) + "\n"
			}
		}
	}
	file, err := os.OpenFile(filepath.Join(o.Dir, "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text)
	return errors.Join(err, file.Close())
}

func quoted(text string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(text) + `"`
}

// GiveUpstream writes into the repository's configuration what git has written
// here for a branch: whose branch it follows.
func (o *Own) GiveUpstream(ctx context.Context, branch string) error {
	for _, name := range []string{"remote", "merge", "rebase"} {
		key := "branch." + branch + "." + name
		value, err := o.run(ctx, o.Umask, "config", "--file", filepath.Join(o.Dir, "config"), "--default", "", "--get", key)
		if err != nil {
			return err
		}
		if value = strings.TrimSuffix(value, "\n"); value != "" {
			if err := o.SetConfig(ctx, key, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// ErrNoBranch: there is no such branch.
var ErrNoBranch = errors.New("the branch isn't there")

// DeleteBranch deletes a branch, merged or not, unless a work tree has it
// checked out. With a tip it does so only while the branch points there.
func DeleteBranch(ctx context.Context, dir, branch, tip string) error {
	ref := "refs/heads/" + branch
	found, err := local(ctx, dir, "for-each-ref", "--format=%(refname)", ref)
	if err != nil {
		return err
	}
	// The pattern also finds what lies below it.
	if !strings.Contains("\n"+found, "\n"+ref+"\n") {
		return ErrNoBranch
	}
	own, err := OwnFor(ctx, dir, "objects", "worktrees")
	if err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	if tip != "" {
		_, err = own.Run(ctx, "update-ref", "-d", ref, tip)
		return err
	}
	// Git sees the linked work trees' branches there, but not the main one's.
	if head, err := local(ctx, own.common, "symbolic-ref", "--quiet", "HEAD"); err == nil && strings.TrimSpace(head) == ref {
		if bare, err := local(ctx, own.common, "config", "--type=bool", "--get", "core.bare"); err != nil || strings.TrimSpace(bare) != "true" {
			return fmt.Errorf("cannot delete branch '%s': the main work tree has it checked out", branch)
		}
	}
	if _, err := own.Run(ctx, "branch", "-D", "--", branch); err != nil {
		return err
	}
	// As with git, what stays behind of its settings is no failure.
	if args, umask, err := own.ConfigEdit("--remove-section", "branch."+branch); err == nil {
		_, _ = own.run(ctx, umask, args...)
	}
	return nil
}

// SetUpstream says which branch this one follows, as git branch
// --set-upstream-to does.
func SetUpstream(ctx context.Context, dir, branch, upstream string, noLockWait bool) error {
	own, err := OwnFor(ctx, dir, "objects", "worktrees")
	if err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	own.NoLockWait = noLockWait
	if err := own.CopyFetch(ctx, dir); err != nil {
		return err
	}
	if _, err := own.Run(ctx, "branch", "--set-upstream-to="+upstream, "--", branch); err != nil {
		return err
	}
	return own.GiveUpstream(ctx, branch)
}

func isDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}
