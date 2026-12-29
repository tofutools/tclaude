# Working with your agents

Some days you want to read every line that an agent writes. Other days you want a team to
get on with it, and to hear from it when a decision is yours. Both work, with the same
agents, and you can change from one to the other in the middle of a task.

This page follows a day with the team from
[Your organization changes](changing-organization.md): in the group `webshop`, `ada` leads,
`ben` develops, and `cleo` reviews.

## What needs you?

> **You, to the Steward:**
> **“Brief me.”**

The [Steward](learn/start.md#2-meet-your-guide) tells you what waits for you, most urgent
first. Or look yourself: in **Chat**, **Waiting for you** has the questions from all your
teams. Often you only click an option.

![Waiting for you: one question in words, and one with two options, of which one is recommended](assets/chat-waiting.png)

**Stuck in a terminal**, in the same list, has the agents that can't go on until you've
answered something in their own terminal. **Open terminal** takes you there.

## Say what you want

> **You, in #webshop:**
> **“@ada Customers leave at the address form. Find out why, and ask me before you change
> anything they see.”**

Your post becomes a thread. `ada` answers in it, gives `ben` and `cleo` their parts, and asks
you there when it's your turn. A week later, the question, the numbers and the decision are
still in one place.

A post wakes the agents that you name. If you name nobody, it wakes those that lead the
group. In a thread you need no name: whoever has written in it is told. For something that
concerns one agent alone, write it a direct message.

## Step in, and out again

`ben` is working on the address form, and you want to see how. Open its terminal from
**Groups**. Read along, type as in any coding CLI, or press **Esc** to interrupt it. When
you've seen enough, close the terminal. `ben` goes on, and so does the thread.

You don't have to open a terminal to see how it goes: each agent's row in **Groups** has its
state, its branch, its pull request and the checks.

## Each project as it needs it

Your shop has real customers. The prototype next to it has none. So you want to be asked in
one, and left alone in the other. Tell each group once, under **Startup context** in its
settings:

> **In webshop:**
> **“Ask me before anything changes that customers see. cleo reviews each pull request.”**

> **In prototype:**
> **“Go ahead without asking. Write to me when there's something to try.”**

New agents begin with it. Tell those that are running already in the channel: they get the
new text by themselves only after their next compaction.
[Set up your team](learn/team-setup.md) goes through it click by click.

This says how you want to work together. What an agent *can't* do without you is set
elsewhere: see [How much they may do](how-much-they-may-do.md).

## What comes next

When there's more to do than fits in your head, put it on the group's
[task board](taskboard.md).

> **You, in #webshop:**
> **“@ada Put these on the board, in this order: the address form, faster search, the
> newsletter. Start with the first, and give the second to ben.”**

The board is in **Groups**, under the team. You see who has what, what's blocked and what's
done. Drag a task to change the order, or add one yourself with **+ New task**.

## While you're away

> **You, in #webshop:**
> **“@ada I'm back tomorrow at nine. Go on with what you can, and collect what you need from
> me.”**

The agents go on for as long as your machine runs. To answer from the sofa, open the
dashboard [on your phone](dashboard.md#on-a-phone). With [phone push](dashboard.md#phone-push)
it tells you when somebody needs you.

## What happens by itself

> **You, in #webshop:**
> **“@ada Every weekday at eight, look through the new issues and tell us here which ones
> matter.”**

An agent can put such a schedule on itself. You see and change all of them under
**Automations**. There you can also let something start an agent, such as a check that fails
on a pull request.

[Automations](dashboard-automations.md) has the rest.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent chat post ch:webshop/main --ask ada "Why do customers leave at the address form?"
tclaude agent chat waiting --on me
tclaude agent taskboard add webshop "Faster search" --next
tclaude agent taskboard ls webshop
tclaude agent cron ls
```

</details>

## Where to go now

- **[How much they may do](how-much-they-may-do.md):** what your agents may do, touch and spend
  without you.
- **[Chat](chat.md):** channels, threads, direct messages and the marks.
- **[Keep agents going](learn/keep-agents-going.md):** full contexts, and bringing back earlier
  work.
