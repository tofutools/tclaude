# Move or back up a team

Taking your reviewer to a laptop? Copy just that agent. Replacing the whole
machine? Check what you can recover before you switch.

!!! warning "Built-in backups are in beta and still incomplete"
    Keep an independent copy of your team data and working folders on another
    disk or server. [Test recovery](../backup.md#use-it) before you retire the old machine.

| I want to… | Take this route |
| --- | --- |
| Recover after a disk failure | [Back up the team](#back-up-the-team), then [restore it](#restore-a-team) |
| Try a different model while the original team works | [Copy a group or agent](#copy-a-group-or-agent) |
| Hand work to a connected machine and retire the original agent | [Move an agent](#move-an-agent-between-machines) |

## Back up the team

[Set up encrypted backups](../backup.md#set-it-up) on another disk or server.
Store the password somewhere you can reach if this machine fails.
By default, tclaude records where agents work and leaves the files there.
Push the branches you need and save local changes separately.
[Check what the snapshot includes](../backup.md#what-is-in-it).

> **You, to the Steward:**
> **“What else should I save before replacing the old machine?”**

In the dashboard:

1. Click the backup age in the footer on the machine you are backing up.
2. Read **Status** in **Config › Backups**. Check when the last successful run finished.

![Open the backup status from the footer and check the most recent run](../assets/check-backup.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude backup run
tclaude backup status
tclaude backup ls
tclaude backup check
```

</details>

A clean repository check can still miss a working folder. [Test the restore](../backup.md#use-it)
while you still have the original.

## Restore a team

**Built-in backups are still in beta.** Keep your independent copy until you
have verified your work on the new machine.

[Preview the restore](../backup.md#restore-on-a-new-machine) on an empty
installation **before logging in or running setup**. Bring back the main checkout
before any linked worktrees. Check the branch, unpushed commits and local
edits against your separate copy. Check conversations and schedules in **Groups**.

**Keep the restored machine on hold until the original is gone for good.**
Both copies have the same federation identity and would run the same jobs.

## Copy a group or agent

> **You, to the Steward:**
> **“How can I try a second copy of this group without replacing my team?”**

An [agent file](../paf.md) gives the copy a new identity. Bring the code
separately, including any local changes the agent needs.

In the dashboard:

1. In **Groups**, use **⤓ export…** on the group or **⚙ › ⤓ export (PAF)…**
   on one agent. For an agent, select history if you want to resume the conversation.
2. Drop the file on **Groups** at the destination. Check paths, roles, permissions
   and schedules in the [preview](../dashboard-groups.md#exporting-and-importing).
3. Choose **Import (offline)** for an agent. Groups arrive offline together.
   Resume one member and ask it to describe the last change in the project.

![Choose whether to include conversation history before downloading alice’s archive](../assets/export-agent-file.png)

<details markdown="1">
<summary>With commands</summary>

Run the first command on the source. Transfer the file privately, then run
the other two from the destination project. Review the dry run before importing.

```bash
tclaude agent groups export team --out team.paf
tclaude agent groups import team.paf --dry-run --into "$PWD"
tclaude agent groups import team.paf --into "$PWD" --as team-copy
```

For one agent, see [preview and import](../paf.md#exporting-and-importing-an-agent).

</details>

## Move an agent between machines

In the dashboard:

1. In **Groups**, drag the worker onto a group on the other machine. You can also choose **⚙ › move to…**.
2. Check both machines in the confirmation. The demo cancels here so the original stays put.
3. For a real transfer, follow the [move instructions](../federation-moving.md#moving-an-agent) to preview and accept the offer. Work and messages received after the offer stay on the source.

![Check the destination on the desktop and cancel the move](../assets/move-peer-agent.png)

<details markdown="1">
<summary>With commands</summary>

```bash
# Source
tclaude federation move-agent worker peer-name --group receiving-group
# Destination: inspect the offer before applying
tclaude federation offers import OFFER_ID --cwd /local/project
# Check the source after accepting on the destination
tclaude federation moves show OFFER_ID
```

</details>

Run `tclaude federation moves show OFFER_ID` on the source. Check that the
destination is running and the source has retired. To keep both, choose
[share](../federation-moving.md#sharing-an-agent-with-a-peer) with `--history`.
