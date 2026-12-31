# Automations

Want a progress report every hour? Try a [cron job](#cron-jobs). If a failing check should wake the reviewer,
use a [trigger](#triggers).

| When you want to… | Open in **Automations** |
| --- | --- |
| Give the same instruction at the start of each session | [Standing orders](#standing-orders) |
| Hand work from a developer to a reviewer | [Processes](#processes) |
| Download a conversation summary | [Exports](#exports) |

## Cron jobs

Ask alice to check on her team every hour. Try the steps in the demo.

> **You, to the Steward:**
> **“Set up an hourly message to alice called check-on-workers. Ask her to remind
> quiet workers and tell me in chat if anyone is stuck.”**

In the dashboard:

1. In **Groups**, open alice's **⚙** menu and choose **⏰ schedule…**.
2. Name the job `check-on-workers` and select **1h**.
3. In **Body**, write “Check on your workers. Remind those who have gone quiet,
   and tell me in the chat if one is stuck.”
4. Click **Create**.

![Schedule a check-in for alice every hour](assets/keep-checkin.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent cron add --target alice --interval 1h --name check-on-workers \
  --body "Check on your workers. Remind those who have gone quiet, and tell me in the chat if one is stuck."
tclaude agent cron ls
```

</details>

Open **Automations › Cron jobs** and choose **run now** once. Check **logs** for
delivery and alice's conversation for a reply. Choose **disable** to pause the job.

You can also [start a worker on a schedule](dashboard-automations.md#cron-jobs).

## Triggers

When CI turns red, ask a reviewer to find out why.

In the dashboard:

1. In **Automations › Triggers**, choose **+ new trigger** and name it `review-webshop`.
2. In **Where**, select **One group** and pick `webshop`.
   Choose **CI failed** and message the reviewer:
   “Find the first failing check and report what changed. Leave the branch alone.”
3. When a tracked PR's checks go from passing to failing, open the rule's
   [firing history](dashboard-automations.md#triggers). Check who got the message.

![Check which group a trigger watches before enabling it](assets/trigger-scope.png)

> **You, to the Steward:**
> **“Prepare a CI failure trigger for webshop. Show me the group and recipient before saving.”**

## Standing orders

A standing order gives instructions at a hook inside an agent's session.
For example, remind a reviewer to read the team's guide each time it starts.

In the dashboard:

1. Open **Automations › Standing orders › + new standing order**.
2. Name it `review-guide`. Enter “Read the review guide before your first review.”
   Limit it to the reviewers’ group and choose **Session boundary**.
3. Check [hook support](dashboard-automations.md#standing-orders) for the reviewer.
   After the next session starts, look at the order's latest result.

![Draft a reminder and check its audience](assets/order-draft.png)

> **You, to the Steward:**
> **“Draft a reminder for webshop reviewers to read the review guide when a session begins. Show me who would receive it.”**

## Processes

Want a second agent to review a small change? In **Groups**, open the team's
**Automations › ＋ › New process**. Start from **Quick change + one review**
and save it to the group. Choose **▶ Run a process…** from the same menu
and describe the task. [Follow the handoff](processes.md#running) in the group's
**Automations** section. The developer merges after approval.

## Exports

For a handover, choose **Groups › ⚙ › summary…** on the agent.
Track the job in [Automations › Exports](dashboard-automations.md#exports).
Download the file before you press **dismiss**, which deletes it.

## Wheels of context

[Wheels](wheels.md) are a joke feature. Pick **🎡 From wheel** in a cron job
or trigger to send an agent a random message from a weighted list.
