package agentd

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
)

// maxSettingsFiles is how many files a repository's settings may be spread over.
const maxSettingsFiles = 20

// requireOwnSettings: the settings of an agent's repository are all in its git
// directory or its work tree. Git reads what include.path names with the daemon's
// rights, so for an agent in a sandbox that may not lead elsewhere, whether its
// condition holds now or not. root is the work tree, a path without links,
// gitDir its git directory, and common the one that was shown to be the agent's.
func requireOwnSettings(ctx context.Context, convID, root, gitDir, common string) *proxyFault {
	exempt, err := dirWriteProofCallerExempt(convID)
	if err != nil {
		return faultf(http.StatusInternalServerError, "io", "could not look up how you were started: %v", err)
	}
	if exempt {
		return nil
	}
	return refuseOthersSettings(ctx, root, gitDir, common)
}

// refuseOthersSettings is requireOwnSettings for an agent in a sandbox.
func refuseOthersSettings(ctx context.Context, root, gitDir, common string) *proxyFault {
	ctx, cancel := context.WithTimeout(ctx, gitProxyProbeTimeout)
	defer cancel()
	own := settingsPlaces{root: root, gitDir: canonicalProxyPath(gitDir), common: canonicalProxyPath(common)}
	// Git still knows the first two for remotes, from before it had settings: a file
	// each. Of the third it repeats what it can't read.
	for _, folder := range []string{own.common, own.gitDir} {
		if fault := refuseLinksOutOf(ctx, folder, "remotes", "branches", "info/grafts"); fault != nil {
			return fault
		}
	}
	files := []string{filepath.Join(own.common, "config"), filepath.Join(own.common, "config.worktree")}
	if own.gitDir != own.common {
		files = append(files, filepath.Join(own.gitDir, "config.worktree"))
	}
	for i := 0; i < len(files); i++ {
		if i == maxSettingsFiles {
			return faultf(http.StatusForbidden, "config_include_refused", "this repository's settings are spread over more than %d files", maxSettingsFiles)
		}
		more, fault := own.includes(ctx, files[i])
		if fault != nil {
			return fault
		}
		for _, file := range more {
			if !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	}
	return nil
}

// requireOwnRepository: what git says about the repository whose root is, is the
// repository's own, for an agent in a sandbox: its files, its settings, and its
// list of worktrees. Before git is asked, as its errors repeat lines of files.
func requireOwnRepository(ctx context.Context, convID, root string) *proxyFault {
	exempt, err := dirWriteProofCallerExempt(convID)
	if err != nil {
		return faultf(http.StatusInternalServerError, "io", "could not look up how you were started: %v", err)
	}
	if exempt {
		return nil
	}
	return refuseOthersRepository(ctx, root)
}

// refuseOthersRepository is requireOwnRepository for an agent in a sandbox.
func refuseOthersRepository(ctx context.Context, root string) *proxyFault {
	common, gitDir, fault := refuseOthersFiles(ctx, root)
	if fault != nil {
		return fault
	}
	return refuseOthersSettings(ctx, canonicalProxyPath(root), gitDir, common)
}

// refuseOthersFiles is refuseOthersRepository without the settings.
func refuseOthersFiles(ctx context.Context, root string) (common, gitDir string, fault *proxyFault) {
	common, err := repogit.Find(ctx, root)
	if err != nil {
		return "", "", faultf(http.StatusConflict, "repo_unresolved", "%v", err)
	}
	gitDir = canonicalProxyPath(repogit.WorktreeDir(root, common))
	common = canonicalProxyPath(common)
	for _, folder := range slices.Compact([]string{common, gitDir}) {
		if fault := refuseLinksOut(ctx, folder); fault != nil {
			return "", "", fault
		}
	}
	return common, gitDir, refuseOthersWorktrees(ctx, common)
}

// refuseOthersWorktrees: git's list repeats what stands in these files.
func refuseOthersWorktrees(ctx context.Context, common string) *proxyFault {
	folder := filepath.Join(common, "worktrees")
	if info, err := os.Lstat(folder); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return faultf(http.StatusConflict, "repo_unresolved", "could not look through the git directory: %v", err)
	} else if !info.IsDir() {
		return linkedOut(folder)
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return faultf(http.StatusConflict, "repo_unresolved", "could not look through the git directory: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&fs.ModeSymlink == 0 {
			continue // nothing to git
		}
		// Not all that's in there: it can hold whole submodules.
		var names []string
		for _, name := range []string{"gitdir", "locked", "HEAD", "commondir"} {
			names = append(names, "worktrees/"+entry.Name()+"/"+name)
		}
		if fault := refuseLinksOutOf(ctx, common, names...); fault != nil {
			return fault
		}
	}
	return nil
}

// settingsPlaces are where the settings of a repository may be; paths without links.
type settingsPlaces struct{ root, gitDir, common string }

func (p settingsPlaces) has(file string) bool {
	if slices.ContainsFunc([]string{p.root, p.gitDir, p.common}, func(folder string) bool { return sandboxpolicy.PathContainsOrEqual(folder, file) }) {
		return true
	}
	// include.path = ../.gitconfig is usual, and for a linked worktree that's in
	// the main one.
	return filepath.Base(p.common) == ".git" && filepath.Dir(file) == filepath.Dir(p.common)
}

var includeKey = regexp.MustCompile(`(?i)^include(if\..*)?\.path$`)

// includes are the files that a file of settings includes.
func (p settingsPlaces) includes(ctx context.Context, file string) ([]string, *proxyFault) {
	real, err := filepath.EvalSymlinks(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // it's nothing to git either
	}
	if err != nil || !p.has(real) {
		return nil, faultf(http.StatusForbidden, "config_include_refused",
			"this repository's settings file %s leads out of the repository", filepath.Base(file))
	}
	out, err := repogit.Ask(ctx, p.gitDir, "config", "--file", file, "--no-includes", "-z", "--get-regexp", `^include(if)?\.`)
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil // there is none
	}
	if err != nil {
		return nil, faultf(http.StatusInternalServerError, "config_probe_failed",
			"could not read this repository's settings in %s; refusing rather than assuming that they are its own", filepath.Base(file))
	}
	var files []string
	for entry := range strings.SplitSeq(out, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		if !includeKey.MatchString(key) || value == "" {
			continue
		}
		included, ok := p.included(file[:strings.LastIndex(file, "/")], value)
		if !ok {
			return nil, faultf(http.StatusForbidden, "config_include_refused",
				"this repository's %s sets %s to a file outside of the repository. For an agent in a sandbox, a repository's settings "+
					"have to be in its git directory or its work tree. Take that setting out, or put the file there", filepath.Base(file), key)
		}
		files = append(files, included)
	}
	return files, nil
}

// included is the file that value names in a file of the folder, as git finds it:
// neither is cleaned, as a link may come before a "..".
func (p settingsPlaces) included(folder, value string) (string, bool) {
	name := value
	switch {
	case strings.HasPrefix(value, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		name = home + "/" + value[2:]
	case strings.HasPrefix(value, "~"), strings.HasPrefix(value, "%("), strings.HasPrefix(value, ":("):
		return "", false // another user's home, git's own folder, or what a newer git may know
	case !filepath.IsAbs(value):
		// Not joined: what ".." is, comes after the links before it.
		name = folder + "/" + value
	}
	real, err := filepath.EvalSymlinks(name)
	if errors.Is(err, fs.ErrNotExist) {
		return filepath.Clean(name), p.has(filepath.Clean(name))
	}
	return name, err == nil && p.has(real)
}

// withoutLogin is a remote's address without the name and password in it, but for
// the plain name that ssh needs.
func withoutLogin(address string) string {
	scheme, rest, isURL := strings.Cut(address, "://")
	if !isURL {
		scheme, rest = "", address
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	at := strings.LastIndex(rest[:end], "@")
	if at < 0 {
		return address
	}
	ssh := !isURL || strings.EqualFold(scheme, "ssh")
	if ssh && !strings.ContainsAny(rest[:at], ":%@") {
		return address
	}
	if rest = rest[at+1:]; isURL {
		return scheme + "://" + rest
	}
	return rest
}
