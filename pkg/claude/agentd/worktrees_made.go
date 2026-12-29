package agentd

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/worktree"
)

// With an agent, the worktree that was made for it is removed. Agents work in
// others too: in one that was there before, or by moving. Those stay, unless the
// operator picks them; see otherAgentWorktrees.

// recordWorktreeMade keeps that the daemon made the worktree at path, and for
// whom: the agent of caller, or the operator. Without the record it's a worktree
// like any other, so a failure is only logged.
func recordWorktreeMade(repo, branch, path, caller string) {
	path = cleanClaimDir(path)
	err := db.RecordWorktreeMade(db.WorktreeMade{
		Path: path, Repo: cleanClaimDir(repo), Branch: branch, Inode: worktree.IdentityOf(path).Inode(),
		MadeBy: worktreeMaker(caller), MadeAt: time.Now(),
	})
	if err != nil {
		slog.Warn("worktree: not recorded; it isn't removed with its agent", "path", path, "error", err)
	}
	goBackground(forgetWorktreesGone)
}

func worktreeMaker(caller string) string {
	if isHumanCloneCaller(caller) {
		return ""
	}
	if agent, err := db.AgentIDForConv(caller); err == nil && agent != "" {
		return agent
	}
	return caller
}

// bindWorktreeMade says that the worktree in which agentID starts was made for it:
// maker had it made, and nobody else started there before.
func bindWorktreeMade(agentID, maker string, dirs ...string) {
	for _, dir := range dirs {
		if dir = cleanClaimDir(dir); dir == "" {
			continue
		}
		if made, err := db.WorktreeMadeAt(dir); err != nil || made == nil || !stillMade(*made) {
			continue
		}
		bound, err := db.BindWorktreeMade(dir, worktree.IdentityOf(dir).Inode(), maker, agentID)
		if err != nil {
			slog.Warn("worktree: not bound to its agent; it isn't removed with it", "path", dir, "agent", agentID, "error", err)
		}
		if bound {
			return
		}
	}
}

// stillMade: what is there now is the worktree that was made, not another one at the
// same path. That one can get the same inode; but its .git is written only when a
// worktree is made, or repaired after a move.
func stillMade(made db.WorktreeMade) bool {
	id := worktree.IdentityOf(made.Path)
	return id.Inode() == made.Inode && id.Written().Unix() <= made.MadeAt.Unix()
}

// worktreeOfTheGroup: one that several agents are to share is made for none of them.
func worktreeOfTheGroup(dirs ...string) {
	for _, dir := range dirs {
		dir = cleanClaimDir(dir)
		if made, err := db.WorktreeMadeAt(dir); err == nil && made != nil && made.AgentID == "" {
			forgetWorktreeMade(*made)
		}
	}
}

func forgetWorktreeMade(made db.WorktreeMade) {
	if err := db.ForgetWorktreeMade(made.Path, made.Inode); err != nil {
		slog.Warn("worktree: its record stays", "path", made.Path, "error", err)
	}
}

// forgetWorktreesGone drops the records of the worktrees that are gone, whoever
// removed them. Only their repository says so: a folder that is missing can be on a
// disk that isn't there for the moment.
func forgetWorktreesGone() {
	all, err := db.WorktreesMade()
	if err != nil {
		slog.Warn("worktree: could not read which were made", "error", err)
		return
	}
	for _, made := range all {
		if _, err := os.Lstat(made.Path); os.IsNotExist(err) {
			if wts, err := listWorktreesInFn(made.Repo); err == nil && !slices.ContainsFunc(wts, func(wt worktree.WorktreeInfo) bool { return wt.Path == made.Path }) {
				forgetWorktreeMade(made)
			}
		}
	}
}

// registeredWorktree is what repo's list says of the worktree at path. When the
// list can't be read, that one isn't on it.
func registeredWorktree(repo, path string) (worktree.WorktreeInfo, bool) {
	if repo == "" {
		return worktree.WorktreeInfo{}, false
	}
	wts, err := listWorktreesInFn(repo)
	if err != nil {
		return worktree.WorktreeInfo{}, false
	}
	i := slices.IndexFunc(wts, func(wt worktree.WorktreeInfo) bool { return wt.Path == path })
	if i < 0 {
		return worktree.WorktreeInfo{}, false
	}
	return wts[i], true
}

// inspectAgentWorktree is the worktree that was made for the agent, as it is now.
// Shared is left to the callers; see resolve.
func inspectAgentWorktree(convID string) agentWorktreeView {
	none := agentWorktreeView{Kind: "none"}
	agent, err := db.AgentIDForConv(convID)
	if err != nil {
		return none
	}
	made, err := db.WorktreesMadeFor(agent)
	if err != nil {
		slog.Warn("worktree: could not read which was made for the agent", "conv", convID, "error", err)
		return none
	}
	for _, m := range made {
		wt := none
		if _, err := os.Lstat(m.Path); err == nil {
			st := inspectWorktreeFn(m.Path)
			if st.Kind != "linked" || st.Root != m.Path || !stillMade(m) {
				continue // something else is there now
			}
			wt = agentWorktreeView{Path: st.Root, Branch: st.Branch, Kind: st.Kind, Identity: st.Identity}
		} else if reg, ok := registeredWorktree(m.Repo, m.Path); ok && !reg.IsMain {
			// The folder is gone, its registration isn't.
			wt = agentWorktreeView{Path: reg.Path, Branch: reg.Branch, Kind: "linked", RepoRoot: m.Repo, Identity: worktree.IdentityOf(m.Path)}
		} else {
			continue
		}
		wt.Sandboxed = agentSandboxed(convID)
		wt.OutOfReach = wt.Sandboxed && wt.RepoRoot == "" && !agentCouldWriteIn(convID, agent, wt.Path)
		return wt
	}
	return none
}

// agentSandboxed: also when it can't be told.
func agentSandboxed(convID string) bool {
	exempt, err := dirWriteProofCallerExempt(convID)
	return err != nil || !exempt
}

// agentCouldWriteIn: an agent in a sandbox could write in the worktree at path that
// was made for it, by what was recorded at its last start: where it started, the
// worktree it was given, and its sandbox profiles as they were then. Its session can
// be pruned; then that it was made for it is what is known, and it's enough.
func agentCouldWriteIn(convID, agentID, path string) bool {
	sess, err := db.FindSessionByConvID(convID)
	if err != nil {
		return false
	}
	if sess == nil {
		return true
	}
	if !childSandboxGrantsDirWrite(sess.Harness, sess.HarnessBuiltinMode, sess.SandboxImplementation) {
		return false
	}
	started, err := recordedStartupDir(sess)
	if err != nil {
		return false
	}
	started = cleanClaimDir(started)
	given, err := db.GetAgentStartupSnapshot(agentID)
	if err != nil {
		return false
	}
	// Every launch opens these two, whatever its profiles say.
	if started == path || given != nil && cleanClaimDir(given.WorktreePath) == path {
		return true
	}
	policy, err := db.AgentEffectiveSandboxConfigForConv(convID)
	if err != nil {
		return false
	}
	var grants []sandboxpolicy.FilesystemGrant
	if policy != nil {
		grants = slices.Clone(policy.Effective.Filesystem)
	}
	if started != "" {
		grants = append(grants, sandboxpolicy.FilesystemGrant{Path: started, Access: sandboxpolicy.AccessWrite})
	}
	access, _ := sandboxpolicy.EffectiveHostAccessAt(grants, path)
	return access == sandboxpolicy.AccessWrite
}

// Why another worktree is offered with an agent.
const (
	worktreeStartedIn = "started"
	worktreeEditedIn  = "edited"
)

// otherAgentWorktrees are the worktrees in which the agent was started or edited
// last, and that weren't made for it.
//
// Where it edited is what its hooks say. For an agent in a sandbox, only one of
// the repository that it was started in counts.
func otherAgentWorktrees(convID string, own agentWorktreeView) []agentWorktreeView {
	sandboxed := agentSandboxed(convID)
	loc := agentwire.ResolveLocation(convID)
	started := loc.StartupDir
	if sess, err := db.FindSessionByConvID(convID); err == nil && sess != nil {
		if physical, err := recordedStartupDir(sess); err == nil && physical != "" {
			started = physical
		}
	}
	var others []agentWorktreeView
	offer := func(why, dir string) {
		if dir == "" || sandboxed && !withoutLinks(dir) {
			return
		}
		st := inspectWorktreeFn(dir)
		if st.Kind != "linked" || st.Root == own.Path ||
			slices.ContainsFunc(others, func(wt agentWorktreeView) bool { return wt.Path == st.Root }) {
			return
		}
		wt := agentWorktreeView{Path: st.Root, Branch: st.Branch, Kind: st.Kind, Identity: st.Identity,
			Sandboxed: sandboxed, Why: why, KeepBranch: true}
		if sandboxed && why == worktreeStartedIn && st.Root != filepath.Clean(dir) {
			return
		}
		if sandboxed && why == worktreeEditedIn {
			if _, ok := registeredWorktree(started, st.Root); !ok {
				return
			}
		}
		if worktreeOfOthers(wt) != "" {
			return
		}
		others = append(others, wt)
	}
	offer(worktreeStartedIn, started)
	offer(worktreeEditedIn, loc.EditDir)
	return others
}

// withUnsaved looks for changes that removing wt would lose.
func (v agentWorktreeView) withUnsaved() agentWorktreeView {
	if v.Kind == "linked" && worktreeOfOthers(v) == "" {
		v.Unsaved = worktreeDirtyFn(v.Path)
	}
	// Nothing unsaved is lost that wasn't said.
	v.Unsure = v.Why != "" && !v.Unsaved
	v.Clean = v.Unsure
	return v
}

// asShown is v when the operator was shown it without unsaved changes, as
// expected_unsaved=0 says. ok is false when there are some now.
func (v agentWorktreeView) asShown(query url.Values) (_ agentWorktreeView, ok bool) {
	if query.Get("expected_unsaved") != "0" {
		return v, true
	}
	v.Clean = true
	return v, !v.withUnsaved().Unsaved
}

// id tells what was shown of a worktree from anything else, also when only its
// branch changed, or something unsaved came since.
func (v agentWorktreeView) id() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q %q %s %t", v.Path, v.Branch, v.Identity, v.Unsaved))
	return hex.EncodeToString(sum[:12])
}

// chosenOthers are the other worktrees of the agent that the operator ticked, by
// their ids. ok is false when one isn't as it was shown.
func chosenOthers(convID string, excluding map[string]bool, claims agentWorktreeClaimSnapshot, ids []string) (chosen []agentWorktreeView, ok bool) {
	if len(ids) == 0 {
		return nil, true
	}
	others := claims.resolveOthers(convID, inspectAgentWorktree(convID), excluding)
	for _, id := range ids {
		i := slices.IndexFunc(others, func(wt agentWorktreeView) bool { return wt.id() == id && wt.Removable() })
		if i < 0 {
			return nil, false
		}
		if !slices.ContainsFunc(chosen, func(wt agentWorktreeView) bool { return wt.Path == others[i].Path }) {
			chosen = append(chosen, others[i])
		}
	}
	return chosen, true
}

func (s agentWorktreeClaimSnapshot) resolveOthers(convID string, own agentWorktreeView, excluding map[string]bool) []agentWorktreeView {
	others := otherAgentWorktrees(convID, own)
	for i, wt := range others {
		others[i] = s.withClaims(wt, excluding).withUnsaved()
	}
	return others
}

const otherWorktreeChanged = "a worktree changed since it was shown; look again and retry"

// notMadeForIt is the note for a worktree that stays because nobody picked it.
func notMadeForIt(wt agentWorktreeView) string {
	if wt.OfMany {
		return notMadeForThem + wt.NotMade
	}
	return "worktree kept — " + wt.NotMade + " wasn't created for this agent; the dashboard's worktree cleanup can remove it"
}

const notMadeForThem = "worktree kept, not created for it: "

// warnNotMadeForThem says once for many agents, by their notes, what can be done
// about the worktrees that stay.
func warnNotMadeForThem(details []string) []string {
	n := 0
	for _, detail := range details {
		n += strings.Count(detail, notMadeForThem)
	}
	switch n {
	case 0:
		return nil
	case 1:
		return []string{"1 worktree stays, as it wasn't created for its agent; the dashboard's worktree cleanup can remove it"}
	}
	return []string{fmt.Sprintf("%d worktrees stay, as they weren't created for their agents; the dashboard's worktree cleanup can remove them", n)}
}

// forgetIfGone drops the record of a worktree that was just removed.
func forgetIfGone(path string) {
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return
	}
	if made, err := db.WorktreeMadeAt(path); err == nil && made != nil {
		forgetWorktreeMade(*made)
	}
}
