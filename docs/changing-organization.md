# Your organization changes

You don't plan your teams before you begin. You start with one agent, and change
the organization when the work asks for it: more people, a team of its own for
something that has grown, a few extra hands for a week, and fewer again when it's
done.

There are two ways to make each change:

- **Say it.** Describe what you want to an agent, and it sets it up, as far as you've
  allowed it to. The [Steward](learn/start.md#2-meet-your-guide) is made for this: it looks at what you
  have, shows you a plan, and asks for the rights it lacks.
- **Do it by hand,** in the [dashboard](dashboard-groups.md) or with a command.

This page follows one example, a small webshop, from one agent to several teams
and back. It isn't a recipe: your teams will look different, and you can begin with
any of the steps.

## One agent

> **You, to the Steward:**
> **“Make a group for my webshop in ~/git/webshop, and start an agent there
> called ada. Ask it to look at the shop, and to tell me what the checkout does.”**

![One box, webshop, with one agent in it: ada](assets/org-step-one.svg)

In the dashboard:

1. Click **+ new group**, name it `webshop`, write the project's folder, and click
   **Create group**.
2. In the new group, click the blue button with a person and a plus.
3. Name the agent `ada`, write what it should do first, and click **Spawn**.

![A new group, webshop, for the project in ~/git/webshop](assets/org-one.png)

You tell ada what you want in its terminal, and read what it does. That's all there is to
begin with.

ada works in a folder of its own, `webshop-ada`: a [worktree](learn/parallel-worktrees.md), so it
doesn't get in your way. [Start](learn/start.md) tells more about the first agent, also what to
do if it doesn't start.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups create webshop
tclaude agent groups set-default-dir webshop ~/git/webshop
tclaude agent spawn webshop --name ada --worktree ada \
  --initial-message "Look at the shop, and tell me what the checkout does."
```

</details>

## A team

There's more to do than ada gets done.

> **You, to the Steward:**
> **“ada needs help in the webshop. One more developer, ben, and cleo, who only reviews
> and runs on Codex. ada leads the team.”**

![webshop now has three agents: ada, the lead, and two new ones, ben the developer and cleo the reviewer](assets/org-step-team.svg)

A lead is an agent that owns the group. From now on ada can start and retire agents
in `webshop` itself, and in no other group. So the next time, you tell the team, in its
[channel](chat.md):

> **You, in #webshop:**
> **“@ada the checkout has too many steps. Get it done, and take on somebody if you need
> to.”**

You can still open any agent's terminal and work with it directly. For cleo you need
[Codex](harnesses.md) on your machine; without it, let cleo run on what the others use.

In the dashboard:

1. In `webshop`, click the blue button with a person and a plus. Name the agent `ben`, write
   `developer` as its **Display role**, and click **Spawn**.
2. Do the same for `cleo`, a `reviewer`, and choose **Codex** as its **Harness**.
3. Open ada's **⚙** menu and choose **make owner**.

![A new agent, cleo: a reviewer that runs on Codex](assets/org-team.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent spawn webshop --name ben --role developer --worktree ben
tclaude agent spawn webshop --name cleo --role reviewer --worktree cleo --harness codex
tclaude agent groups grant-owner webshop ada
tclaude agent groups update-member webshop ada --role lead
```

</details>

## A team of its own

Search has become a subject of its own. eli, who joined later, does nothing else,
and ada knows the most about it.

> **You, to the Steward:**
> **“Search needs a team of its own, under the webshop. Clone ada to lead it, call the
> clone dora, and move eli there. The two teams should still be able to write to each
> other.”**

![webshop has a new subgroup, search, with dora, its new lead, and eli](assets/org-step-split.svg)

A clone begins with a copy of the conversation, so dora knows what ada has learned so
far. eli keeps its conversation, its role and the rights that are its own; the rights that
come from a group change with the group.

There's no single button that splits a team: whoever does it, you or the Steward, makes
the new group and moves the agents one by one. And a subgroup is a group of its own: it
doesn't share the members or rights of the group around it, and what you change there later
doesn't reach it.

In the dashboard:

1. Click the blue button on the **Subgroups** line in `webshop`. Name the group `search` and
   click **Create group**. The form starts with the folder and context of `webshop`.
2. In ada's **⚙** menu, choose **clone…**. Keep **Copy conversation history**
   ticked. Click **Clone**, then click the copy's name, type `dora` and press Enter.
3. [Drag dora and eli](agents-and-groups.md#moving-an-agent-between-groups) to
   `search`, one at a time. In dora's **⚙** menu, choose **make owner**.
4. Click **+** on the **Links** line in `webshop`. Choose `search`, leave
   **Also create reverse link** ticked and click **Create link**.

![Move dora and eli into search and link the two teams](assets/org-split.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups create search
tclaude agent groups nest search --under webshop
tclaude agent groups set-default-dir search ~/git/webshop
tclaude agent clone --target ada
tclaude agent rename --target ada-c-1 dora
tclaude agent groups move webshop dora search
tclaude agent groups move webshop eli search
tclaude agent groups grant-owner search dora
tclaude agent groups link add webshop search
```

</details>

## Extra hands for a while

The summer sale is in two weeks. It needs a load test and new banners, and after that
nobody needs a sale team.

> **You, to the Steward:**
> **“I need a small team for the summer sale: one who tests the load, and one developer for
> prices and banners. Two weeks, then they go.”**

![webshop has a second subgroup, summer-sale, with a tester and a developer](assets/org-step-sale.svg)

That's a **task force**: a team with one mission, made from a template. tclaude brings
three templates to begin with, and you can change them or make your own.

In the dashboard:

1. In the [library](dashboard-library.md), open the **⚙** menu on your
   `sale-team` template and choose **Deploy…**.
2. Write the mission and name the group `summer-sale`. Under **Mirror settings**,
   choose `webshop` and tick **Deploy as subgroup under the mirrored group**.
3. Check the folder and click **Deploy task force**. Open **Subgroups** in
   `webshop` to see the mission and the two agents.

![Deploy summer-sale under webshop with a tester and a developer](assets/org-sale.png)

<details markdown="1">
<summary>With commands</summary>

`sale-team` is a template that you made. `tclaude agent templates starters ls` shows those
that tclaude brings, and `starters install` adds one to yours.

```bash
tclaude agent task-force deploy sale-team --group summer-sale \
  --cwd ~/git/webshop --mission "Get the shop ready for the summer sale"
tclaude agent groups nest summer-sale --under webshop
```

If a team already exists and only needs more people for a time, `tclaude agent templates
reinforce` puts a template's agents into it.

</details>

## A second project

You begin on an app, and the way the webshop's team works suits you.

> **You, to the Steward:**
> **“Start a team for the app in ~/git/mobile-app, set up like the webshop's, with a lead
> and a developer. cleo can review for both.”**

![Beside webshop there's a second group, mobile-app, with two new agents, and cleo, who is in both](assets/org-step-app.svg)

A team can be kept as a template: its roles, owners, rights and context. The agents
made from it know nothing of what the first ones have learned. If you want the
knowledge too, clone the whole group instead.

This is how it looks in the dashboard now:

![The Groups page: mobile-app, and webshop with its subgroups search and summer-sale, each with its agents, what they are doing, their branches and pull requests](assets/org-teams.png)

In the dashboard:

1. In the **⚙** menu of `webshop`, choose **save as template…**. Name it
   `shop-team`. Click **Save as template**. In the editor, click **×** beside cleo
   and save. This keeps just the lead and the developer in the template.
2. Click **+ new group**, choose **Template** and pick `shop-team`. Name the
   group `mobile-app`, set the folder to `~/git/mobile-app` and create it.
3. In the new group's **⚙** menu, choose **add member**. Pick cleo and press
   Escape to close the list. Click the role on cleo's row and enter `reviewer`.

![Make mobile-app from a template and add cleo to both teams](assets/org-app.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent templates from-group webshop shop-team
tclaude agent templates instantiate shop-team \
  --group mobile-app --cwd ~/git/mobile-app
tclaude agent groups add mobile-app cleo --role reviewer
tclaude agent retire mobile-app-cleo
```

The template makes an agent for each one in `webshop`, so also a second cleo, which
isn't needed here.

</details>

## Smaller again

The sale is over, the checkout is done, search is fast, and the app has to wait until
autumn.

> **You, to the Steward:**
> **“The sale is over, so the sale team can go. ben and eli are done too. The app waits
> until autumn: switch its two agents off, but keep the team.”**

![webshop has ada and cleo, search has dora, summer-sale is gone, and in mobile-app the two agents are switched off](assets/org-step-small.svg)

- **Retired** agents are gone from their teams, and their conversations are kept. When you
  retire a single agent, the worktree that was made for it goes too; if something in there
  isn't committed, tclaude stops and tells you. Keep the worktree if you may want the agent
  back: it can only be woken in the folder where it worked.
- **Stopped** agents are switched off and stay in their team.

In the dashboard:

1. Click **stand down** on the task force's card. This retires its agents.
   To remove the empty group too, choose **delete group** in its **⚙** menu.
2. Click the bin on ben's row. Leave the worktree box clear so you can wake ben
   later. Click **Retire**. Repeat for eli in `search`.
3. In `mobile-app`, click the dot beside each of the two app agents and choose
   **Soft exit**. Leave cleo running for `webshop`.

![Stand down summer-sale, retire ben and eli and stop the app agents](assets/org-small.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent task-force stand-down summer-sale
tclaude agent groups rm summer-sale
tclaude agent retire ben
tclaude agent retire eli
tclaude agent stop mobile-app-ada
tclaude agent stop mobile-app-ben
```

`retire --no-delete-worktree` keeps an agent's worktree. `stand-down` retires all of the task
force and keeps the worktrees;
[clean them up](worktrees.md#dashboard-cleanup-sweep) when you like.

</details>

## And back

In autumn the app goes on, and the checkout needs ben again, who built it.

> **You, to the Steward:**
> **“Wake the app's team. And bring ben back to the webshop.”**

![ben is back in webshop, and the two agents of mobile-app are awake again](assets/org-step-back.svg)

ben has its whole conversation from before. Its old groups and rights don't come back by
themselves, so it gets what it needs now.

In the dashboard:

1. Click the green button on the **Agents** line in `mobile-app` and confirm.
   It wakes the two offline agents.
2. Under **▾ view**, tick **show retired**. Drag ben from **Retired** to
   `webshop` and click **Reinstate**.
3. Click ben's dot to wake it. Click its role, type `developer` and save.

![Resume the app team and bring ben back from Retired to webshop](assets/org-back.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups resume mobile-app
tclaude agent reinstate ben
tclaude agent groups add webshop ben --role developer
tclaude agent resume ben
```

</details>

## How far an agent may go

An agent changes your organization only as far as you let it:

- **The Steward** can always look. For most changes it asks you first: a card with the plan,
  the rights it needs and for how long, and **Approve** or **Deny**.
  [What the Steward may do](companion.md#what-the-steward-may-do) is yours to set.
- **An agent that owns a group** starts and retires agents in that group without asking,
  within [limits](spawning-and-lifecycle.md#the-seven-spawn-guardrails). An agent that is
  also in another team, as cleo is, it can retire only if it owns that one too. For
  anything beyond, such as a new group, it asks you, or you give it the right once and for all.
- **Any other agent** has only the rights that you, or its group, gave it.

Or show it instead of saying it: the Steward can draw your teams as a map on a
[drawing board](drawing-boards.md#mapping-the-fleet). Drag an agent to another team or
delete its card, and the Steward reads that as a proposal and carries it out once you agree.

No team reorganizes itself unasked: somebody, you or an agent that you allowed to,
decides on each step.

## Go deeper

| About | Page |
|---|---|
| Your guide through all of this | [Companion and Steward](companion.md) |
| Groups, members, rights and links | [Agents and groups](agents-and-groups.md) |
| Starting, cloning, changing and retiring agents | [Spawning and lifecycle](spawning-and-lifecycle.md) |
| Templates and task forces | [Teams at scale](teams-at-scale.md) |
| A day with your teams | [Working with your agents](working-with-agents.md) |
| What your agents may do, touch and spend | [How much they may do](how-much-they-may-do.md) |
| Teams on several machines | [Federation](federation.md) |
