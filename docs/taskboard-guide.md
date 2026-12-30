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

## Look something up

The [task board reference](taskboard.md) has every command and setting: the stages, the backlog, columns of
your own, epics, files and comments, importing from a tracker, who may change what, and linked machines.
