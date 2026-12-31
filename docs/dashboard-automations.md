# Automations and Plugins

See [Automations](automations.md) for a first job you can try. Use this page
to adjust a schedule, check a delivery or find a run.

## Automations

Open **All** to search exports, cron jobs and standing orders together.

### Find an enabled job that failed

1. Open **Automations › Cron jobs** and choose **Enabled** under **Any state**.
2. Choose **Failed** under **Any result**. An enabled job can still fail.
3. Open **logs** on a row. Check the time, the recipient and the error before retrying.

![Find the enabled job that failed and read the delivery error](assets/check-automation.png)

Sort by **Next run ↑** to see which job is due first. Before choosing **run now**,
check whether the next scheduled run is close enough to wait for.

Use **All groups** to pick the target team. A group includes jobs aimed at
its members and groups below it. Clear **Include subgroups** to narrow the
list. Choose **Pin tree** on desktop to compare counts across teams. A job
that reaches two subgroups counts once under their parent. **Owner** filters
who set it up, which can be someone outside the target group.

### Exports

Start a conversation summary from the agent's **⚙ › summary…**. The tab badge
counts active exports. Follow the progress bar and download the result.
**dismiss** deletes the delivered file.

### Cron jobs

In the dashboard:

1. In **Automations → Cron jobs**, look for `review-hour`. If it’s missing, start a new job with that name.
2. Set the interval to **1h** and clear **Enabled**.
3. Pick an owner and recipient and write the reminder before saving.

![Prepare an hourly reminder](assets/focus-cron.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent cron ls
```

</details>

> **You, to the Steward:**
> **“Check whether review-hour is enabled. Leave the schedule alone.”**

Choose an interval of at least 30 seconds or enter a cron expression.
Choose **run now** to try the job and **logs** to see its recent runs.
Running it now also sets its last run time.

- **Message** sends fixed text or draws [from a wheel](#wheels).
- **Spawn** starts a worker. Choose **Forbid** to avoid overlap, **Replace**
  to stop the old worker first, or **Allow** to run several up to a limit.

![A weekday job with controls to run, edit or disable it](assets/working-schedule.png)

### Standing orders

![Check the scope of a review reminder](assets/order-draft.png)

Pick a session boundary, prompt or tool event. Add a condition to limit it to
one folder, prompt, tool name or input. Check each target's support before
enabling the order. A degraded hook can miss events.

If an order stays quiet, check the last evaluation in its row.
If you get the same reminder too often, set a minimum interval. To wait for
a burst of events to settle, use debounce.

### Triggers

![Restrict a trigger to one group](assets/trigger-scope.png)

Pick a PR or CI change, an agent going idle or waiting for input, or a
[usage reset](#when-a-usage-limit-has-reset). Choose who gets a message or
which worker to start. Check the rule's state and firing history.

| What you see | What to check |
| --- | --- |
| Armed but quiet | Did the event happen after you enabled the rule, in the selected group? |
| Cooling down | Wait for the cooldown before testing again. |
| `profile_disabled` | Check the worker's profile and the group and installation defaults. |
| `profile_operator_only` or `permission_denied` | Check what the rule's owner can start and grant. [Worker permissions](teams-at-scale.md#spawning-on-a-schedule) apply at each launch. |
| `wheel_unavailable` | Check the wheel's entries and who can read it. |

#### When a usage limit has reset

If workers run out of time on a five-hour allowance, choose **Usage limit
reset**, select that limit and set the threshold to **90**. Send “Resume the
checks and report what's left” to the worker. The threshold keeps quiet
periods from waking it.

The limit belongs to the account. The group selects recipients. tclaude
uses the last reset time and percentage reported by the harness. After a
restart it can catch the latest reset per limit in the past 24 hours.

### Wheels

This joke feature sends random context. In **🎡 Wheels**, add a few messages
and use **🎲 Preview 10 draws**. Pick **🎡 From wheel** on a job or trigger.
The [wheel guide](wheels.md) explains weights and repeated draws.

### Processes

Open **Automations › Processes** to edit or share a template. Drag a step
onto a connector to insert it. Double-click a subprocess to open it and
press Esc to return. **Get help** lets an agent propose changes. Use J and K
to move between changes, A to accept and R to reject.

[Start a run](processes.md#in-the-dashboard) and follow its progress in
[Groups](dashboard-groups.md#agents-and-processes).

## Plugins

A plugin runs shell commands on your machine. Read the commands before
installing one from the catalog. In **Plugins**, use **check** to refresh a
plugin's status. Click a step's lamp to run or stop it. Checks repeat every
minute. The tab badge counts problems.

The tab appears with the first plugin. To show it earlier, switch on
**Plugins tab** in [Config › Appearance](dashboard-config.md#appearance).
