# Set up your team

Give each new agent the same project instructions and save your model
and sandbox choices. Test both by starting one more agent.

**You need:** alice in the group `hello`, from [Start: one agent, then a team](start.md).

The Steward asks for approval before making these changes unless you’ve
already granted permission.

## 1. Give the group a startup context

What everybody in the group should know goes into its **startup context**: what the project is,
how you like work done, what to run before pushing.

> **You, to the Steward:**
> **“Everybody in hello should know: my-project is a small CLI in Go. Work on your own branch and
> open a pull request when it's ready. Run go test ./... before you push.”**

In the dashboard:

1. In **Groups**, open the **⚙** menu beside `hello` and choose **⚙ settings…**.
2. Write it under **Startup context**.
3. Click **Save settings**.

![The settings of the group hello, with three sentences about the project under Startup context](../assets/team-brief.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups set-context hello --file brief.md
```

</details>

New agents get the brief with their first task. Running agents receive it
after their next compaction. Send time-sensitive changes in Chat.

<details markdown="1">
<summary>What happens in a long task?</summary>

When an agent's context is full, its harness compacts the conversation into a summary, and the
brief may get lost in it. So tclaude sends it again after each compaction. That's
**Re-inject after compact** in the same dialog. Leave it at **identity + startup context**.

</details>

## 2. Save a spawn profile

Save your coding CLI, model, effort and sandbox settings as a **spawn profile**.

> **You, to the Steward:**
> **“Save a spawn profile named worker: Claude Code with high effort.”**

In the dashboard:

1. Open the spawn dialog of `hello`: the blue button with a person and a plus.
2. Set **Harness**, **Model** and **Effort** as you want them.
3. Click **Save as profile…**, beside **Profile** at the top.
4. Name it `worker`, and click **Save profile**.

![A new spawn profile named worker, with the harness Claude Code and high effort](../assets/team-profile.png)

<details markdown="1">
<summary>With commands</summary>

```bash
echo '{"name": "worker", "harness": "claude", "effort": "high"}' > worker.json
tclaude agent profiles create --file worker.json
tclaude agent profiles ls
```

</details>

The folder isn't in it: that comes from the group. And each agent you start in the dialog gets a
worktree of its own, named after it.

Does the editor warn that nothing confines the agent? Then see
[What may it touch?](../how-much-they-may-do.md#what-may-it-touch)

<details markdown="1">
<summary>What else can a profile hold?</summary>

Further down in the editor:

- **Initial msg**: a task that is filled in for you. Leave it empty in a profile for everyday use.
- **Profile context**: what each agent from this profile should know, on top of the group's
  startup context.
- **Auto focus**: whether the new agent's terminal opens in **Collab** right away. Turn it off if
  you start many.
- **Group context**: whether the agent gets the group's startup context. Keep it on.
- **Group owner**: whether the agent leads its group, as alice does.

To change a profile later, press **Ctrl K** (**⌘ K** on a Mac) and choose
**Manage spawn profiles…**.

</details>

## 3. Start an agent from the profile

> **You, to the Steward:**
> **“Start dave in hello with the worker profile, in a worktree of its own. It should go through
> the TODO comments and tell me which ones matter.”**

In the dashboard:

1. Open the spawn dialog of `hello`, and pick `worker` under **Profile**.
2. Write a **Name** and an **Initial msg**.
3. Click **Spawn**.

![The spawn dialog with the profile worker, the name dave and its task](../assets/team-start.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent spawn hello --profile worker --name dave --worktree dave \
  --initial-message "Go through the TODO comments and tell me which ones matter."
```

</details>

**Even faster:** make it the group's default, with **Spawn profile** in **⚙ settings…**. Or press
**Ctrl K** (**⌘ K** on a Mac) and type `spawn worker`, which opens the dialog with it.

[Group startup context](../agents-and-groups.md#group-startup-context) and
[Spawn profiles and roles](../spawning-and-lifecycle.md#spawn-profiles-and-roles) have all of it.

**Next:** [Keep agents going](keep-agents-going.md).
