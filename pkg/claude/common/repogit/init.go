package repogit

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/confine"
)

// Init makes an empty repository in a folder with an empty .git, whose remote
// origin has this address. Git writes nowhere else.
func Init(ctx context.Context, folder *confine.Folder, address string) error {
	path, err := folder.RealPath()
	if err != nil {
		return err
	}
	modes, err := hasModes(folder)
	if err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--object-format=sha1"}, // the user's default may be another
		{"config", "core.fileMode", strconv.FormatBool(modes)},
		{"remote", "add", "--", "origin", address},
	} {
		cmd := localCommand(ctx, path, nil, args...)
		if err := confine.Command(cmd, folder); err != nil && !errors.Is(err, confine.ErrUnavailable) {
			return err
		}
		if said, err := cmd.CombinedOutput(); err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(said)))
		}
	}
	return nil
}

// hasModes: a file there can be made executable. Git finds that out when it makes
// a repository, but within these bounds it can't change a mode.
func hasModes(folder *confine.Folder) (bool, error) {
	root, err := folder.Root()
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	const name = ".git/modes"
	if err := root.WriteFile(name, nil, 0o600); err != nil {
		return false, err
	}
	// Some file systems take the change and keep nothing of it.
	before, err := root.Lstat(name)
	if err != nil {
		return false, err
	}
	changed := root.Chmod(name, before.Mode().Perm()^0o100)
	after, err := root.Lstat(name)
	if err := errors.Join(err, root.Remove(name)); err != nil {
		return false, err
	}
	return changed == nil && (before.Mode()^after.Mode())&0o100 != 0, nil
}
