# Give two agents separate branches

<a id="work-in-parallel-with-worktrees"></a>

Two agents in one folder trip over each other: both edit the same file, or one switches the
branch under the other. With a **git worktree**, each has a folder of its own, on its own branch
of the same repository.

**You need:** the group `hello` from [Start: one agent, then a team](start.md), in a git
repository with at least one commit.

## 1. Start an agent on its own branch

Let's have `greeter` edit the README while `checker` writes tests. Start both from `main`.

> **You, to the Steward:**
> **“Start greeter in hello, in a worktree of its own. It should add a short greeting to the
> README and commit it.”**

In the dashboard:

1. In **Groups**, open **hello** and click the person with a plus on the **Agents** line. Enter `greeter` under **Name**
   and “Add a short greeting to the README and commit it” under **Initial msg**.
2. Check **Worktree**. Choose **+ create new worktree…** to get a separate folder.
   Choosing an existing worktree reuses its files. Choosing no worktree uses the
   working directory above.
3. Leave **Sync worktree branch with name** on so **New branch** reads `greeter`.
   To choose a different branch name, turn sync off first. Pick `main` under
   **Base branch**. If the repository has no remote, clear **Fetch latest worktree base**.
4. Click **Spawn**.

![The end of the spawn dialog: a new worktree, with the new branch greeter from main](../assets/tree-start.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent spawn hello --name greeter --worktree greeter --worktree-base main \
  --initial-message "Add a short greeting to the README and commit it."
```

</details>

The new folder is next to your project, for example `my-project-greeter`. Your Steward asks for
your OK before it starts or retires an agent, unless you allowed it more.

## 2. Have several at work

Click the person with a plus in `hello` again. Name the second agent `checker` and ask it to
“Add a test for a missing configuration file and commit it.” Choose **+ create new
worktree…** again. Check that **New branch** reads `checker` and **Base branch**
still reads `main`, then click **Spawn**.

In **Groups → ▾ view → Columns**, show **Branch** and **CWD**. Look for
`greeter` and `checker` on different branches in different folders. To check
both from one place, run this in the original repository:

```bash
git worktree list
```

Look for a line ending in `[greeter]` and another ending in `[checker]`. Each
agent starts with the files from the base commit. Review and merge each branch
to bring both changes into `main`.

<details markdown="1">
<summary>Start the second agent with a command</summary>

```bash
tclaude agent spawn hello --name checker --worktree checker --worktree-base main \
  --initial-message "Add a test for a missing configuration file and commit it."
```

</details>

Here's another team with two branches. Once bob and carol open pull requests,
the **Branch** column also shows the requests and their checks.

![Three agents in Groups: bob and carol, each on a branch of its own with a pull request, and alice on main](../assets/tree-two.png)

You don't have to start them one by one: a lead gives its workers a worktree each when you ask
it to, as alice does in [Start](start.md#3-a-team).

## 3. Clean up

Is a branch merged? Then retire its agent, and the worktree that was made for it goes too.

> **You, to the Steward:**
> **“greeter's branch is merged. Retire it, with its worktree.”**

In the dashboard:

1. Click the bin on greeter's row.
2. **Also delete the git worktree + branch** is ticked. Click **Retire**.

![The question before greeter is retired, with its worktree and branch ticked](../assets/tree-retire.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent retire greeter
```

</details>

- **A branch that isn't merged is kept.** One that was squash-merged counts as not merged.
- **Changes that aren't committed would be lost.** The dialog says so when there may be any, and
  the command stops and names them.
- **Files that git ignores go too**, without a word.

<details markdown="1">
<summary>Are old worktrees left?</summary>

Open the group's **⚙** menu and choose **🧹 cleanup worktrees…**. It lists all worktrees of
the group's repositories, and has ticked those that are safe to remove. Each row says why. Look
before you tick another one: its uncommitted changes would be lost, and an agent that is only
stopped can't go on without its folder.

**Also delete the feature branch** deletes the branches too, when their commits are merged or
pushed. A branch with the only copy of its commits has a tick of its own.

</details>

<details markdown="1">
<summary>A worktree for yourself, in the terminal</summary>

These work without the dashboard, in your project's folder:

```bash
tclaude worktree add fix/readme      # a worktree, and a session in it
tclaude worktree ls
tclaude worktree rm fix/readme -D    # removes it, and its merged branch
```

</details>

[Worktrees](../worktrees.md) and
[Spawning an agent](../spawning-and-lifecycle.md#spawning-an-agent) have all of it, also for a
repository with many projects.

**Next:** [Link two machines](../federation-setup.md), or the
[Dashboard](../dashboard.md) with all its tabs.
