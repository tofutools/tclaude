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

## Look something up

- [Usage tab](dashboard-usage.md): forecasts, spans, estimates, and agents you leave out
- [Usage and costs](usage-and-costs.md): every kind of limit, budgets for each agent, and the commands
