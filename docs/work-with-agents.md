# Work with agents

Open **Groups** and expand your team. Each agent has a row showing what it’s
doing. Click the **eye** to see its terminal in **Collab**. If you haven’t
created an agent yet, [start one in a project](learn/start.md#1-your-first-agent).

**Has the team changed?** [Reorganize a team](reorganize-a-team.md) to move an
agent, clone it for a second job or give a topic its own channel.

## Give someone work

- **One agent.** [Open its terminal](dashboard-terminals.md#opening-a-terminal)
  and type the request. To leave a message for later, use
  [Message](dashboard-messages.md#writing-to-agents).
- **The team.** [Write in the group channel](chat.md#write-to-your-team).
  Name the agent you want to act with `@name`. Anyone in the channel can
  follow the discussion.
- **A task you want to track.** [Assign it on the task board](taskboard-guide.md#give-a-task-to-an-agent).
  For two people or agents changing the same project,
  [give each agent its own branch](learn/parallel-worktrees.md).
- **Recurring work.** [Schedule a check-in](automations.md#cron-jobs)
  or [react to a failed check](automations.md#triggers).

Try asking ben which pull requests are still open.

In the dashboard:

1. Open **Chat** and select **webshop**.
2. Type `@be`, select **ben** and send your question.
3. Click the post to read the reply in its thread.

![Mention ben in webshop and open the reply in its thread](assets/chat-write.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent chat post ch:webshop/main "@ben Which of your pull requests are still open?"
tclaude agent chat history ch:webshop/main
```

</details>

> **You, to the Steward:**
> **“Ask ben in webshop which pull requests are still open. Bring me the reply.”**

## Check in

You see ben editing a form. Give a correction while the work is still in progress.

In the dashboard:

1. Open **Groups** and click the **eye** on ben’s row.
2. Type “Please leave the country field as it is.” and press **Enter**.
3. Close the terminal window. The agent keeps working.

![Read ben’s terminal and give a correction without stopping the session](assets/working-terminal.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude session ls
tclaude session attach <id>   # Ctrl+B D detaches
```

</details>

| What do you need? | Where to go |
|---|---|
| An agent is waiting for me | [Find the question or approval](learn/who-needs-me.md) |
| The work is going off course | [Step into the agent’s terminal](working-with-agents.md#step-in-and-out-again) |
| I’m away from my desk | [Answer from a phone](phone-guide.md) or [set up notifications](notifications.md) |
| I want to see what the team has spent | [Check usage and set a limit](usage-guide.md) |
| I need to check what an agent can access | [Inspect the sandbox](sandbox-guide.md#what-may-this-agent-reach) |

## Pick up where you left off

Try finding a checkout error when you’ve forgotten the agent’s name.

In the dashboard:

1. Open **Groups → search conversations** and enter `Checkout timed out`.
2. Read the match and close search.
3. Type `alice` in **Filter groups & members** to find the running session.

![Find the agent who saw a checkout timeout](assets/find-checkout.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude conv search --content "Checkout timed out"
```

</details>

> **You, to the Steward:**
> **“Find the conversation containing ‘Checkout timed out’. Which agent was working on it?”**

[Find yesterday’s work](learn/find-work.md) if you remember a phrase but
can’t recall which agent said it. If you know the agent, open its row in
**Groups** and [wake it](learn/keep-agents-going.md#3-stop-and-wake).

For a longer break, [stop and wake a team](learn/stop-and-wake.md).
To take work to another machine, [copy or move agents, or try backups (beta)](learn/move-team.md).
