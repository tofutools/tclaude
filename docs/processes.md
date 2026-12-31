# Processes

A customer reports a bug. A tester reproduces it, a developer fixes it, and the same
tester checks the fix before the lead merges. Save that sequence once, then
start a new run for each bug. Each run keeps its own steps, decisions and results.

## Start here

Try a small change where you make both decisions.

In the dashboard:

1. In **Groups**, expand your team. Open **＋** on **Automations** and choose
   **New process**.
2. Under **Start from**, pick **Ask me first**. Check who will do the work
   and save the template to the group.
3. Choose **Automations › ＋ › ▶ Run a process…** in the group. Pick your copy
   and enter a task such as “Add a test for an empty shopping basket.”
4. Open the run. Read the question and choose **go** to start work or **stop**
   to end the run. When the developer finishes, review the test and accept it
   or send it back.

![Create Ask me first and open its first decision in the webshop group](assets/process-first.png)

<details markdown="1">
<summary>With commands</summary>

Run the first two commands in an existing group called `webshop`. Replace
`TEMPLATE` in the third command with the ID printed by `use`.

```bash
tclaude process templates builtin ls
tclaude process templates builtin use ask-me-first --group webshop
tclaude process run TEMPLATE --group webshop --param task="Add a test for an empty shopping basket."
tclaude process runs ls
```

</details>

> **You, to the Steward:**
> **“Draft a process for webshop. Ask me before a developer starts, then let me
> accept the result or send it back. Show me the steps before you run anything.”**

## Built-in ways of working

Each choice makes a copy for your group. Edit it freely.

| Start from | What happens |
| --- | --- |
| `ask-me-first` | You approve the task and the result. |
| `quick-change` | One developer makes and merges a change after another agent reviews it. |
| `bug-fix` | The tester who reproduced the bug verifies the fix. The lead merges. |
| `build-review-ship` | A developer opens a PR, a separate reviewer checks it and the lead ships it. |
| `plan-vet-build` | A planner and a usability reviewer check the approach first. Two independent reviewers check the result. [See the template](examples/ways-of-working.yaml). |
| `plan-fan-out` | The lead gives three developers separate parts and integrates their work. |
| `check-fix` | A tester runs the checks. If they fail, a developer fixes them and the tester tries again. |

## In the dashboard

**Automations › Processes** holds templates. **Groups › Automations** shows
the runs for that group. Open a run to see who's working, who's waiting and
what each step produced.

In the dashboard:

1. Open **Automations › Processes** and edit `release-train`.
2. Find **Checks pass?** and follow **no** to **Fix findings**. Check where the work goes next.

![Trace the path after a failed check](assets/process-open.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent process-templates ls
tclaude agent process-templates show TEMPLATE
```

</details>

> **You, to the Steward:**
> **“Read release-train and tell me what happens when checks fail. Leave the template as it is.”**

### Authoring templates

In **Steps**, give each step a brief and choose who does it. Use a role such as
`reviewer` if another team will reuse the process. In **Graph**, drag a step
onto a connecting line to insert it. Declare a parameter called `task` and use `{{ params.task }}` in the prompt to
insert the description you supply at the start.

Choose **✨ Describe it** to draft steps from a description. **Draft steps**
starts a model run after you approve access. To work together on the draft,
choose **With an agent › Ask the steward**. Review the changes before saving.

**Save to library** makes a template available across groups. Edits affect
future runs. An active run keeps the version it started with.

<details markdown="1">
<summary>Check a template from a file</summary>

```bash
tclaude agent process-templates ls
tclaude agent process-templates show TEMPLATE
tclaude agent process-templates validate --file template.yaml
```

If a save reports a stale source hash, read the latest version with `show`
and merge the other writer's changes before saving again.

</details>

### Review loops

Ask the reviewer to approve, request changes or escalate. Connect “request
changes” back to the developer. Set a limit, such as three rounds, and choose
what happens when the team reaches it. An escalation can fail the run, so
give the reviewer a clear condition for stopping.

### Sharing workflows

[Export a workflow](pwf.md#sharing-a-workflow) to reuse the steps elsewhere.
A [portable agent file](paf.md#carrying-workflows) can carry both the workflow
and agents for its roles.

## Running

Before starting **Quick change + one review**, check that its developer can
push to your repository. **The developer merges after approval.** Choose
**Ask me first** if you want to decide yourself.

Open **Groups › Automations** and look for the run that needs you. Select a step
to read its instructions, attempts and result. If it asks for a decision, read
the evidence and choose an answer. **Pause** holds the run for later.

<details markdown="1">
<summary>Follow a run with commands</summary>

Replace `RUN` with the ID from the first command.

```bash
tclaude process runs ls
tclaude process show RUN
tclaude process events RUN
tclaude process pause RUN
tclaude process resume RUN
```

</details>

### A run for a board task

On the task card, pick **⋯ › Run with a process…**. The title and brief become
the task input. Follow the current step on the card. Only one run can be active
for the task at a time.

| Run ends | Board task |
| --- | --- |
| Completed | Done |
| Failed | Blocked with the reason |
| Canceled | Stays as it was |

A task you closed yourself stays closed. Set a default process in **Board options › Way of working** to start it when someone takes or starts a new task.

## Run scope

Choose the team or agent before you start. Check every command before
authorizing its program profile. An authorized program can change files on
the machine. Review subprocesses too. Authorize only the profiles you expect
with `--authorize-program-profile` or the checkboxes on the start form.

| Scope | Where commands run |
| --- | --- |
| Group (`--group`) | The group's default working folder, with its default sandbox settings |
| Agent (`--agent`) | The agent's working folder, with its current sandbox settings |
| Neither | The daemon's working folder, unconfined |

**A group or agent with no OS sandbox can run commands unconfined too.**
Check [sandbox settings](sandboxing.md) before granting access.

## Oversight and escalation

If a step stalls, check its assignee first. Built-in processes can start a
worker for a missing role. A lead step waits for the group's lead or an owner.
The overseer hears about steps that wait too long.

<details markdown="1">
<summary>A step is blocked</summary>

Read the reason and the attempt number in **Groups**. Fix the cause and
choose **Retry**. Skip only when later steps can work without that result.
Cancel to stop the run.

```bash
tclaude process show RUN
tclaude process resolve-blocked RUN --node build --attempt 1 --action retry --note "Fixed the path"
```

Use the current step and attempt from the run. A retry can repeat side effects.

</details>

### A run is waiting for someone

| Waiting for | What you can do |
| --- | --- |
| An agent | Check the role, the group and the fallback. Under **Who**, choose whether to wait, spawn a worker or fail if nobody qualifies. |
| A person | Read the question and enter any requested outputs. A decision chooses a branch. A manual step asks you to do the work first. |
| A timer | Check the wake-up time. A wait step holds only its own branch. |

### Change one run

Pause before changing the remaining steps. Check what already happened,
especially external commands. To amend a run without changing the saved
template, save the printed plan as `run.yaml` and edit it before applying it.

<details markdown="1">
<summary>Amend the remaining steps</summary>

```bash
tclaude process amend RUN --print
```

Check the proposed handoff, then apply it and inspect the change log.

```bash
tclaude process amend RUN --file run.yaml --note "Ask the release lead before shipping"
tclaude process amend RUN --list
```

</details>

<details markdown="1">
<summary>The wrong person got the step</summary>

Open the run and review the step's role and assignee. Use **Reassign** on
an agent step to give it to the correct member. Check the original worker
for unfinished work before you ask anyone to repeat it. Change the template
too if future runs should use the new assignment.

</details>

## Crashes and reconciliation

After a restart, a command marked `needs_reconcile` may already have run.
**Check the result before retrying.** For example, look for the release on
the server before publishing it again.

```bash
tclaude process show RUN
tclaude process events RUN
```

- If you confirmed the outcome, use `tclaude process record-outcome RUN --node ship --outcome succeeded`
  or record `failed`. Failure can trigger an automatic retry.
- If it's safe to repeat the command, use `tclaude process reissue RUN --node ship`.
  This repeats the same attempt. Specify the node when several are pending.

The [group phase checklist](teams-at-scale.md) uses `tclaude agent process`.
Use `tclaude process` for runs.
