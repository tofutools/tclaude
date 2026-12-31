# Wheels of context

A joke feature for the agent who has heard “please check the tests” a hundred
times. Give a wheel three messages, such as “What would the rubber duck say?”,
“Try the empty input” and “Read the bug report backwards.”

## Try two reminders

In the dashboard:

1. Open **Automations › 🎡 Wheels** and choose **🎡 new wheel**.
2. Name it `review-break`. Add “Try the empty input.” and “Read the brief again.”
3. Check that each has a 50% share.

![Give two reminders the same chance](assets/wheel-draft.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent wheels add review-break
echo "Try the empty input." | tclaude agent wheels entry add review-break --stdin
echo "Read the brief again." | tclaude agent wheels entry add review-break --stdin
tclaude agent wheels draw review-break -n 10 --dry-run
```

</details>

> **You, to the Steward:**
> **“Draft a wheel called review-break with two equally likely reminders to test empty input and reread the brief. Leave it off the schedule.”**

On your own dashboard, save the wheel and try **🎲 Preview 10 draws**.
Select **🎡 From wheel** in a [cron job or trigger](automations.md).
Check its history to see which message went to each agent.

## Drawing

- **Weighted random** gives a message with weight 60 three times the chance of
  one with weight 20 on each draw. Set a weight to zero to park that message.
- **Shuffle bag** gives each recipient a shuffled set of slips. Each draw
  removes a slip until the bag refills. Give entries weight 1 each to
  rotate through them evenly.
- **No immediate repeat** keeps the last message out of the next draw when another is
  available. Each agent has its own previous draw and bag.

## Who can do what

Check [group access](dashboard-groups.md#resources) before sending a shared
wheel's text as your own. Read every entry before locking it. Group members can edit a group wheel unless the operator locks it. Draw history
retains the text sent, even after an edit.

If the job says `wheel_unavailable`, check that the owner can read the wheel,
that it's enabled and that at least one entry has a positive weight.
Disconnect jobs and triggers before deleting the wheel.

## The CLI

Preview the draws before you attach a schedule.

```bash
tclaude agent wheels add lessons --mode bag --no-repeat
echo "Try the empty input." | tclaude agent wheels entry add lessons --stdin
echo "Read the brief again." | tclaude agent wheels entry add lessons --stdin
tclaude agent wheels draw lessons -n 5 --dry-run
tclaude agent wheels show lessons --draws 10
```

## The API

<details markdown="1">
<summary>Preview, draw and edit</summary>

Prefix each route with `/v1` for the CLI or `/api` for the dashboard.
Use `GET /wheels` to find the ID. `POST /wheels/{id}/preview` leaves the bag
alone. `POST /wheels/{id}/draw` takes a message, and `GET /wheels/{id}/draws`
shows the latest draws. For an edit, send the current revision with
`PATCH /wheels/{id}`. On a conflict, reload before trying again.

</details>
