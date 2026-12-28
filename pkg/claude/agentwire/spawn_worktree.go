package agentwire

import "github.com/tofutools/tclaude/pkg/claude/common/gitallow"

// WorktreePrepareRequest asks agentd for the worktree on Branch in the
// repo containing Repo, creating it when no worktree is checked out on
// that branch yet. Base names the branch a NEW branch is cut from
// (blank = the repo's default branch); it is ignored when the branch
// already exists. Repo may be any path inside the target repo; blank
// falls back to the daemon's own working directory.
//
// WriteProofToken carries the answer to a dir write-proof challenge —
// filled in transparently by DaemonRequestWithWriteProof, never by hand.
type WorktreePrepareRequest struct {
	Repo string `json:"repo,omitempty"`
	// CallerCwd stands in for a blank Repo after the group's default
	// directory, the same order a blank spawn cwd resolves in.
	CallerCwd       string `json:"caller_cwd,omitempty"`
	Group           string `json:"group,omitempty"`
	Branch          string `json:"branch"`
	Base            string `json:"base,omitempty"`
	WriteProofToken string `json:"write_proof_token,omitempty"`
}

// WorktreePrepareResponse is the resolved worktree. Created distinguishes
// a freshly cut worktree from one that already existed on the branch, and
// DiscardToken (set only for a fresh one) names it for a later discard
// call, so a caller whose spawn then fails can undo exactly what this
// request did — and nothing else.
type WorktreePrepareResponse struct {
	Path         string `json:"path"`
	Branch       string `json:"branch"`
	Created      bool   `json:"created"`
	DiscardToken string `json:"discard_token,omitempty"`
	// LaunchDir is where a spawn into the request's group with a blank cwd
	// would land, so the caller can tell an in-place worktree from a
	// monorepo sub-repo without reading the group's default directory.
	LaunchDir string `json:"launch_dir,omitempty"`
	GitOutcome
}

// GitOutcome says what of a repository's own didn't do its work when tclaude made a worktree of it. The
// worktree is there all the same.
type GitOutcome struct {
	// Programs are the hooks and filters that did not run, because the operator hasn't allowed them;
	// AllowURL is where the operator can.
	Programs []gitallow.Note `json:"git_left_out,omitempty"`
	AllowURL string          `json:"git_left_out_url,omitempty"`
	// Count stands alone in an answer to a linked machine: how many, without paths and names.
	Count  int                `json:"git_left_out_count,omitempty"`
	Failed []GitProgramFailed `json:"git_failed,omitempty"`
	// LFSMissing: files that Git LFS keeps elsewhere couldn't be fetched, and git's placeholders are in
	// their place. Why is for this machine's operator only: it can hold the remote's address.
	LFSMissing    bool   `json:"git_lfs_missing,omitempty"`
	LFSMissingWhy string `json:"git_lfs_missing_why,omitempty"`
}

// GitProgramFailed is an allowed hook or filter that failed. Output is for this machine's operator only:
// it ran with their rights.
type GitProgramFailed struct {
	Kind     gitallow.Kind `json:"kind"`
	Name     string        `json:"name"`
	ExitCode int           `json:"exit_code"` // -1: it didn't start, or was stopped
	Output   string        `json:"output,omitempty"`
}

// WorktreeDiscardRequest takes back a worktree prepared earlier in this
// daemon's lifetime, addressed by the token that created it.
type WorktreeDiscardRequest struct {
	Token string `json:"token"`
}

// WorktreeDiscardResponse reports what the teardown actually removed.
// BranchDeleted is true only when the daemon cut the branch itself for
// this worktree — a branch that already existed outlives the discard.
type WorktreeDiscardResponse struct {
	Removed       bool `json:"removed"`
	BranchDeleted bool `json:"branch_deleted"`
}
