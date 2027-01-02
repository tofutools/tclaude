# Worktrees

Keep your feature open while you fix a bug. Give the fix its own branch and directory. Commit anything the second session needs first. Uncommitted edits stay in the original checkout.

## Creating a worktree

```bash
# New branch + worktree + session
tclaude worktree add feat/my-feature

# Base it on another branch (default: main/master)
tclaude worktree add feat/my-feature --from-branch develop

# Copy an existing conversation into the new worktree
tclaude worktree add feat/my-feature --from-conv abc12345

# Create only — no session
tclaude worktree add feat/my-feature -d
```

`worktree add` creates the branch if needed, adds a worktree at
`../<repo>-<branch>` (slashes in the branch name become `--`; `-p/--path`
overrides), optionally copies a conversation over (`--from-conv`, with `-g`
to search globally), and then starts a session in the new directory unless
`-d/--detached` is set.

The launched session resolves its harness the same way a bare `tclaude`
does: global default spawn profile first, then an installed harness from
`PATH` (Claude Code preferred). It is not pinned to any harness. `worktree add`
takes no harness or model flags of its own; to force a specific harness,
create the worktree detached and launch explicitly:

```bash
tclaude worktree add feat/my-feature -d
tclaude session new -C ../myrepo-feat--my-feature --harness codex
```

Agent spawns can also create their worktree at spawn time with `tclaude
agent spawn --worktree` and friends — see
[Spawning](spawning-and-lifecycle.md). A sandboxed agent cannot write the
folder that holds its repository, so this is how an agent gets a sibling
worktree: the daemon creates it on the agent's behalf.

A repository whose git directory lies elsewhere (`git init --separate-git-dir`)
has to name its work tree once, or tclaude makes no worktree of it:
`git config core.worktree <path of the work tree>`. Linked worktrees and
submodules say so by themselves.

### Hooks and filters of the repository

<details markdown="1">
<summary>How checkout handles repository hooks and filters</summary>

When tclaude itself runs git (a worktree for an agent, a pull or sync from the
dashboard), that happens outside the sandbox, with your rights. A hook, or a
filter, SSH command or LFS setting from the repository's own config, runs there
only once you allow it:

- What was left out is named where it happens, with **Look and allow**: in the
  form for a new agent before you start it, in the git dialog, and in the answer
  of `tclaude agent spawn` (`git_left_out` with `--json`). Nothing waits for it.
- The dialog shows the whole content, what changed since you last allowed it, and
  what it seems to call besides itself. What it calls runs too, also the
  repository's other hooks, scripts and filters, and can change without a new
  question.
- An approval is for that repository, with all its worktrees, and exactly that
  content. Changed content is off again. What is longer than 64 KiB or isn't
  text can't be allowed, nor can a filter that has `%f` inside a command (below).
- Only you can allow it, in the dashboard of the machine that has the repository:
  no agent and no linked machine can.
- **Config → Git & forges** lists what waits for you, and what is allowed, with **Take back**.
- If your agents run without a sandbox anyway, **Run repositories' hooks and
  filters without asking** in the same place turns the question off for all repositories.
  It is off by default; whoever can write in a repository then decides what runs
  there with your rights, and git puts the names of files into commands as they are.

Your own git settings (`~/.gitconfig`, `/etc/gitconfig`) and Git LFS's usual
setup aren't asked about.

Your own global post-checkout hook (`core.hooksPath` in `~/.gitconfig`) runs for
`tclaude worktree add` on your command line, not for worktrees that the daemon
makes. A filter of your own `~/.gitconfig` runs in an empty folder, not in the new
worktree: one that names a file of the repository fails there, and its files stay
as they are stored. Git LFS works as usual.

For an agent in a sandbox, what a partial clone or Git LFS lacks is fetched only
from the remotes that the [Git proxy](proxies.md) allows, and LFS's files only from
the server of the remote itself. Otherwise a partial clone's worktree isn't made,
and LFS's files stay as they are stored. The operator can add the remote, or make
the worktree.

A filter gets a file's name (`%f`) only as an argument of its own: `tool %f`,
`tool "%f"` or `tool --name=%f`. One that has it elsewhere, in `sed s/x/%f/` or
`sh -c "tool %f"`, doesn't run. Put such a line into a script and give that `%f`.

A filter's `smudge` and `clean` lines go together: it runs only when both are
allowed, since git compares the files that it has written with what is stored.

</details>

## Restoring a worktree

```bash
tclaude worktree restore feat/my-feature
```

`restore` recreates a removed worktree from the local branch, or — when the
branch only exists on the remote — fetches it and creates a tracking branch
first. Like `add`, it then starts a session in the restored directory unless
`-d` is set, through the same harness resolution.

## Listing and removing

```bash
tclaude worktree ls        # path / branch / commit table (-v for more)
tclaude worktree rm feat/my-feature
tclaude worktree rm feat/my-feature -D    # also delete the branch, if merged
```

`rm` accepts a branch name or a path and refuses to remove a worktree with
uncommitted changes unless `-f/--force` is passed. `-f` also skips the
confirmation and discards those changes, and with `-D` it deletes an unmerged
branch too.

## Dashboard cleanup sweep

Agents come and go, and some leave a worktree behind. Find and remove the leftovers in the [dashboard](dashboard.md):

1. Open the group's `⚙` menu and choose **cleanup worktrees…**.
2. Check the ticks. Clean worktrees with no agent, or only retired ones, start ticked unless Git finds unpublished commits. Look closer where a row says **Git signals unavailable**.
3. Click **Remove**. Local feature branches go too, when tclaude can verify that their commits are on the upstream, or on the base branch if there's no upstream left.

![The cleanup of group hello: the worktree of the retired agent greeter is ticked, the main checkout can't be](assets/worktree-cleanup.png)

**Removing a worktree discards its uncommitted changes and untracked files.** The separate **Also delete** box, off from the start, can lose commits that exist nowhere else. An offline agent can't resume in a worktree you've removed.

For all groups at once, open the Groups tab's own `⚙` menu, choose **clean up**, then **Review worktrees across all groups…**.

<details markdown="1">
<summary>What the list shows, and how it decides what to tick</summary>

The sweep resolves repositories from group default directories and members'
recorded directory history, then lists all linked worktrees in those
repositories. This finds retired/deleted-agent leftovers and worktrees you
created by hand, including siblings outside the selected group. Rows show
paths, branches, agent associations, and uncommitted-change badges where
checked for cleanup. When tclaude can't tell whether a
worktree has changes, it shows the badge too. It can also do so for a file that a
filter other than Git LFS stores in another form.

Rows also show local Git signals: **merged** (the checkout commit is an
ancestor of the base), **unpublished** commit counts, **upstream gone**, and
last activity. Base selection uses the locally recorded `origin/HEAD`, then
local `main` or `master`. Nothing is fetched. With an upstream, unpublished
means commits ahead of that locally recorded upstream; without a surviving
upstream, it means commits absent from base. These counts may be conservative
if a remote branch was deleted. Squash/rebase merges are not detected as
merged; patch equivalence is not checked. Missing refs or scan timeouts show
**Git signals unavailable** rather than a successful comparison.

**Potentially dangling** filters to non-main worktrees with no running agent
that are merged or have had no activity for 30 days, with the reason shown.
Activity is the newer of the last commit time and checkout directory mtime;
it is a heuristic (editing an existing file need not update directory mtime).
Offline-agent worktrees can appear here and still need review for resume.
The filter changes visibility only, not selection. Git probes have a shared
five-second budget per repository to keep large scans bounded.

Discovery never deletes anything. Clean orphans and clean retired-agent
worktrees are pre-ticked unless unpublished commits are detected; dirty worktrees, worktrees belonging to other offline
agents, and live-agent worktrees start unticked. Review the selection before
removing it: removal is forced, so selecting a dirty worktree discards its
uncommitted changes. Removing an offline agent's worktree also breaks its
resume from that directory. **Also delete the feature branch** is checked by
default and deletes removed worktrees' local branches once their commits are
on the recorded upstream, or on the base if no upstream survives; untick it to keep them all. A selected branch whose commits
exist nowhere else, or can't be checked, is kept. The dialog lists those
branches with their commit counts behind a separate, unticked **Also delete**
option, which permanently loses the listed commits, and changing the selection
clears it. `main` and `master` branches are always kept.

The daemon acts only on the selected paths and re-validates them against Git
and live-agent state at execution time. It refuses the main checkout and any
worktree occupied by a running agent, including agents in other groups or
agents that started after the preview. **⟳ rescan** refreshes the preview.
Separate, pre-ticked stale Git record entries prune bookkeeping only, without
removing checkout directories or branches.

This repo-wide sweep is separate from the associated-worktree cleanup offered
when retiring or deleting an agent: that one removes the worktree that was
created for the agent, and others it worked in only if you tick them, while the sweep lets you review leftovers across the repositories
without retiring or deleting agents.

</details>

## Switching between worktrees

<details markdown="1">
<summary>Switch a running session and check its directory</summary>

`switch` (aliases `s`, `checkout`, `c`) prints the target worktree's path. A
subprocess cannot change your shell's directory, so actually cd-ing needs a
small shell wrapper — source the one for your shell from the repo's
`scripts/` directory:

=== "Zsh"

    Add to `~/.zshrc`:

    ```bash
    source /path/to/tclaude/scripts/tclaude-worktree-switch.zsh
    ```

=== "Bash"

    Add to `~/.bashrc`:

    ```bash
    source /path/to/tclaude/scripts/tclaude-worktree-switch.bash
    ```

=== "Fish"

    Add to `~/.config/fish/config.fish`:

    ```fish
    source /path/to/tclaude/scripts/tclaude-worktree-switch.fish
    ```

The wrapper intercepts `tclaude worktree switch` (and its aliases), runs the
real command, and `cd`s to the printed path on success; every other tclaude
invocation passes through untouched. Then:

```bash
tclaude worktree switch feat/my-feature
tclaude worktree s main
```

</details>

## Worktrees and sessions

Each worktree is its own project directory, so sessions launched in it index
their conversations there: `tclaude conv ls` inside a worktree shows that
branch's history, and the conversation copied in by `--from-conv` resumes in
the worktree, not the original checkout. Sessions in different worktrees of
the same repo run fully in parallel — separate checkouts, separate
conversation histories, no shared working tree to trip over.

## From the conversation browser

In [conversation watch mode](conversations.md#watch-mode), `W` creates a
worktree from the selected conversation: it prompts for a branch name, then
creates the worktree with that conversation copied into it.

## Example workflow

```bash
tclaude worktree add feat/auth-refactor
# ... work in the new session ...

# Urgent bug? Second worktree, second session, no stashing
tclaude worktree add fix/critical-bug --from-branch main

tclaude worktree switch feat/auth-refactor
tclaude worktree switch fix/critical-bug

tclaude worktree rm fix/critical-bug -D
tclaude worktree ls
```
