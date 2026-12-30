# Working with your agents

Some days you want to read every line that an agent writes. Other days you want to hear
only when a decision is yours. Both work, with the same agents.

This page follows a day with the team from
[Your organization changes](changing-organization.md): in the group `webshop`, ada leads,
ben develops, and cleo reviews.

## What needs you?

> **You, to the Steward:**
> **“Brief me.”**

In the dashboard:

1. Open **Chat**. The number on it counts what's new for you and what waits for you.
2. Open **Waiting for you**. It has the questions from all your teams.
3. Click an option, or open the question and answer in your own words.

![Waiting for you: dora asks whether the search goes live, with two options, and summer-sale-dev asks when the sale begins](assets/working-waiting.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent chat waiting --on me
```

</details>

**Stuck in a terminal**, in the same list, has the agents that can't go on until you've
answered something in their own terminal. **Open terminal** takes you there.

## Say what you want

In the chat, the whole team can read along. You can also say it in ada's terminal, or to your
Steward.

In the dashboard:

1. In **Chat**, open the channel `webshop`.
2. Say what you want, and what you want to be asked about:

    > **“@ada Customers leave at the address form. Find out why, and ask me before you change
    > anything they see.”**

3. Your post becomes a thread. ada answers in it, gives ben and cleo their parts, and asks you
   there when it's your turn. The question, the numbers and the decision stay in one place.

![The thread: ada says that the phone number makes customers leave, and asks whether to make it optional or to remove it](assets/working-thread.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent chat post ch:webshop/main --ask ada \
  "Customers leave at the address form. Find out why, and ask me before you change anything they see."
```

</details>

<details markdown="1">
<summary>Whom does a post wake?</summary>

- **Those you name.** If you name nobody, those that lead the group.
- **In a thread,** everybody who has written in it. You need no name there.
- **One agent alone:** write it a direct message.

[Who is told](chat-reference.md#who-is-told) has the rest.

</details>

## Step in, and out again

In the dashboard:

1. In **Groups**, ben's row has its state, its branch, its pull request and the checks. To see
   more, open its terminal with the **eye**.
2. Read along, or type as in any coding CLI. **Esc** interrupts it.
3. When you've seen enough, close the terminal. ben goes on, and so does the thread.

![ben's terminal in Collab: it has made the phone number optional and is about to write a test](assets/working-terminal.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude session ls
tclaude session attach <id>   # Ctrl+B D leaves it again
```

</details>

## Each project as it needs it

Your shop has real customers. The prototype next to it has none. So you want to be asked in
one, and left alone in the other. Tell each group once, in its **startup context**.

In the dashboard:

1. In **Groups**, open the group's **⚙** menu and choose **set startup context…** If it has one
   already, it's called **startup context**.
2. Write what holds in this project. For the shop:

    > **“Ask me before anything changes that customers see. cleo reviews each pull request.”**

    And for the prototype:

    > **“Go ahead without asking. Write to me when there's something to try.”**

3. Click **Save**.

![The startup context of webshop: Ask me before anything changes that customers see. cleo reviews each pull request.](assets/working-context.png)

<details markdown="1">
<summary>With commands</summary>

`set-context` replaces what was there, so look first:

```bash
tclaude agent groups show webshop
tclaude agent groups set-context webshop \
  "Ask me before anything changes that customers see. cleo reviews each pull request."
tclaude agent groups set-context prototype \
  "Go ahead without asking. Write to me when there's something to try."
```

</details>

- **New agents** begin with it. Those that are running already get it only after their next
  compaction, so tell them in the channel.
- **It's a wish, not a lock.** What an agent *can't* do without you is set elsewhere: see
  [How much they may do](how-much-they-may-do.md).

[Set up your team](learn/team-setup.md) has more about it.

## What comes next

When there's more to do than fits in your head, put it on the group's
[task board](taskboard-guide.md).

In the dashboard:

1. In **Groups**, under the team, click the blue plus of its **Task board**.
2. Choose **Write it myself**, or **Ask an agent** to have it written.
3. Give the task a title, and click **Add task**. It lands in **Ideas**, unless you choose
   something else under **Starts in**.

![webshop's task board: the newsletter is next, and ben has the address form in progress, with its pull request](assets/working-board.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent taskboard add webshop "Faster search"   # --next puts it in the queue
tclaude agent taskboard ls webshop
```

</details>

You see who has what, what's blocked and what's done. Drag a task to change the order. Or
leave all of it to ada:

> **You, in #webshop:**
> **“@ada Put these on the board, in this order: the address form, faster search, the
> newsletter. Start with the first, and give the second to ben.”**

## While you're away

> **You, in #webshop:**
> **“@ada I'm back tomorrow at nine. Go on with what you can, and collect what you need from
> me.”**

The agents go on for as long as your machine runs. To answer from the sofa, open the
dashboard [on your phone](dashboard.md#on-a-phone). With [phone push](dashboard.md#phone-push)
it tells you when somebody needs you.

![Waiting for you on a phone: dora's question with its two options, and the one about the sale](assets/working-phone.png)

## What happens by itself

> **You, in #webshop:**
> **“@ada Every weekday at eight, look through the new issues and tell us here which ones
> matter.”**

ada puts that schedule on itself. You can see it, pause it and change it.

In the dashboard:

1. Open **Automations**. It has the schedules of all your agents.
2. Pause one with **disable**, or change it with **edit**.

![Automations: ada's schedule new-issues, every weekday at eight, with its buttons](assets/working-schedule.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent cron ls
tclaude agent cron disable <id>
```

</details>

There you can also let something start an agent, such as a check that fails on a pull
request: see [Automations](dashboard-automations.md).

## Where to go now

- **[How much they may do](how-much-they-may-do.md):** what your agents may do, touch and spend
  without you.
- **[Chat](chat.md):** channels, threads, direct messages and the marks.
- **[Keep agents going](learn/keep-agents-going.md):** full contexts, and bringing back earlier
  work.
