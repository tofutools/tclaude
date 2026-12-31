# Group task boards

Open **Groups → Task board** to see who has the next job. For a first handoff, follow
[Give a task to an agent](taskboard-guide.md#give-a-task-to-an-agent).

> **You, to the Steward:**
> “Find the checkout tasks that are waiting on me. Show me the questions and the screenshots.”

## Find a task

Use your own group in place of `crew`. Start with the list, then use an ID
from it in place of `tk_4f0a` to see the brief and activity.

```bash
tclaude agent taskboard ls crew
tclaude agent taskboard ls crew --mine
tclaude agent taskboard show tk_4f0a
tclaude agent taskboard activity tk_4f0a
```

If the task is missing, try
`ls crew --backlog` for deferred work or `ls crew --all` for closed work.
[Archived tasks](#lifecycle-and-retention) disappear from both.

### A link to a task's card

Share `http://127.0.0.1:<port>/groups?card=<task-id>:<group>` with someone using the same
local dashboard. The board focuses the card. Press **Enter** to open it.

In the dashboard:

1. Open the group’s taskboard and find the card with a comment.
2. Open it to read the latest update before assigning work.

![Read the conversation on a task](assets/taskboard-see.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent taskboard ls crew
```

</details>

> **You, to the Steward:**
> **“Find the newsletter task in crew. Read the comments and summarize the next step.”**

## Stages and statuses

**Stage** tells you where to look. **Status** tells you whether work can continue.
For example, a blocked task can still be first in **Next**.

| Put work here | When |
| --- | --- |
| Ideas (`idea`) | You want to discuss it. New tasks start here by default. |
| Next (`next`) | Someone can take it. Order matters here. |
| Backlog (`backlog`) | It can wait. The board skips it when starting work. |

Block an open task to record a delay. Mark it **done** when finished or **dropped** when
you take it off the board. Reopening restores its stage unless you pick another one.

<details markdown="1">
<summary>Queue, park or reopen a task</summary>

Pick the command that fits the task's current stage. Only a closed task can reopen.

```bash
tclaude agent taskboard add crew "Check guest checkout" --next
tclaude agent taskboard move tk_4f0a --top
tclaude agent taskboard backlog tk_4f0a
tclaude agent taskboard promote tk_4f0a
tclaude agent taskboard reopen tk_4f0a --next
```

`promote` brings a backlog item to the top of Ideas. Use `move tk_4f0a --stage next`
to queue it directly.

</details>

## Assigning and reporting

One person or agent holds a task at a time. Assigning it to a group member starts
work and sends the brief. **Use `--hold` to reserve it for later.** The assignee gets
a short notice and can start it when ready.

```bash
tclaude agent taskboard assign tk_4f0a --to cleo --hold
```

When Cleo is ready, she runs `tclaude agent taskboard start tk_4f0a`.

An agent can also `take` an unassigned task. Only the current assignee can report.

```bash
tclaude agent taskboard report done --task tk_4f0a --note "Guest checkout passed on mobile"
```

### When work stops

| What you see | What to do |
| --- | --- |
| Stalled | Check the assignee's last activity. By default five idle minutes without a report flag a started task. |
| Three failed attempts | Read the failure notes. Each failed report returns the task. The third blocks it. Fix the cause and unblock to reset the count. |
| `not_assignee` | Check `show` for the new assignee and pass them your findings in a comment. |
| A full lane | Finish or move work before starting another task. Check the board's work-in-progress limits. |

<details markdown="1">
<summary>Record a blocker and resume work</summary>

```bash
tclaude agent taskboard block tk_4f0a --reason "Waiting for a test account"
tclaude agent taskboard comment add tk_4f0a "Account ready. See the attached run." --attach run.log
tclaude agent taskboard unblock tk_4f0a
```

</details>

### Questions for the operator

Ask on the task so the next assignee can see the decision in its activity.
Use `--block` when work depends on the answer.

```bash
tclaude agent taskboard ask-operator tk_4f0a "Which layout?" --attach a.png --attach b.png --option A --option B
tclaude agent taskboard answer tk_4f0a --pick B
```

In the dashboard:

1. Open the task and choose an assignee.
2. Check the new owner on the board.

![Assign a task to a teammate](assets/taskboard-assign.png)

## Bring the brief together

- **From chat**, add `--thread po_…` when creating a task. The [thread](chat-reference.md#tasks-of-a-thread) shows its progress.
- **From a tracker**, use `--ref` for a link or import several issues with `tclaude agent taskboard add crew --from-linear LIN-1,LIN-2`.
- **For files**, use `attach tk_4f0a spec.md`. The assignee sees the list in the brief and can download it with `attachments tk_4f0a --save ./specs`.
- **For a release**, group the tasks under an epic. Assign the individual tasks. Run `tclaude agent taskboard epics crew` to see progress.

## Board options

Give review its own column when you need to see what’s waiting for approval.
Hide a column to clear it from view, or cordon it to stop new work entering it.

```bash
tclaude agent taskboard columns add crew "In review"
tclaude agent taskboard move tk_4f0a --stage in-review
tclaude agent taskboard columns cordon crew in-review
tclaude agent taskboard columns uncordon crew in-review
```

### Carrying a board's setup

Group exports, clones and [templates](teams-at-scale.md#group-templates) carry the
options, custom columns and hidden or cordoned columns. Each new group starts with
an empty board.

## Permissions

To assign someone else, an agent needs `taskboard.assign`. To edit another
member's brief or reorder the queue it needs `taskboard.write`.

Members can read their group's board (`taskboard.read`) and normally take tasks
and track their own work (`taskboard.own`). Check the **writer list** if only some
members can take work. Owners and the operator retain access.

<details markdown="1">
<summary>Restrict who can take work</summary>

`tclaude agent groups set-taskboard-writers crew cleo` limits ordinary member
access to Cleo. Check explicit grants too. Group-wide or unscoped
`taskboard.write`, `taskboard.assign` and `taskboard.own` can bypass the lock.
An assignment grant restricted to specific targets still respects the lock.

</details>

## Across linked nodes

To let a local team read **crew** on **bob**, first [link the nodes](federation.md).
Then check both ends if the board is missing.

1. On bob, grant the local node `taskboard.read` scoped to `group=crew`.
2. In the local group's permissions, grant `taskboard.read` scoped to `peer=bob/crew`.

Moving a task requires `taskboard.transfer` on the destination group.
Use `move-to-group tk_4f0a crew@bob --clone` to keep the original too.

## Lifecycle and retention

Done and dropped tasks leave the queue immediately. By default the hourly sweep
archives them after 14 days and **deletes them and their history after 90 days**.
Keep long-term records in your tracker.

If you know the ID, run `tclaude agent taskboard unarchive tk_4f0a` to restore
the closed task to history before deletion. Use `reopen` to resume work.
The settings are `taskboard.archive_after_days` and `taskboard.retention_days`.
