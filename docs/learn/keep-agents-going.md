# Keep agents going

An agent like alice runs for hours or days. Its context fills up, it's stopped and woken again,
and now and then it needs a reminder. Here is what you do then.

**You need:** alice, leading `hello`, from [Start: one agent, then a team](start.md).

If you leave it to your Steward, it asks for your OK before it schedules something for another
agent, stops or wakes it, changes its model or brings it back, unless you allowed it more.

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

## 4. Make a copy

A **clone** knows all that alice knows, and goes its own way from there. alice keeps running. So
you can try a second idea beside the first.

> **You, to the Steward:**
> **“Tell alice to clone itself. The copy should list the project's dependencies.”**

In the dashboard:

1. Open alice's **⚙** menu and choose **clone…**.
2. Pick this node, and click **Clone here…**.
3. Write under **Follow-up** what the copy should do first, and click **Clone**.

![The dialog for a copy of alice, with its first task and Copy conversation history ticked](../assets/keep-clone.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent clone -t alice "List the project's dependencies."
```

</details>

The copy is called `alice-c-1`, and has alice's groups and permissions, but doesn't own a group.
When you're done with it, retire it with the bin on its row.

## 5. Start fresh

Is alice's context full of things it no longer needs? Then have it **reincarnate**: it writes down
what matters, and a fresh alice goes on from that, with the same name, groups, permissions and
inbox.

> **You, to the Steward:**
> **“Tell alice to reincarnate, and to hand over the open questions about the config loader.”**

In the dashboard:

1. Open alice's **⚙** menu and choose **reincarnate**.
2. If you like, write under **Focus hint** what to look at.
3. Click **Ask agent**. alice does it when it's done with what it's at.

![The dialog for a fresh start, with Ask the agent to reincarnate itself chosen and a hint](../assets/keep-fresh.png)

<details markdown="1">
<summary>With commands</summary>

This one is at once, and alice writes nothing down. So say yourself what the fresh one needs:

```bash
tclaude agent reincarnate -t alice "Go on with the config loader. The open questions are in NOTES.md."
```

</details>

Is alice stuck? **Force reincarnate now** doesn't wait for it. The earlier alice stays as
`alice-x`: tick **show replaced generations** under **▾ view**.

## 6. Change the model

With **morph**, alice gets another model, more effort, or another harness, and stays alice: same
conversation, inbox, groups and permissions.

> **You, to the Steward:**
> **“Move alice to the profile deep-thinker when it's next idle.”**

In the dashboard:

1. Save a [spawn profile](team-setup.md#2-save-a-spawn-profile) with the other **Model**.
2. Open alice's **⚙** menu and choose **morph…**.
3. Pick the profile. You see what it **was** and what it's **now**.
4. Click **Morph at next idle turn**.

![The dialog for alice's new form, with the profile deep-thinker, and what alice was and is now](../assets/keep-model.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent morph alice --profile deep-thinker --dry-run   # only shows what changes
tclaude agent morph alice --profile deep-thinker
tclaude agent morph alice --back                             # undo the last one
```

Without a profile: `tclaude agent morph alice --model sonnet`.

</details>

<details markdown="1">
<summary>What if alice is busy, or gets another harness?</summary>

If alice is busy, tclaude waits until it's idle. Until then its row has a **⇢ morph** badge.
After 30 minutes it gives up, and alice stays as it is. Tick **now** to stop it at once instead.

For another harness, tclaude translates the conversation. The dialog says what is kept and what
is lost. [Morph](../spawning-and-lifecycle.md#morph) and
[Cross-harness history translation](../harnesses.md#cross-harness-history-translation) have all
of it.

</details>

## 7. Bring back earlier work

The conversation of a retired agent is kept, so you can have it back. Say you retired bob, and
need it again:

> **You, to the Steward:**
> **“Bring bob back, and put it into hello again.”**

In the dashboard:

1. In **Groups**, open **▾ view** and tick **show retired**.
2. Click **reinstate** beside bob.
3. Drag its row onto `hello`, and click the empty dot to wake it.

![The retired agents with bob and a reinstate button, and below them a past conversation with a promote button](../assets/keep-back.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent reinstate bob
tclaude agent groups add hello bob
tclaude agent resume bob
```

</details>

**What doesn't come back:** its groups, its permissions and its schedules. The worktree that was
made for it is gone too, unless you unticked that in the dialog when you retired it. Is
bob's folder gone? Then the dashboard asks whether to make it again, empty, when you wake bob. To
let it work in the project, start a new agent instead.

<details markdown="1">
<summary>What about a conversation that never was an agent?</summary>

Tick **show conversations** in the same menu, and click **promote**: that makes it an agent. Or
look for it by what was said, and go on with it in your terminal:

```bash
tclaude conv search -g "flaky login"
tclaude conv resume -g <conv-id>
```

[Conversations](../conversations.md) and
[Retire, reinstate, delete](../spawning-and-lifecycle.md#retire-reinstate-delete) have all of it.

</details>

**Next:** [Work in parallel with worktrees](parallel-worktrees.md).
