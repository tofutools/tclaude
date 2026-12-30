# Keep agents going

An agent like alice runs for hours or days. Its context fills up, it's stopped and woken again,
and now and then it needs a reminder. Here is what you do then.

**You need:** alice, leading `hello`, from [Start: one agent, then a team](start.md).

If you leave it to your Steward, it asks for your OK before it schedules something for another
agent, stops it or wakes it, unless you allowed it more.

## 1. Watch the context

An agent can hold only so much in mind: its **context**. The small bars beside its state in
**Groups** show how full that is. Point at them for the numbers.

When it's full, the harness makes room by itself: it **compacts** the conversation into a
summary. You can do that sooner, for example before a new piece of work.

> **You, to the Steward:**
> **“alice's context is nearly full. Tell it to compact before it takes the next task.”**

In the dashboard:

1. In **Groups**, open alice's **⚙** menu and choose **compact**.
2. Confirm with **Compact**. The details can't be brought back afterwards.

![alice's row in Groups, with four of the five small bars lit beside its state](../assets/keep-context.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent context-info -g hello
tclaude agent compact -t alice "Continue where you left off."
```

</details>

<details markdown="1">
<summary>Does it forget who it is?</summary>

A summary can lose the agent's first message. So tclaude sends what matters again after a
compaction: the agent's name and groups, the group's startup context from
[Set up your team](team-setup.md), and where to find its first task. Keep the context up to date, and an agent that has run for days still
works the way you want.
[Re-injection after compaction](../agents-and-groups.md#re-injection-after-compaction-and-clear)
has all of it.

</details>

## 2. Schedule check-ins

alice waits for mail. If a worker goes quiet, nothing wakes alice to notice. A scheduled message
does.

> **You, to the Steward:**
> **“Have alice check on its workers every hour. It should remind those who have gone quiet, and
> tell me in the chat if one is stuck.”**

In the dashboard:

1. Open alice's **⚙** menu and choose **⏰ schedule…**.
2. Give it a name, choose **1h**, and write under **Body** what alice should do then.
3. Click **Create**.

![A schedule for alice, every hour: check on your workers](../assets/keep-checkin.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent cron add --target alice --interval 1h --name check-on-workers \
  --body "Check on your workers. Remind those who have gone quiet, and tell me in the chat if one is stuck."
tclaude agent cron ls
```

</details>

You find all schedules under **Automations** › **Cron jobs**, the agents' own too. alice can also
make one itself: just ask. While it's stopped, the messages are skipped, so that no pile of old
reminders waits for it. Tick **Queue while offline** if it should get them later.

## 3. Stop and wake

A stopped agent uses nothing, and stays in its group with all it knows.

> **You, to the Steward:**
> **“Stop alice for today.”** And tomorrow: **“Wake alice.”**

In the dashboard:

1. Wait until alice is **idle**: what it's in the middle of is cut off. Then click the green dot
   on its row, and **Soft exit**.
2. To wake it, click the empty dot. It goes on in the same conversation, with its groups,
   permissions and schedules.

![The question before alice is stopped, with the buttons Cancel, Force kill and Soft exit](../assets/keep-stop.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent stop alice
tclaude agent resume alice
```

</details>

The green and the red button beside the spawn button do it for the whole team, also for those who
are in the middle of something. You don't see the stopped ones? Tick **show offline** under **▾ view**.

## 4. Clone or reincarnate

Two actions in an agent's **⚙** menu make a new session from an old one:

- **Clone** forks the agent. The original keeps running, and a sibling,
  `alice-c-1`, starts with a copy of its conversation, groups and
  permissions. Use it to try a second approach in parallel.
- **Reincarnate** replaces the agent. A fresh session with an empty context
  window takes over its identity: agent id, groups, permissions and inbox.
  Use it when the context is full of things the agent no longer needs.

Open `alice`'s **⚙** menu and choose **clone…** under **send elsewhere**.
Pick your own node, marked **(this node)**, and click **Clone here…**. The
clone dialog opens.
Leave **Copy conversation history** ticked, give it a **Follow-up** such as
`List the project's dependencies.`, and click **Clone**. `alice-c-1` appears
next to `alice`. Retire it with its bin button
when you are done.

Now choose **reincarnate** in `alice`'s **⚙** menu. Keep the recommended
**Ask the agent to reincarnate itself**: `alice` writes a handoff for its
successor at its next clean point, then reincarnates. An optional **Focus hint**
tells it what the handoff should cover. Click **Ask agent**. (**Force
reincarnate now** is for an agent that is stuck: it skips the handoff.)

The successor keeps the name `alice`. The replaced session is kept as
`alice-x`: **▾ view** → **show replaced generations**
lists it.


## 5. Change model in place

**Morph** relaunches an agent with a different model, effort or harness. It
keeps the agent's conversation, id, inbox, groups and permissions. The
dashboard morphs into a spawn profile:

1. Save a profile with another **Model** (for example Sonnet), as in
   [Set up your team](team-setup.md#2-save-a-spawn-profile). Name it
   `sonnet`.
2. Open `alice`'s **⚙** menu → **morph…**, and pick `sonnet` under
   **Profile**.

The dialog previews the change, **was** and **now**, before anything
happens. A profile for another harness moves `alice` there: tclaude
translates its conversation, and the preview says what the history keeps
and loses.

Click **Morph at next idle turn**. If `alice` is busy, the morph waits until
it is idle (within 30 minutes, or the request lapses), and its row shows a
**⇢ morph** badge beside the state pill. Tick **now** to stop it at once
instead.

!!! info "Go deeper"
    [Spawning and lifecycle → morph](../spawning-and-lifecycle.md#morph)
    covers everything a morph changes and keeps, and
    [Harnesses → Cross-harness history translation](../harnesses.md#cross-harness-history-translation)
    what a harness move carries.

## 6. Bring back earlier work

Retired agents and past conversations are kept. Open **▾ view** and tick
**show retired** and **show conversations**. Two blocks appear at the
bottom of **Groups**:

<!-- The images on this page are maintained by hand. -->
![The Groups view with show retired and show conversations ticked. The Retired block lists bob with a reinstate button, and the Conversations block lists a past conversation, "fix the flaky login test", with a promote button.](../assets/learn-dashboard-resume.png)

- **Retired** lists retired agents, for example `bob` from
  [Start](start.md). **reinstate** makes it an agent again, in **Ungrouped**. Drag its row onto `hello` and click its status
  dot to wake it. Its old permissions do not come back.
- **Conversations** lists recent sessions that never became agents, for
  example a `tclaude` session in a directory no group uses. (A session
  started in a group's directory joins that group automatically.)
  **promote** turns one into an agent, which you then drag onto a group and
  wake.

With many agents, type in the filter box at the top of **Groups**. It
matches group names and each agent's name, role, description, directory and
branch.

!!! info "Go deeper"
    [Spawning and lifecycle → retire, reinstate, delete](../spawning-and-lifecycle.md#retire-reinstate-delete)
    and [Promote](../spawning-and-lifecycle.md#promote).

## From the terminal

The CLI has a few things the dashboard does not: morphing without a profile,
undoing a morph, and searching past conversations with a regular expression.
These are the commands for what this page covers:

```bash
tclaude agent clone -t alice "List the project's dependencies."
tclaude agent reincarnate -t alice "Summarize how this project is structured."
tclaude agent morph alice --model sonnet --dry-run
tclaude agent morph alice --back              # undo the last morph
tclaude conv search -g "flaky login"          # search inside every conversation
tclaude conv resume -g <conv-id>              # continue one in a new session
```

`conv resume` relaunches through the harness that recorded the
conversation, in its own project directory.
[Lifecycle verbs](../spawning-and-lifecycle.md#lifecycle-verbs) and
[Conversations](../conversations.md) cover these commands.

**Next:** [Work in parallel with worktrees](parallel-worktrees.md).
