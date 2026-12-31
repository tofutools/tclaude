# Automations

Open **Automations** in the dashboard to choose when agents get work.
For a single team, open **Groups**, expand the group and use **Automations › ＋**.
The group is already selected.

- [Cron jobs](#cron-jobs) run on a schedule.
- [Triggers](#triggers) react to an event, such as a failed CI check.
- [Standing orders](#standing-orders) give an agent instructions at a harness hook.
- [Processes](#processes) take a team through several steps.
- See [Exports](#exports) to track conversation summaries you request.

## Cron jobs

Suppose you want a progress report every hour.

1. Open **Automations › Cron jobs › + new cron job**. Choose a message and
   select the agent that leads your team.
2. Set the interval to one hour. Under **Message**, choose **Fixed text** and
   enter “Send me a short update on open reviews. Flag any that need my input.”
3. Save the job and press ▶ once to try it. Open **Recent runs** to check
   delivery, then look for the reply in the agent's conversation.

You can also [start a worker on a schedule](dashboard-automations.md#cron-jobs)
and decide what happens if the previous worker is still running.

## Triggers

To have a reviewer investigate when CI turns red, open **Automations › Triggers**
and choose **+ new trigger**. Select **CI failed**, scope the rule to the
project's group and send the reviewer a message such as “Find the first failing
check and report what changed. Leave the branch alone.”

When CI goes from passing to failing on a tracked PR, open the rule's firing
history. Check who got the message and look in that agent's conversation for
the diagnosis. See [trigger events and actions](dashboard-automations.md#triggers).

## Standing orders

A harness hook tells tclaude when something happens inside an agent's session.
For example, you can remind a reviewer how to begin each session.

Open **Automations › Standing orders › + new standing order**. Target the
reviewer, choose **Session boundary** and enter “Read the team's review guide
before reviewing the first change.” Check that the target supports the hook.
After the next session starts, check the order’s row to see
whether it matched and delivered the instruction.
[Conditions and cadence](dashboard-automations.md#standing-orders) let you
narrow when the agent gets a reminder.

## Processes

For a change that needs both implementation and review, open **Automations ›
Processes** and save a template with two steps. Have one agent make the change
and pass the commit ID to a second agent for review.

In **Groups**, open the team's **Automations › ＋ › ▶ Run a process…** and
choose the template. Follow the run in [the group's Automations section](dashboard-groups.md#agents-and-processes).
Open the run graph and check that the review step received the commit ID.
The [process editor](dashboard-automations.md#processes) is where you change
the template for future runs.

## Exports

To download a handover, open **Groups**, find the agent and choose **⚙ ›
summary…**. Follow the job in **Automations › Exports**. When it finishes,
download the file and check that it covers the conversation you wanted.
Choosing [dismiss](dashboard-automations.md#exports) deletes the delivered file.

## Wheels of context

[Wheels](dashboard-automations.md#wheels) are a joke feature. To inject random
context, pick **🎡 From wheel** in a cron job or trigger. It sends an agent a
message drawn from a weighted list, such as “What would the rubber duck say?”
