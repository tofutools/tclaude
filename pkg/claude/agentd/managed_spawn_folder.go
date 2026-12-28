package agentd

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tofutools/tclaude/pkg/claude/common/db"
	"github.com/tofutools/tclaude/pkg/claude/common/sandboxpolicy"
	"github.com/tofutools/tclaude/pkg/claude/daemon/core"
	"github.com/tofutools/tclaude/pkg/claude/harness"
	"github.com/tofutools/tclaude/pkg/claude/resumeprovenance"
	"github.com/tofutools/tclaude/pkg/claude/session"
)

// The write proof of a start that nobody asks for right now: a schedule, a
// trigger or a process step starts the agent, on behalf of the agent that owns
// it (its owner).
//
// An agent that starts another one shows with a file that it can write in the
// folder itself (spawn_dir_proof.go). Nobody is there to do so here, so the
// daemon answers the same question from what it recorded and enforces itself:
// the rules of the owner's own sandbox. They are asked anew for each start, as
// they were at the owner's launch and as its next launch would get them, and
// both have to allow it. After a yes the daemon writes the proof files, so
// everything behind that is the same as for any other start.
//
// Of an owner that runs in its harness's own sandbox the daemon doesn't see all
// rules, as some are in the user's settings of that harness. There only the
// folder that the owner was launched in counts (with its Git repository, which
// the launch lets it write too, and without hidden folders below), and only for
// a worker in the same sandbox, which reads the same user settings.

const (
	launchDirRestrictedKind = "launch_dir_restricted"
	trustDirRestrictedKind  = "trust_dir_restricted"
)

func launchDirRestricted(format string, args ...any) *spawnFailure {
	return &spawnFailure{Status: http.StatusForbidden, Kind: launchDirRestrictedKind, Msg: fmt.Sprintf(format, args...)}
}

// howToFixLaunchDir is what can be done about a folder that the owner may not start agents in.
const howToFixLaunchDir = "Change the folder of the group (its default directory), or let the operator own this"

// ownerProvesLaunchDirs decides whether a worker with p may start on behalf of
// ownerConv ("" is the operator, who may start one anywhere) in p's folder. It
// gives the folders, symlinks resolved, that the start needs a proof for, none
// when it needs none, and pins p's folder to its resolved path.
func ownerProvesLaunchDirs(ownerConv string, p *spawnParams) ([]string, *spawnFailure) {
	if ownerConv == "" {
		return nil, nil
	}
	ioFailure := func(err error) *spawnFailure {
		return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: err.Error()}
	}
	dirs, gitCommonDir := []string{p.Cwd}, ""
	if spawnUsesPinnedGitCommonDir(p.Harness, p.HarnessBuiltinMode, p.SandboxImplementation) {
		var err error
		if gitCommonDir, err = harness.GitCommonDir(p.Cwd); err != nil {
			return nil, ioFailure(err)
		}
		dirs = appendUniqueDirs(dirs, spawnRepositoryWriteDirs(p.Cwd, gitCommonDir, "")...)
	}
	sibling, err := defaultSiblingWorktreeTrust(p.Harness, p.Cwd, gitCommonDir)
	if err != nil {
		return nil, ioFailure(err)
	}
	trusts := p.TrustDir && !sibling
	if trusts && !callerOwnedDirTrust(ownerConv, p.Cwd) {
		return nil, &spawnFailure{Status: http.StatusForbidden, Kind: trustDirRestrictedKind, Msg: fmt.Sprintf(
			"the worker's spawn profile asks to trust the folder %s (trust_dir), which an agent may only for the folder "+
				"that it was launched in and those below%s. Turn trust_dir off in the profile, change the folder of the group "+
				"(its default directory), or let the operator own this", p.Cwd, ownerRunsIn(ownerConv))}
	}
	if !trusts && !childSandboxGrantsDirWrite(p.Harness, p.HarnessBuiltinMode, p.SandboxImplementation) {
		return nil, nil
	}
	exempt, err := dirWriteProofCallerExempt(ownerConv)
	if err != nil {
		return nil, ioFailure(err)
	}
	if exempt {
		return nil, nil
	}
	resolved, mapping, err := resolveDirWriteProofDirs(dirs)
	if err != nil {
		return nil, &spawnFailure{Status: http.StatusBadRequest, Kind: "invalid_cwd", Msg: err.Error()}
	}
	writes, fail := loadOwnerWrites(ownerConv)
	if fail != nil {
		return nil, fail
	}
	if fail := writes.admitsWorker(p, mapping[p.Cwd]); fail != nil {
		return nil, fail
	}
	for _, dir := range resolved {
		if writes.allow(dir) {
			continue
		}
		if dir != mapping[p.Cwd] {
			return nil, launchDirRestricted("an agent that starts in %s gets write access to its Git repository in %s too, "+
				"where the owner can't write%s. %s", p.Cwd, dir, ownerRunsIn(ownerConv), howToFixLaunchDir)
		}
		where := p.Cwd
		if dir != p.Cwd {
			where += " (which is " + dir + ")"
		}
		return nil, launchDirRestricted("the owner can't write in the folder %s itself, so no agent may start there for it%s. %s",
			where, ownerRunsIn(ownerConv), howToFixLaunchDir)
	}
	p.Cwd = mapping[p.Cwd]
	return resolved, nil
}

// ownerRunsIn says for a refusal where the owner was launched.
func ownerRunsIn(ownerConv string) string {
	sess, err := db.FindSessionByConvID(ownerConv)
	if err != nil || sess == nil || strings.TrimSpace(sess.Cwd) == "" {
		return ""
	}
	return " (the owner runs in " + sess.Cwd + ")"
}

// ownerWrites is where an agent in a sandbox can write.
type ownerWrites struct {
	sandbox spawnLineageSandbox
	layer   bool
	// launched are the folders that its launch itself lets it write.
	launched []string
	// rules are the rules of its sandbox at its launch, and those that its next
	// launch would get.
	rules     [][]sandboxpolicy.FilesystemGrant
	protected []string
}

func loadOwnerWrites(ownerConv string) (*ownerWrites, *spawnFailure) {
	ioFailure := func(err error) *spawnFailure {
		return &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: "read the owner's sandbox: " + err.Error()}
	}
	sess, err := db.FindSessionByConvID(ownerConv)
	if err != nil {
		return nil, ioFailure(err)
	}
	if sess == nil {
		return nil, launchDirRestricted("it is not known where the owner of this can write, as it has no recorded launch. " +
			"Start the owner once, or let the operator own this")
	}
	w := &ownerWrites{}
	if w.sandbox, err = spawnLineageParentSandbox(ownerConv); err != nil {
		return nil, ioFailure(err)
	}
	w.layer = w.sandbox.Implementation.UsesTclaudeLayer()
	if !childSandboxGrantsDirWrite(w.sandbox.Harness, w.sandbox.HarnessBuiltinMode, string(w.sandbox.Implementation)) {
		return nil, launchDirRestricted("the owner's own sandbox is read-only, so no agent that can write may start for it. " +
			"Let the operator own this")
	}
	if w.protected, err = sandboxpolicy.ProtectedPaths(); err != nil {
		return nil, ioFailure(err)
	}
	cwd, gitDirs, err := ownerLaunchFolders(sess, w.sandbox)
	if err != nil {
		return nil, ioFailure(err)
	}
	if cwd == "" {
		return nil, launchDirRestricted("the folder that the owner of this was launched in (%s) isn't there any more, or is another one now. "+
			"Start the owner again, or let the operator own this", sess.Cwd)
	}
	w.launched = appendUniqueDirs([]string{cwd}, gitDirs...)

	stored, err := db.AgentEffectiveSandboxConfigForConv(ownerConv)
	if err != nil {
		return nil, ioFailure(err)
	}
	snapshots := []*sandboxpolicy.Snapshot{stored}
	if stored != nil {
		now, fail := parentSandboxBound(ownerConv, stored)
		if fail != nil {
			return nil, fail
		}
		snapshots = append(snapshots, &now)
	}
	for _, snapshot := range snapshots {
		gitDirs := gitDirs
		if session.SandboxDenyCoversPath(snapshot, cwd) {
			// Such a launch doesn't get the whole repository, and how much of
			// it isn't recorded.
			gitDirs = nil
		}
		spec, err := session.BuildTclaudeLayerLaunchSpec(session.TclaudeLayerLaunchInput{
			HarnessName: w.sandbox.Harness, Cwd: cwd, GitWriteDirs: gitDirs, Snapshot: snapshot,
		})
		if err != nil {
			return nil, launchDirRestricted("where the owner of this can write could not be worked out from its sandbox: %v", err)
		}
		w.rules = append(w.rules, hostWriteRules(spec.Effective))
	}
	return w, nil
}

// ownerLaunchFolders is the folder that sess was launched in and the Git
// folders that the launch let it write, each only as long as it is still the one
// that it was then: a link or another folder put in its place is one that the
// launch never gave. "" when the folder is not that one any more.
func ownerLaunchFolders(sess *db.SessionRow, sandbox spawnLineageSandbox) (cwd string, gitDirs []string, err error) {
	still := func(path string) bool { return path != "" && resolveTrustRootPath(path) == filepath.Clean(path) }
	launchedIn, repository := strings.TrimSpace(sess.Cwd), (*resumeprovenance.GitIdentity)(nil)
	if raw := strings.TrimSpace(sess.ResumeProvenance); raw != "" {
		provenance, err := resumeprovenance.Decode(raw)
		if err != nil {
			return "", nil, fmt.Errorf("decode its recorded launch: %w", err)
		}
		if !provenance.Cwd.Still() {
			return "", nil, nil
		}
		launchedIn, repository = provenance.Cwd.Path, provenance.Repository
	}
	if !still(launchedIn) {
		return "", nil, nil
	}
	if repository != nil && repository.Dir.Still() && repository.CommonDir.Still() && spawnUsesPinnedGitCommonDir(sandbox.Harness, sandbox.HarnessBuiltinMode, string(sandbox.Implementation)) {
		for _, dir := range harness.GitWorktreeWriteDirsForIdentity(repository.CommonDir.Path, repository.Dir.Path) {
			if still(dir) {
				gitDirs = append(gitDirs, dir)
			}
		}
	}
	return filepath.Clean(launchedIn), gitDirs, nil
}

// hostWriteRules are the rules of a sandbox in terms of the host's folders. What
// lies under another folder mounted there, or under a scratch filesystem, is
// not the host's folder of that path.
func hostWriteRules(effective sandboxpolicy.EffectiveProfile) []sandboxpolicy.FilesystemGrant {
	var rules []sandboxpolicy.FilesystemGrant
	for _, grant := range effective.Filesystem {
		if grant.IsRemapped() {
			grant = sandboxpolicy.FilesystemGrant{Path: grant.GuestPath(), Access: sandboxpolicy.AccessDeny}
		}
		rules = append(rules, grant)
	}
	for _, mount := range effective.Tmpfs {
		rules = append(rules, sandboxpolicy.FilesystemGrant{Path: mount.Path, Access: sandboxpolicy.AccessDeny})
	}
	return rules
}

// allow says whether the owner can write in dir, whose symlinks are resolved.
func (w *ownerWrites) allow(dir string) bool {
	if slices.ContainsFunc(w.protected, func(p string) bool { return sandboxpolicy.GuardContainsOrEqual(p, dir) }) {
		return false
	}
	if !w.layer && !slices.ContainsFunc(w.launched, func(root string) bool { return sandboxpolicy.PathContainsOrEqual(root, dir) }) {
		return false
	}
	for _, rules := range w.rules {
		if access, covered := sandboxpolicy.EffectiveAccessAt(rules, dir); !covered || access != sandboxpolicy.AccessWrite {
			return false
		}
	}
	return true
}

// admitsWorker refuses a worker in dir (its folder, symlinks resolved) that
// would not keep to rules of the owner that the daemon doesn't see: those of
// the harness's own sandbox.
func (w *ownerWrites) admitsWorker(p *spawnParams, dir string) *spawnFailure {
	if w.layer {
		return nil
	}
	// The harnesses keep folders like .git, .claude and .codex in a workspace
	// from being written, each its own list. The first of the launch folders
	// that dir lies in decides: the owner itself may run in a worktree below a
	// hidden folder of its repository. Git's own data, whatever its folder is
	// called, is no place to start in.
	for i, root := range w.launched {
		rel, err := filepath.Rel(root, dir)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		checkout := i == 0 || slices.ContainsFunc(w.launched, func(dir string) bool {
			return sandboxpolicy.PathContainsOrEqual(filepath.Join(root, ".git"), dir)
		})
		if !checkout || slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), func(name string) bool { return name != "." && strings.HasPrefix(name, ".") }) {
			return launchDirRestricted("the owner runs in the sandbox of %s itself, which may protect hidden folders and those of Git like %s, so no agent may start there for it. %s",
				w.sandbox.Harness, p.Cwd, howToFixLaunchDir)
		}
		break
	}
	implementation, err := sandboxpolicy.NormalizeImplementation(p.SandboxImplementation)
	if err == nil && !implementation.UsesTclaudeLayer() && harnessOrDefault(p.Harness) == w.sandbox.Harness {
		return nil
	}
	return launchDirRestricted("the owner runs in the sandbox of %s itself, so only agents of %s in that same sandbox may start for it. "+
		"Use such a spawn profile, or let the operator own this", w.sandbox.Harness, w.sandbox.Harness)
}

// mintDirWriteProof writes proof files under a fresh token into dirs, which the
// daemon knows to be proved. The launch that carries them removes them.
func mintDirWriteProof(dirs []string) (string, error) {
	token := newDirWriteProofToken()
	if token == "" {
		return "", errors.New("no random token")
	}
	for i, dir := range dirs {
		f, err := os.OpenFile(filepath.Join(dir, dirWriteProofFilePrefix+token), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			err = f.Close()
		}
		if err != nil {
			cleanupDirWriteProofMarkers(token, dirs[:i+1])
			return "", err
		}
	}
	return token, nil
}

// launch starts the planned worker, with the write proof that its owner's
// sandbox stood for.
func (m *managedSpawn) launch() (*core.SpawnOutcome, *spawnFailure) {
	p := m.params
	if len(m.proofDirs) > 0 {
		token, err := mintDirWriteProof(m.proofDirs)
		if err != nil {
			return nil, &spawnFailure{Status: http.StatusInternalServerError, Kind: "io", Msg: "write the proof for the worker's folder: " + err.Error()}
		}
		p.DirWriteProofToken, p.CwdWriteProofToken = token, token
		p.DirWriteProofDirs, p.CleanupDirWriteProof = m.proofDirs, true
	}
	out, fail := executeSpawn(m.group, p)
	if fail != nil {
		// A launch that is refused before it takes over the files leaves them.
		cleanupDirWriteProofMarkers(p.DirWriteProofToken, p.DirWriteProofDirs)
	}
	return out, fail
}
