package agentd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/common/gitwork"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

const groupRepositoryCloneTimeout = 20 * time.Minute

var githubRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// groupRepositoryClone is the optional dashboard-only workspace provisioning
// request shared by blank-group creation and template instantiation. The
// daemon deliberately derives the actual remote URL from the canonical
// owner/repo identity plus the selected transport; it never executes a
// caller-supplied command or forwards arbitrary git options.
type groupRepositoryClone struct {
	Repository  string `json:"repository"`
	Transport   string `json:"transport"`
	Destination string `json:"destination"`
	Attach      bool   `json:"attach,omitempty"`
}

type preparedGroupRepositoryClone struct {
	CloneURL    string
	WebURL      string
	Label       string
	Destination string
}

// prepareGroupRepositoryClone validates and normalises without touching the
// filesystem. Only GitHub is supported by the first UI iteration; accepting
// its common copy/paste URL shapes keeps the input friendly while the strict
// owner/repo result keeps clone destinations and attachment URLs predictable.
func prepareGroupRepositoryClone(raw *groupRepositoryClone) (*preparedGroupRepositoryClone, error) {
	if raw == nil {
		return nil, nil
	}
	repository := strings.TrimSpace(raw.Repository)
	repository = strings.TrimPrefix(repository, "github.com/")
	repository = strings.TrimPrefix(repository, "https://github.com/")
	repository = strings.TrimPrefix(repository, "http://github.com/")
	repository = strings.TrimPrefix(repository, "ssh://git@github.com/")
	repository = strings.TrimPrefix(repository, "git@github.com:")
	repository = strings.TrimSuffix(strings.TrimSuffix(repository, "/"), ".git")
	if !githubRepositoryPattern.MatchString(repository) {
		return nil, errors.New("repository must be a GitHub owner/repo name or GitHub clone URL")
	}
	transport := strings.ToLower(strings.TrimSpace(raw.Transport))
	var cloneURL string
	switch transport {
	case "ssh":
		cloneURL = "git@github.com:" + repository + ".git"
	case "https":
		cloneURL = "https://github.com/" + repository + ".git"
	default:
		return nil, errors.New("clone transport must be ssh or https")
	}
	destination, err := resolveGroupDefaultCwd(raw.Destination)
	if err != nil {
		return nil, err
	}
	if destination == "" {
		return nil, errors.New("clone destination is required")
	}
	if destination == filepath.Dir(destination) {
		return nil, errors.New("clone destination must not be a filesystem root")
	}
	if info, err := os.Lstat(destination); err == nil {
		if !info.IsDir() {
			return nil, fmt.Errorf("clone destination already exists and is not a directory: %s", destination)
		}
		entries, readErr := os.ReadDir(destination)
		if readErr != nil {
			return nil, fmt.Errorf("cannot inspect clone destination %s: %v", destination, readErr)
		}
		if len(entries) != 0 {
			return nil, fmt.Errorf("clone destination already exists and is not empty: %s", destination)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("cannot inspect clone destination %s: %v", destination, err)
	}
	return &preparedGroupRepositoryClone{
		CloneURL:    cloneURL,
		WebURL:      "https://github.com/" + repository,
		Label:       repository,
		Destination: destination,
	}, nil
}

var runGroupRepositoryClone = gitwork.Clone

// cloneGroupRepository creates missing parent directories and clones. When
// nothing could be fetched, the destination is as it was, for another try. When
// the files couldn't all be written, the repository stays, and the error says
// where it is.
func cloneGroupRepository(plan *preparedGroupRepositoryClone) error {
	if plan == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(plan.Destination), 0o755); err != nil {
		return fmt.Errorf("create clone parent directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), groupRepositoryCloneTimeout)
	defer cancel()
	done, err := runGroupRepositoryClone(ctx, plan.CloneURL, plan.Destination)
	if done.NoUpstream != nil {
		slog.Warn("git: could not set the upstream after a clone", "repo", plan.Destination, "error", done.NoUpstream)
	}
	tellOperatorOfGit("the clone of "+plan.Label, gitOutcomeWithoutText(worktree.Added{LeftOut: done.LeftOut, Failed: done.Failed}))
	err = errors.Join(err, done.NotFetched)
	switch {
	case err == nil:
		return nil
	case !done.Begun && errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = fmt.Errorf("git clone timed out after %s: %w", groupRepositoryCloneTimeout, err)
	default:
		err = fmt.Errorf("git clone failed: %w", err)
	}
	if done.Begun {
		return fmt.Errorf("%w. The repository is in %s, but not everything was done there; look at it, and use it as an existing directory", err, plan.Destination)
	}
	return err
}
