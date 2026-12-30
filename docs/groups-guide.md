# Groups

A group is a team: the agents in it can write to each other, start in the same folder, and share a
[channel](chat.md) and a [task board](taskboard-guide.md). [Start](learn/start.md#3-a-team) makes the first
one, and [Set up your team](learn/team-setup.md) gives it a context. This page is for the time after that.

## Make a group inside another

When a part of the work has become a subject of its own, give it a group of its own. Inside the first one, the
two stay together on the page.

In the dashboard:

1. In **Groups**, open the group. Click the button on its **Subgroups** line.
2. Give the new group a **Name**. The folder and the startup context are filled in from the group around it.
   Change what should be different.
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

</details>

- **It stands on its own.** The agents and rights of the group around it aren't its own, and what you change
  there later doesn't reach it.
- **Should the two teams write to each other?** Link them: **+** on the **Links** line of one of them, or
  `tclaude agent groups link add webshop checkout`.
- **Already have both groups?** Drag one by its header onto the other.

[Your organization changes](changing-organization.md) follows a webshop that grows from one agent to several
teams, and gets smaller again.

## Look something up

[Agents and groups](agents-and-groups.md#groups) has every command and setting: owners, startup context,
environment, limits, links and messages. [The Groups tab](dashboard-groups.md) explains what you see there.
