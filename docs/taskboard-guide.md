# Task boards

Every [group](agents-and-groups.md) has a board: what it works on now, and what comes next. You and your
agents see the same one, so nobody has to ask who does what.

## Give a task to an agent

You find it in **Groups**: open the group, and its **Task board**. [What comes next](working-with-agents.md#what-comes-next)
shows how a task gets there. Here one waits for somebody to do it.

In the dashboard:

1. Click the task's title.
2. Write under **Brief** what you want. Whoever gets the task reads that first.
3. Pick the agent under **Assignee**.
4. Click **Save**. The task is in progress now, and the agent has it in its inbox.

![webshop's board: ben has the address form, and cleo the newsletter, both in progress](assets/taskboard-assign.png)

> **You, to the Steward:**
> **“Give the newsletter to cleo. Short, with three pictures, and I want to see a draft before it goes
> out.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent taskboard ls webshop              # shows each task's id, tk_…
tclaude agent taskboard assign tk_2d96d309 --to cleo --note "Short, with three pictures. Show me a draft before it goes out."
```

</details>

- **Not yet?** Put **Where it is** back to **Next** before you save. The task is cleo's then, and it
  waits until it is started.
- **Take it away again:** pick **unassigned**, and save. The agent is told.
- **It's for you?** You are in the list of assignees too. The board shows on top what waits for you.

[Assigning and reporting](taskboard.md#assigning-and-reporting) has the rest.

## See how it goes

The columns say where each task is, and the letter on an agent's card who has it. Agents write on the
task itself, so what was said stays with the work.

In the dashboard:

1. Click 💬 on a card, or its title if nobody has written yet. The task opens.
2. At the bottom, under **Activity**, is what the agent wrote. Write your answer below it.
3. Click **Comment**. It is sent at once, and the agent has it in its inbox.

![webshop's board: two tasks in progress, one blocked with its reason, and one done](assets/taskboard-see.png)

> **You, to the Steward:**
> **“How far is the newsletter? Tell cleo to make the second picture brighter.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent taskboard ls webshop                 # what is open on the board
tclaude agent taskboard activity tk_2d96d309       # all that happened to one task, with its comments
tclaude agent taskboard comment add tk_2d96d309 "Make it brighter. The rest is good."
```

</details>

What a card tells you:

- **#212 ✓ 8/8** is the task's pull request, and how many of its checks have passed.
- **Blocked** cards wait for something, and say for what. Point at the reason to read all of it.
- **idle, no report** stands on a card in the same column when its agent has been idle for a
  while without reporting. Ask it how it goes: a comment is enough.
- **The row You**, on top, has what waits for you. A comment alone doesn't put a task there. When an
  agent needs your decision, it can ask you on the board, and that question stands in this row.

## Change the order

What matters most stands on top. You set the order, and your agents see the same one. Nothing starts by
itself: a task begins when you give it to an agent, or when one takes it.

In the dashboard:

1. Point at the card, and click **⋯** on it.
2. Click **Move to top**. **Move up** and **Move down** go one step at a time.

![webshop's board: the banner is now the first of three tasks in Next](assets/taskboard-order.png)

> **You, to the Steward:**
> **“The sale begins on Monday. Put the banner first on webshop's board.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent taskboard ls webshop                 # numbered: what is in progress or next, then the ideas
tclaude agent taskboard move tk_7c04be19 --top
tclaude agent taskboard move tk_7c04be19 --after tk_2d96d309
```

</details>

- **With the mouse:** drag the card to its new place. In another column its state changes too, and
  in another row, who has it.
- **Does one have to wait for another?** Open the task, and pick the other one under **After**. The card
  says then what it waits for. It is a sign, not a lock: give the task to an agent, and it starts all the same.
- **Not now?** **⋯ → Move to backlog** takes it out of sight, and **Backlog** above the board has it.

## Look something up

The [task board reference](taskboard.md) has every command and setting: the stages, the backlog, columns of
your own, epics, files and comments, importing from a tracker, who may change what, and linked machines.
