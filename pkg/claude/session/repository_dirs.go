package session

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tofutools/tclaude/pkg/claude/common/repogit"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/harness"
)

// AccessNoticeReasonRepositoryNotOpened: a start in a folder with a .git goes on
// without write access to what the .git leads to.
const AccessNoticeReasonRepositoryNotOpened = "repository_not_opened"

// RepositoryDirs are those of dirs, the folders that a start in cwd would open for
// its repository, that the rules of its sandbox profiles leave it. What tclaude
// opens by itself is never more than they allow:
//   - A deny holds for the repository too. Only one that covers cwd as well doesn't
//     count: the start is below it, and gets less of its repository already.
//   - Where the rules open the inside of a git directory but not the folder around
//     it, the agent can enter a work tree there itself. Such an entry opens nothing.
func RepositoryDirs(rules []sandboxpolicy.FilesystemGrant, cwd string, dirs []string) (kept []string) {
	if len(dirs) == 0 {
		return nil
	}
	cwd = ruleSpelling(cwd)
	root := harness.RepositoryOf(cwd).Root
	for _, dir := range dirs {
		path := ruleSpelling(dir)
		rule := closestRule(rules, path)
		if path != cwd && (keptShut(rule, cwd) ||
			path != ruleSpelling(root) && rule.Access != sandboxpolicy.AccessWrite && opensEntries(rules, path)) {
			continue
		}
		kept = append(kept, dir)
	}
	return kept
}

// keptShut: rule is a deny that a start in cwd isn't below itself.
func keptShut(rule sandboxpolicy.FilesystemGrant, cwd string) bool {
	return rule.Access == sandboxpolicy.AccessDeny && !sandboxpolicy.PathContainsOrEqual(rule.Path, cwd)
}

// ruleSpelling is path as the profiles' rules spell it: without links, and on macOS
// in the case that the folder has.
func ruleSpelling(path string) string {
	if path = CanonicalSandboxPath(path); path == "" {
		return ""
	}
	return sandboxpolicy.CanonicalHostSpelling(path)
}

// opensEntries: a rule lets the agent write among the work trees that are entered in
// the repository, whose folder or bare git directory dir is.
func opensEntries(rules []sandboxpolicy.FilesystemGrant, dir string) bool {
	return slices.ContainsFunc([]string{filepath.Join(dir, ".git", "worktrees"), filepath.Join(dir, "worktrees")}, func(entries string) bool {
		return closestRule(rules, entries).Access == sandboxpolicy.AccessWrite ||
			slices.ContainsFunc(rules, func(rule sandboxpolicy.FilesystemGrant) bool {
				return !rule.IsRemapped() && rule.Access == sandboxpolicy.AccessWrite && sandboxpolicy.PathContainsOrEqual(entries, rule.Path)
			})
	})
}

// closestRule is the rule that decides about path, the zero one if none does.
func closestRule(rules []sandboxpolicy.FilesystemGrant, path string) (closest sandboxpolicy.FilesystemGrant) {
	strength := map[sandboxpolicy.Access]int{sandboxpolicy.AccessRead: 1, sandboxpolicy.AccessWrite: 2, sandboxpolicy.AccessDeny: 3}
	for _, rule := range rules {
		if rule.IsRemapped() || !sandboxpolicy.PathContainsOrEqual(rule.Path, path) {
			continue
		}
		if len(rule.Path) > len(closest.Path) || rule.Path == closest.Path && strength[rule.Access] > strength[closest.Access] {
			closest = rule
		}
	}
	return closest
}

func snapshotRules(snapshot *sandboxpolicy.Snapshot) []sandboxpolicy.FilesystemGrant {
	if snapshot == nil {
		return nil
	}
	return snapshot.Effective.Filesystem
}

// RepositoryNotice says why a sandboxed start in cwd can't write the repository
// that its .git leads to, and what to do; nil when there is nothing to say.
func RepositoryNotice(snapshot *sandboxpolicy.Snapshot, cwd string) *sandboxpolicy.AccessNotice {
	rules, repository := snapshotRules(snapshot), harness.RepositoryOf(cwd)
	var detail string
	if repository.Unknown != nil {
		var elsewhere *repogit.ElsewhereError
		if errors.As(repository.Unknown, &elsewhere) {
			if sandboxpolicy.PathContainsOrEqual(repository.Root, elsewhere.GitDir) || closestRule(rules, elsewhere.GitDir).Access == sandboxpolicy.AccessWrite {
				return nil
			}
			detail = elsewhereDetail(elsewhere)
		} else {
			detail = fmt.Sprintf("This agent may not be able to commit: which repository %s belongs to can't be told, so the sandbox opens none. "+
				"Git's files there can't be read, or aren't as they should be: %s", shown(repository.Root), printable(repository.Unknown.Error()))
		}
	} else if shut, rule := repositoryShut(rules, cwd, repository); shut {
		why := "opens only a part of its git directory"
		if rule.Access == sandboxpolicy.AccessDeny {
			why = "denies " + shown(rule.Path)
		}
		detail = fmt.Sprintf("This agent can't commit: %s belongs to the repository in %s, and the sandbox profile %s. "+
			"To let it commit, allow writing %s in the profile.", shown(repository.Root), shown(repository.CommonDir), why, shown(repository.CommonDir))
	}
	if detail == "" {
		return nil
	}
	return &sandboxpolicy.AccessNotice{
		Class: sandboxpolicy.AccessNoticeClassLaunch, Axis: "filesystem", Reason: AccessNoticeReasonRepositoryNotOpened,
		Effect: sandboxpolicy.AccessNoticeEffectNarrowed, Detail: detail,
	}
}

// repositoryShut: a start in cwd can't write one of its repository's git
// directories, by the profile's rule.
func repositoryShut(rules []sandboxpolicy.FilesystemGrant, cwd string, repository harness.Repository) (bool, sandboxpolicy.FilesystemGrant) {
	dirs := repository.WriteDirs()
	if len(dirs) == 0 {
		return false, sandboxpolicy.FilesystemGrant{}
	}
	cwd = ruleSpelling(cwd)
	open := []string{cwd}
	for _, dir := range RepositoryDirs(rules, cwd, dirs) {
		open = append(open, ruleSpelling(dir))
	}
	for _, dir := range []string{ruleSpelling(repository.CommonDir), ruleSpelling(repository.GitDir)} {
		rule := closestRule(rules, dir)
		if rule.Access == sandboxpolicy.AccessWrite {
			continue
		}
		if keptShut(rule, cwd) || !slices.ContainsFunc(open, func(d string) bool { return sandboxpolicy.PathContainsOrEqual(d, dir) }) {
			return true, rule
		}
	}
	return false, sandboxpolicy.FilesystemGrant{}
}

func elsewhereDetail(e *repogit.ElsewhereError) string {
	gitDir, why := e.GitDir, "doesn't name this folder as its work tree"
	if e.Linked {
		gitDir, why = e.Common, "has no work tree entered at this path"
	}
	detail := fmt.Sprintf("This agent can't commit: the .git in %s leads to the repository %s, which %s, so the sandbox doesn't open it. "+
		"Every start looks at this, also one of an agent that could commit here before. ", shown(e.Root), shown(gitDir), why)
	command := e.SayOnce()
	if command == "" || strings.ContainsFunc(command, unprintable) {
		return detail + fmt.Sprintf("If you set it up like that yourself, allow writing %s in the sandbox profile.", shown(gitDir))
	}
	return detail + fmt.Sprintf("If you set it up like that yourself, say so once, outside the sandbox, and start the agent again: %s  Or allow writing %s in the sandbox profile.",
		command, shown(gitDir))
}

func unprintable(r rune) bool { return !unicode.IsPrint(r) }

// shown is path as a text may have it.
func shown(path string) string {
	if strings.ContainsFunc(path, unprintable) {
		return strconv.Quote(path)
	}
	return path
}

func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unprintable(r) {
			return ' '
		}
		return r
	}, text)
}

// NoteRepository puts the RepositoryNotice of a start into its snapshots, in place
// of an earlier start's, and gives its text; "" when there is nothing to say, as
// with no sandbox to keep the start from the repository.
func NoteRepository(h *harness.Harness, harnessBuiltinMode string, implementation sandboxpolicy.Implementation, cwd string,
	snapshots ...*sandboxpolicy.Snapshot) string {
	var notice *sandboxpolicy.AccessNotice
	if opensRepository(h, harnessBuiltinMode, implementation, cwd) {
		var rules *sandboxpolicy.Snapshot
		if len(snapshots) > 0 {
			rules = snapshots[0]
		}
		notice = RepositoryNotice(rules, cwd)
	}
	for _, snapshot := range snapshots {
		if snapshot == nil {
			continue
		}
		notices := slices.DeleteFunc(slices.Clone(snapshot.Effective.AccessNotices), func(n sandboxpolicy.AccessNotice) bool {
			return n.Reason == AccessNoticeReasonRepositoryNotOpened
		})
		if notice != nil {
			notices = append(notices, *notice)
		}
		snapshot.Effective.AccessNotices = notices
	}
	if notice == nil {
		return ""
	}
	return notice.Detail
}

// opensRepository: the start has a sandbox that is opened for its repository.
func opensRepository(h *harness.Harness, harnessBuiltinMode string, implementation sandboxpolicy.Implementation, cwd string) bool {
	switch {
	case h == nil || implementation == sandboxpolicy.ImplementationOff || implementation == sandboxpolicy.ImplementationResourceOnly:
		return false
	case implementation.UsesTclaudeLayer():
		return tclaudeLayerWrapsPane(h.Name)
	case h.Name == harness.DefaultName:
		return harness.ResolveClaudeSandboxEnabled(harnessBuiltinMode, cwd).State.Active()
	}
	return spawnSandboxUsesGitWriteDirs(h.Name, harnessBuiltinMode)
}
