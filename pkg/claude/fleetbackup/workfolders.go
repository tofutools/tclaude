package fleetbackup

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"path/filepath"
)

// WorkFolder is a folder that agents or groups work in. Its files are not in
// the backup; where they came from is.
type WorkFolder struct {
	Path string `json:"path"`
	// Remote is the Git remote, without a login that its address held.
	Remote string `json:"remote,omitempty"`
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Main is the main checkout, for a folder that is a Git worktree of it.
	Main string `json:"main,omitempty"`
}

// workFolders lists the folders that the database's live agents and groups
// work in.
func workFolders(ctx context.Context, d *sql.DB) ([]string, error) {
	rows, err := d.QueryContext(ctx, `
		SELECT s.cwd FROM sessions s JOIN agents a ON a.current_conv_id = s.conv_id
			WHERE a.retired_at IS NULL AND s.cwd <> ''
		UNION SELECT default_cwd FROM agent_groups WHERE default_cwd <> '' AND archived_at IS NULL
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var folders []string
	for rows.Next() {
		var folder string
		if err := rows.Scan(&folder); err != nil {
			return nil, err
		}
		folders = append(folders, folder)
	}
	return folders, rows.Err()
}

// describeFolders asks Git where each folder came from. Git's absence, or a
// folder that is no repository, leaves only the path.
func describeFolders(ctx context.Context, folders []string) []WorkFolder {
	var out []WorkFolder
	seen := map[string]bool{}
	for len(folders) > 0 {
		folder := folders[0]
		folders = folders[1:]
		if seen[folder] {
			continue
		}
		seen[folder] = true
		f := describeFolder(ctx, folder)
		out = append(out, f)
		if f.Main != "" {
			folders = append(folders, f.Main)
		}
	}
	return out
}

func describeFolder(ctx context.Context, folder string) WorkFolder {
	f := WorkFolder{Path: folder}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	git := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", folder}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	common := git("rev-parse", "--path-format=absolute", "--git-common-dir")
	if common == "" {
		return f
	}
	f.Commit = git("rev-parse", "--verify", "-q", "HEAD")
	f.Branch = git("symbolic-ref", "-q", "--short", "HEAD")
	remote := git("config", "--get", "remote.origin.url")
	if remote == "" {
		if name, _, _ := strings.Cut(git("remote"), "\n"); name != "" {
			remote = git("config", "--get", "remote."+name+".url")
		}
	}
	f.Remote = withoutLogin(remote)
	if git("rev-parse", "--path-format=absolute", "--git-dir") != common && filepath.Base(common) == ".git" {
		f.Main = filepath.Dir(common)
	}
	return f
}

// withoutLogin removes the user and password from a web address. An SSH
// address keeps its user, which is no secret and is needed.
func withoutLogin(remote string) string {
	u, err := url.Parse(remote)
	if err != nil || u.User == nil {
		if err != nil && strings.Contains(remote, "@") && strings.Contains(remote, "://") {
			return ""
		}
		return remote
	}
	if u.Scheme == "ssh" || u.Scheme == "git+ssh" {
		u.User = url.User(u.User.Username())
	} else {
		u.User = nil
	}
	return u.String()
}

// MissingFolder is a working folder that is not on this machine.
type MissingFolder struct {
	Path string
	// Command brings it back, when Git knows how.
	Command string
}

// missingFolders lists the working folders that are not here, main checkouts
// before the worktrees that need them.
func missingFolders(folders []WorkFolder, paths *PathMap) []MissingFolder {
	var mains, rest []MissingFolder
	for _, f := range folders {
		here, _ := paths.Path(f.Path)
		if _, err := os.Stat(here); err == nil {
			continue
		}
		missing := MissingFolder{Path: here}
		switch {
		case f.Main != "":
			main, _ := paths.Path(f.Main)
			missing.Command = "git -C " + shellQuote(main) + " worktree add "
			if f.Branch != "" {
				missing.Command += shellQuote(here) + " " + shellQuote(f.Branch)
			} else {
				missing.Command += "--detach " + shellQuote(here) + " " + f.Commit
			}
			rest = append(rest, missing)
		case f.Remote != "":
			missing.Command = "git clone " + shellQuote(f.Remote) + " " + shellQuote(here)
			mains = append(mains, missing)
		default:
			rest = append(rest, missing)
		}
	}
	return append(mains, rest...)
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r > 127 || r != '/' && r != ':' && !isNameByte(byte(r)) }) && s[0] != '~' && s[0] != '-' {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
