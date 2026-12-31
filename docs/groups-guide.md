# Groups

A group is a team: the agents in it can write to each other, start in the same folder, and share a
[channel](chat.md) and a [task board](taskboard-guide.md). [Start](learn/start.md#3-a-team) makes the first
one, and [Set up your team](learn/team-setup.md) gives it a context. This page is for the time after that.

[Reorganize a team](reorganize-a-team.md) shows how to nest existing groups,
move or clone an agent by dragging its row, and arrange the channels in Chat.

## See all your teams at a glance

Folded, each team is one line. The robots at its name say how its agents are doing, those of the folded subgroups
too, so you see from the outside where somebody waits.

In the dashboard:

1. In **Groups**, look for a robot with a red **❓**: somebody there waits for you. Click the group's name to
   open it.
2. Nobody in the group itself? Open its **Subgroups**, and follow the **❓**.
3. The agent's row says that it waits. The eye on the row opens its terminal, and there you answer.

![webshop, opened: its own three agents are at work or idle, and the question mark is at its subgroup search](assets/group-glance.png)

> **You, to the Steward:**
> **“How are my teams doing, and who needs me?”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent fleet          # what needs you, then who does what in each group
tclaude agent groups ls
```

</details>

| Robot | Says |
|---|---|
| ❓ | Waits for you in its terminal, for an answer or a permission |
| 💥 | Stopped at an error |
| with a green dot (it can dance too, if you set that) | At work |
| without a sign | Idle |
| 💀 | Ended unexpectedly |
| 💤 | Switched off, shown only when that's so for the whole group |

A number at a robot says how many.

- **What the robots don't show:** a question in the chat or on a task board, and a request for more rights.
  [What needs you?](working-with-agents.md#what-needs-you) has the place where those wait.
- **Many teams?** **Filter groups & members** above the list leaves only those with a match: an agent's name,
  role, description, folder or branch.

## Make a group inside another

When a part of the work has become a subject of its own, give it a group of its own. Inside the first one, the
two stay together on the page.

In the dashboard:

1. In **Groups**, open the group. Click the button at **Subgroups**, two people and a plus.
2. Give the new group a **Name**. Its folder, description, startup context, environment and link are filled in
   from the group around it. Change what should be different.
3. Click **Create group**.

![webshop's subgroups: the new one, checkout, with no agents yet, and the older ones, search and summer-sale](assets/group-inside.png)

> **You, to the Steward:**
> **“The checkout needs a team of its own. Make a group for it inside webshop, in the same folder.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups create checkout
tclaude agent groups nest checkout --under webshop
tclaude agent groups set-default-dir checkout ~/git/webshop
```

This fills in the folder only. `tclaude agent groups set-context` gives the group a startup context.

</details>

- **It stands on its own.** It doesn't get the agents and rights of the group around it, nor its spawn and
  [sandbox profiles](how-much-they-may-do.md#give-it-to-a-group): set those yourself. Settings you change there
  later don't reach it.
- **Should the two teams write to each other?** Link them: **+** on the **Links** line of one of them, or
  `tclaude agent groups link add webshop checkout`.
- **Already have both groups?** Drag the one that goes inside by its header, onto the middle of the other.

## Move an agent to another group

An agent keeps its conversation, its folder and its role when it changes teams. What it may do changes with
the group.

In the dashboard:

1. Drag the agent's row onto the other group's name.
2. Three boxes say what the agent takes over from the new group: its permissions, sandbox profile and
   environment. Untick what should stay as it was. Without the tick at the
   permissions, those of both groups count.
3. Click **Move**.

![webshop's subgroups: ben, with its branch and pull request, is in checkout now](assets/group-move.png)

> **You, to the Steward:**
> **“ben only works on the checkout by now. Move it to that team.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups move webshop ben checkout
```

</details>

- **Its open tasks stay behind,** on the old group's [board](taskboard-guide.md), with nobody assigned. Give them
  to somebody else, or let the agent finish them first.
- **When does it count?** The new permissions count at once, the sandbox profile and the environment from the
  agent's next restart.
- **In two teams at once?** That works too: `tclaude agent groups add checkout ben`, and it stays in webshop.
- **What belongs to the agent itself goes along:** its role, and the rights you gave to it alone.
- **Did it lead the old team?** Being an owner doesn't move: it still owns the old group, until you choose
  **revoke owner** in the **⚙** menu of its row there, and isn't an owner of the new one.

[Moving an agent between groups](agents-and-groups.md#moving-an-agent-between-groups) has the details.

## End a group

When the work is done, the team can go: its agents stop, and what they knew stays in their conversations.

In the dashboard:

1. Open the group's **⚙** menu, and choose **delete group**, at the end.
2. The agents that are in no other group are ticked: they are **retired** with it. The others only leave this
   group, and so does one that you untick. It goes on working.
3. Click **Delete group**. This can't be undone.

![The question before summer-sale is deleted, with its two agents ticked to be retired](assets/group-end.png)

> **You, to the Steward:**
> **“The summer sale is over. Retire its two agents, and delete the group.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups retire summer-sale     # every agent in it, also those that are in other groups too
tclaude agent groups rm summer-sale
```

</details>

| What | After that |
|---|---|
| The agents' conversations | Kept. A retired agent [can come back](learn/keep-agents-going.md#7-bring-back-earlier-work). |
| The agents' own rights, schedules, standing orders and triggers | Gone, and they don't come back with the agent |
| Their worktrees and branches | Kept. [Clean them up](worktrees.md#dashboard-cleanup-sweep) later from another group with the same repository, or here before you delete the group. |
| The group's task board, pages, links, settings and automations | Gone |
| Its channels | Closed. Those with posts stay in **Chat**, under **Deleted groups**. |
| Its subgroups | Kept. They stand on the top level then. |
| Its drawing boards | Kept, in no group |

- **Only a pause?** Switch its agents off, with the red button at **Agents**, and keep the group. The green one
  wakes them again. Subgroups have buttons of their own.
- **Not sure?** `tclaude agent groups archive summer-sale` puts the group out of sight, and `groups unarchive`
  brings it back. Switch its agents off first.

[Your organization changes](changing-organization.md) follows a webshop that grows from one agent to several
teams, and gets smaller again.

## Look something up

[Agents and groups](agents-and-groups.md#groups) has every command and setting: owners, startup context,
environment, limits, links and messages. [The Groups tab](dashboard-groups.md) explains what you see there.
