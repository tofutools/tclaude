# Diagnostics tab

If an agent won't start, open **Diagnostics → Doctor**. If it started and
something unexpected happened, try **Audit** to see who did what, then
**Logs** for the error.

## Doctor

For a failed start, check the affected machine before changing anything.

In the dashboard:

1. In **Diagnostics → Doctor**, choose **All checks**. Start with red failures. A yellow warning can
   explain why a feature is missing even though the agent runs.
2. Read the suggested fix. Copy the command or use the button. In a batch
   preview, uncheck anything you want to leave alone before applying it.
3. Click **Re-check** to see whether the problem has cleared.

![Include all checks and locate Re-check in Doctor](assets/inspect-doctor.png)

> **You, to the Steward:**
> **“Find out why alice failed to start. Check Doctor and the recent logs.
> Show me the evidence before changing anything.”**

Look closely at **Agents without their sandbox profiles**. A folder
you meant to keep private may be open. In the agent's
[sandbox dialog](sandboxing.md#reassigning-an-existing-agent), select the
original profile or **default** unless you deliberately chose **none**.

<details markdown="1">
<summary>Other findings you can follow up</summary>

- Restore a missing [harness configuration](sandboxing.md#the-harness-config-floor)
  after a relaunch.
- Check jobs that still name [retired agents](spawning-and-lifecycle.md#retire-reinstate-delete)
  before cleaning them up.
- Under **Tools**, check the reason if tmux [control mode](sessions.md#control-mode)
  can't connect. **Database structure** reports missing or extra database
  objects. It makes no repairs.

</details>

## Audit

Suppose an agent appeared overnight. Search for its name, find the spawn
row and check **Actor**. Open **?** to compare the original request with
the settings used. The ⊞ symbol marks dashboard actions.

In the dashboard:

1. Open **Diagnostics → Audit**. Search for `notifications`.
2. Read the matching rows to see who changed delivery settings and when.

![Trace changes to notification settings](assets/focus-audit.png)

> **You, to the Steward:**
> **“Who last changed notification delivery? Check the audit trail.”**

Filter by outcome to see denied attempts too. The default history covers
30 days. See [Permissions and audit](permissions-and-audit.md).

To follow one agent across settings, clear the topic and filter by caller instead.

![Filter the audit trail by the caller lead](assets/inspect-audit.png)

## Access

Can ada schedule her own jobs? Check where the permission comes from before
you change it.

In the dashboard:

1. Open **Diagnostics → Access → Permissions**.
2. Under **Per-agent overrides**, select **Edit permissions** beside ada.
3. Choose **Its own** to see direct grants. Close with **Cancel**.

![Find ada’s own scheduling permission without changing it](assets/inspect-access.png)

> **You, to the Steward:**
> **“Can ada schedule her own jobs? Show me how she got that permission.”**

If the agent has no override, [open the editor from Groups](dashboard-access.md#the-permissions-of-one-agent).
Use [Sudo](dashboard-access.md#sudo) to check when temporary access expires and
[Audit](#audit) to see who changed a permission.

## Logs

Filter by time and minimum level, then search for the agent or error.
Turn on **rotated** for older files. **⤓ export** downloads all matching
lines as JSON lines, including results beyond the visible page. Check the
contents before sharing.

### Reading a 🚫 refusal

For a [🚫 badge](dashboard-groups.md#badge-glossary), search for
`broker: refused a brokered callback`. Compare the caller with the claimed
session ID and look for the missing proof. Repeated refusals within ten
seconds share a log entry.

If the caller exited first, the harness may simply have redrawn its prompt.
For repeated delays, search for `broker: slow brokered request` to see
where the time went.

## Performance

If the dashboard feels slow, check which requests have high latency.
**⏱ Profile daemon…** records a trace and profiles you can inspect, download
as a zip or share with an agent. Inspect a capture for sensitive data before
sharing it. See [Profiling agentd](profiling.md).
