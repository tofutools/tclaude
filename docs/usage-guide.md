# Cost and usage

What your agents use, in money and in quota, and what you can do before it's too much.

## See what they use

**Usage** has both sides: what it costs, and how much is left of your quota with Claude, Codex or Copilot.

In the dashboard:

1. Open **Usage**. At the top is what was spent this month and today, and which quota runs out first.
2. **Quota** says for each one whether it lasts until it fills up again. On a new installation that takes half an hour
   or so to appear.
3. Click **all costs ›**. Each bar is a day, and its colours are the providers.
4. Further down are the models, if you use more than one, and what each took of the whole.
5. Write an agent's name in **Filter agents** to see what it cost, day by day.

![The Usage overview: the month's cost, today's, the quota that runs out first, and the agents that cost the most](assets/usage-see.png)

> **You, to the Steward:**
> **“What did we use this month, and which three agents cost the most? Will the quota last the week?”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude usage                  # each quota, and when it runs out
tclaude costs                  # this month, today, and each provider
tclaude costs --models         # and each model
tclaude costs --agents --from 2026-12-01 --to 2026-12-07
```

</details>

**Is it real money?** That depends on how you pay:

| You pay | Costs shows |
|---|---|
| for what you use, with an API key | what it costs you |
| for a subscription | nothing at first. Switch on **Show cost on subscription** in **Config › Usage & costs**, and it shows what the same work would cost with an API key: an estimate, marked **≈** or **⚠**. Nobody bills you for it. |

With a subscription, look at the quota first: that's what can run out.

- **Codex and Copilot** always count as a subscription here, also with an API key. Switch the setting on to see their
  costs, and remember that with a key they do bill you.
- **Not the provider's bill.** tclaude counts what your agents used through it. What you use elsewhere isn't in the costs,
  but it does take from the quota.
- **No Usage tab?** It comes when there is something to show.

More: [each figure and chart](dashboard-usage.md), and [all the commands](usage-and-costs.md).

## Set a limit

[What may it cost?](how-much-they-may-do.md#what-may-it-cost) shows how: an amount for a month, who is told on the way
there, and when agents are stopped.

## When a limit is reached

Say you've set 65 dollars a month, as in [What may it cost?](how-much-they-may-do.md#what-may-it-cost), and your agents
went 20% past it. They're stopped, and stand still until you decide.

In the dashboard:

1. A red line above every tab says which limit it is, and how far past it you are. Click **Manage limits…** in it. On a
   phone the line is in **Groups** and **Usage**.
2. Click **edit** on the limit, write a higher amount, and click **Save limit**.
3. The agents don't start by themselves, and neither does the Steward. Click the empty dot of the one that should go on.

![A red line above the groups says that the monthly limit is at 120 percent and the agents are stopped](assets/limit-reached.png)

> **You, to the Steward:**
> **“You were all stopped by the limit, and I've raised it. Which agents were in the middle of something?”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude usage rules                        # each limit with its number, and how far it is
tclaude usage limit set 1 --name monthly --period month --budget 120 \
  --step 50:notify:operator --step 80:notify:agent+operator \
  --step 100:wrap-up --step 100:block-spawn --step 120:hard-stop
tclaude usage limit set 1 --disable        # or switch it off
tclaude agent resume lead
```

`limit set` replaces the whole limit: give it every step you want to keep. 1 is its number.

</details>

**What happens on the way there** is up to the steps you gave the limit:

| Step | What it does |
|---|---|
| **notify** | Tells you, the agents, or both. Nothing else changes. |
| **wrap up** | Asks each running agent to finish safely, hand over what's left, and wait. It's a request: an agent may take a while. |
| **block spawns** | tclaude starts nobody new, not for you either. Agents you have can still be woken, and `tclaude` in a terminal of your own still starts one. |
| **hard stop** | Ends every agent's process at once. If one is started again, it's stopped again, until the limit is raised, switched off, or a new month begins. |

**What does a stopped agent lose?** What it was in the middle of: the answer it was writing, and commands that run in its
terminal. Its files stay as they are, and so does its conversation. That's what **wrap up** is for: let it come some way
before the hard stop.

### What a limit doesn't do

- **It isn't exact.** tclaude counts every three minutes, and agents report their costs a little late. Many busy agents can go
  well past the amount in that time, so leave some room.
- **It's checked only while tclaude's daemon runs.**
- **With a subscription** the amount is an estimate. It counts, and stops your agents, also when **Show cost on
  subscription** is off.
- **For your quota** there is the **Quota window guard**. It watches Claude's 5 hours, tells you at 80%, and starts nobody
  new at 95%. Those who run go on, unless you add a **hard stop**.
- **Mistral Vibe** counts as an estimate, from its tokens and the price in Vibe's settings. What its subagents use isn't counted.
- **Started without tclaude?** Such a coding CLI isn't stopped, and its cost may not be counted. It does take from the
  quota.
- **Other machines** have limits of their own. One limit for all of them is a
  [fleet limit](usage-and-costs.md#fleet-limits-spend-across-peers).

More: [readings, timing and edge cases](usage-and-costs.md#readings-timing-and-edge-cases).

## Give each agent a budget

A limit counts everybody together, so one busy agent can use it up for all. With a **usage profile** each agent has an
amount of its own.

In the dashboard:

1. In **Groups**, click the **💰** beside the group's name, and choose **＋ new usage profile…**.
2. Click **＋ Daily agent budget**. Give it a name and an amount, and click **Save profile**.
3. **Close** the window, click the **💰** again, and choose your new profile.

![The groups list: webshop has a money bag with the name of its usage profile, everyday](assets/budget-each.png)

> **You, to the Steward:**
> **“Give each agent in webshop 5 dollars a day. Tell me at 80%, and have it hand over at 100%.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude usage profile set everyday --name "Daily budget" --period day --budget 5 \
  --step 80:notify:agent+operator --step 100:wrap-up
tclaude usage assign --scope group --target webshop --profile everyday
```

</details>

- **Which budget holds?** An agent's own, if it has one. Otherwise its group's, and otherwise the one for all, which is the
  **💰** at the top of **Groups**. A spawn profile can add one more. A group inside another
  doesn't take over its budget: set one there too.
- **For a day, or for good?** For agents that stay, take a budget for a day. **Standard agent budget** counts an agent's
  whole life, also what it used before you set it: it can stop an old agent at once. It fits agents that do one task.
- **A daily budget only asks.** At 100% the agent is asked to hand over and wait. The next day it has a new budget, but it
  waits until you tell it to go on. If it should be stopped, add a step with **Hard stop**.
- **Ten agents, ten budgets.** To hold down the total, [set a limit](#set-a-limit) as well.

## When one agent needs more

An agent that has used half its budget has a **💰** with the percentage in its row.

In the dashboard:

1. Click the **💰** in the agent's row. If it has none, open its **⚙** menu and choose **usage budget…**.
2. Click **extend…**, write how much more it may use, and click **set**.
3. Tell the agent to go on. It isn't told by itself.

![The budget of the agent lead: 5.31 of 5 dollars used, and the buttons snooze, exempt and extend](assets/budget-more.png)

> **You, to the Steward:**
> **“lead needs more than the others: 15 dollars a day. Then tell it to go on.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude usage adjust lead --rule "profile:everyday:Daily budget" --extra 10
tclaude agent message lead "You have more budget now. Go on."
```

After `profile:` come the names of the profile and of its budget, as `tclaude usage rules` shows them.

</details>

| Button | What it does |
|---|---|
| **extend…** | Adds to the amount. With a budget for a day it does so every day, until you set it to 0. A new number replaces the one before. |
| **snooze 1h** | Nothing happens for an hour, whatever the agent uses. After that the budget holds again. |
| **exempt** | The budget no longer holds for this agent, until you click **unexempt**. |

In all three cases tclaude goes on counting. A limit for everybody still holds: these buttons don't change it.

**Can an agent give itself more?** Only if you allow it: changing budgets needs the permission `usage-rules.manage`, which no
agent has by default. The Steward has to ask you too.

## Look something up

- [Usage tab](dashboard-usage.md): forecasts, spans, estimates, and agents you leave out
- [Usage and costs](usage-and-costs.md): every kind of limit, budgets for each agent, and the commands
