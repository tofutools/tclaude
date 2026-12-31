# Stop and wake a team

Suppose you're done for the day and want to close the terminals for the whole
`hello` group. If an agent is halfway through a change, ask it to finish and
save its work first.

## Stop the group

In the dashboard:

1. Open **Groups**, expand **hello** and find **Agents**. Use the controls on
   that line. The controls at the top of the page cover more than one group.
2. Click 🛑 **Shutdown**. Check the group name and the number of running agents
   in **Shutdown?** before you click **Shut down … agents**.
3. Check the result for forced exits or failures. To see the empty circles (○)
   beside stopped agents, turn on **▾ view → show offline**. If the group
   still hides them, open its **⚙** menu and set **offline** to **shown**.

![Stop alice and bob in hello and check the offline circles](../assets/group-cycle.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups stop hello
```

This asks each running agent to exit. Check **Groups** for any still running.

</details>

The dashboard can force a session to close if a clean exit takes too long.
Files already on disk stay there. An interrupted command may leave a change
half done. An agent in two groups goes offline in both.

## Wake the team

This includes agents that were already offline before shutdown, even if
hidden. Running agents keep going.

In the dashboard:

1. Under **Groups → hello → Agents**, click 🟢 **Power on**.
2. Check the count in **Power on?** and click **Power on … agents**.

![Wake both agents in hello and check that they are online](../assets/group-wake.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups resume hello
```

</details>

To wake just one, click its ○ instead. Check that the agent comes online and
open its terminal to see the resumed conversation. Ask it to check the files
and the last command before continuing. If it fails to start, check the error
and whether its working folder still exists.

[Stop or wake a single agent](keep-agents-going.md#3-stop-and-wake)

## Keep a job from starting again

In the dashboard:

1. Open **Automations → Cron jobs** and inspect the schedule.
2. For a new job, clear **Enabled** while you prepare the reminder.

![See how to leave an hourly job disabled](../assets/focus-cron.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent cron ls
```

</details>

> **You, to the Steward:**
> **“Which saved jobs could start agents in hello tonight? Leave them as they are.”**

Shutdown leaves schedules enabled. In **Groups → hello → Automations**, switch
off the job that would start another agent. Its switch now offers to enable it
again. Switch it back on when you want future runs.

For a process already underway, **pause all** lets current steps finish and
holds the next steps until **resume all**. You can leave the agents online
while you do this. See [Automations](../dashboard-automations.md).
