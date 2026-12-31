# Move or back up a team

Choose by what should happen to the original team.

| Goal | Use | What happens to the original |
| --- | --- | --- |
| Recover the whole machine's tclaude state after a failure | [Encrypted backup](#back-up-the-team) | The restored copy shares the original identity. Only one can run. |
| Copy a group or one agent to another installation | [Portable Agent Format (PAF)](#copy-a-group-or-agent) | The original stays in place. The copy has a new identity. |
| Hand a running agent's work to another machine | [Federation move](#move-an-agent-between-machines) | The source retires once the destination confirms launch. |

## Back up the team

Install restic and follow [Set it up](../backup.md#set-it-up) in **Config › Backups**.
Keep the repository password somewhere you can reach if you lose this machine.
The backup includes groups, permissions, schedules, chat, agent conversations
and settings. Save unpushed work separately or include the working folders
in the backup. See [what the backup covers](../backup.md#what-is-in-it).

Take a backup now and [check the repository](../backup.md#use-it):

```bash
tclaude backup run
tclaude backup status
tclaude backup ls
tclaude backup check
```

Look for a successful backup with today's timestamp and check for errors
before relying on it.

## Restore a team

Follow [Restore on a new machine](../backup.md#restore-on-a-new-machine).
Start with an empty tclaude installation. Preview the restore **before** running
setup or logging in to a harness. Restore the snapshot, bring back the listed
working folders, then log in and run setup.

Start tclaude and inspect **Groups** while the restored machine is on hold.
Check the members, their conversations, working paths and schedules. The hold
keeps agents, schedules and federation idle. **Release it only when the old
machine is permanently out of service.** Both copies have the same federation
keys and schedules.

## Copy a group or agent

Use [export and import in Groups](../dashboard-groups.md#exporting-and-importing)
when you want a file you can carry to another machine.

1. Choose **⤓ export…** on the group to take the members, roles, native
   histories and [group settings and chat](../paf.md#exporting-and-importing-a-group).
   For [one agent](../paf.md#exporting-and-importing-an-agent), use **⚙ ›
   ⤓ export (PAF)…** and choose whether to include history or portable context.
2. On the destination, drop the file on **Groups**. Review name collisions,
   paths, harnesses and permissions in the preview. An agent's original
   permissions and ownership are advisory. Choose **Import (offline)** for
   one agent, or import the group with its members offline.
3. Check membership and working directories in **Groups**. Resume one agent
   and ask it to summarize the last exchange if you included conversation history.

## Move an agent between machines

If the machines are federation peers, open **Groups › ⚙ › move to…** on the agent. Follow [Moving an agent](../federation-moving.md#moving-an-agent).
Choose a receiving group and a harness that supports native history transfer.
Send the offer, then preview and apply it on the receiving machine. The agent
gets a new identity and the conversation as of the offer. Messages and work
that arrive later stay on the source.

Run `tclaude federation moves show OFFER_ID` on the source with the offer's ID.
Check that the destination agent is running in **Groups** and the source has
retired. To keep both agents, [share an agent](../federation-moving.md#sharing-an-agent-with-a-peer)
instead and include `--history` if you want the conversation too.
