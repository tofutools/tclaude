package gitwork

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
)

// Clone makes a repository at path, a folder that is empty or not there yet, from
// the one at address: an empty one, and then the steps of a pull. When nothing
// could be fetched, path is as it was; from then on what is there stays.
func Clone(ctx context.Context, address, path string) (done Updated, err error) {
	if plain() {
		said, err := runPlain(ctx, filepath.Dir(path), append(Worktree{}.plainEnv(), fromEnv(logins...)...), "clone", "--quiet", "--", address, path)
		if err != nil {
			return clonedPlain(ctx, path, plainError("clone", err, said, "error: "))
		}
		done.Begun = true
		return done, nil
	}
	made := false
	if err := os.Mkdir(path, 0o755); err == nil {
		made = true
	} else if !errors.Is(err, fs.ErrExist) {
		return done, err
	}
	folder, err := confine.Open(path)
	if err != nil {
		return done, err
	}
	defer func() { _ = folder.Close() }()
	inside, err := folder.Root()
	if err != nil {
		return done, err
	}
	defer func() { _ = inside.Close() }()
	if files, err := fs.ReadDir(inside.FS(), "."); err != nil {
		return done, err
	} else if len(files) > 0 {
		return done, fmt.Errorf("%s is not empty", path)
	}
	if err := inside.Mkdir(".git", 0o755); err != nil { // from here on it's ours to remove
		return done, err
	}

	const name = "origin"
	if err = repogit.Init(ctx, folder, address); err == nil {
		done.Fetched, err = remote(ctx, path, name, func(l *looked, t *transfer) error {
			return t.fetch(ctx, l, name, false, "--tags")
		})
	}
	if err != nil {
		err = errors.Join(err, inside.RemoveAll(".git"))
		if made {
			_ = os.Remove(path) // only if it's empty
		}
		return done, err
	}
	done.Begun = true
	branches, err := repogit.Ask(ctx, path, "for-each-ref", "--count=1", "refs/remotes/"+name+"/")
	if err != nil || branches == "" { // an empty repository has no branch to be on
		return done, err
	}
	branch, asked, err := DefaultBranch(ctx, path, name)
	done.Add(asked)
	if err != nil {
		return done, err
	}
	upstream := "refs/remotes/" + name + "/" + branch
	if _, err := repogit.Ask(ctx, path, "check-ref-format", upstream); err != nil {
		return done, err
	}
	if err := SetRemoteHead(ctx, path, name, branch); err != nil {
		return done, err
	}
	fetched := done.Fetched
	done, err = Update{Root: path, Branch: branch, Upstream: upstream, Switch: true, Create: true}.Do(ctx)
	done.Add(fetched)
	done.Begun = true
	return done, err
}

// clonedPlain is what a git clone that failed has left. Git takes back what it
// made, but not when it was stopped, nor a repository that lacks only files.
func clonedPlain(ctx context.Context, path string, failed error) (done Updated, err error) {
	if ctx.Err() != nil {
		failed = ctx.Err()
	}
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		return done, failed
	}
	short, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if _, err := repogit.Resolve(short, path, "HEAD"); err != nil {
		return done, fmt.Errorf("%w; a part of it is left in %s, which has to go before another try", failed, path)
	}
	done.Begun = true
	return done, failed
}
