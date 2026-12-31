# Usage and costs

**Will the account last until reset?** Check usage. **Which jobs cost the most?**
Check costs. The [guide](usage-guide.md) walks through the charts.

> **You, to the Steward:**
> “Which agents spent the most this week? Show me how much was estimated and when our next quota resets.”

## Usage

```bash
tclaude usage
tclaude usage --json
```

Check the account and window before comparing percentages. Everyone sharing the
account contributes to the reading. The daemon returns its latest observations,
so running the command again immediately can show the same data.

<details markdown="1">
<summary>Why is the reading or forecast missing?</summary>

Look at `coverage_warnings` in the JSON. Only a **current** window has an available
reading. A **reset** window shows the old percentage for context. Wait for a new
sample before assuming the quota is empty or full.

Forecasts need three samples spanning at least 30 minutes. Check the forecast's
own timestamp and status. A fresh provider reading can arrive before the history
used to predict the reset.

</details>

In the dashboard:

1. Open **Usage → Overview** and check the first quota due to run out.
2. Compare the largest contributors with the total.

![Compare account and agent usage](assets/usage-see.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude usage
```

</details>

> **You, to the Steward:**
> **“Check the earliest quota reset and tell me whether we can finish the run.”**

## Costs

Start with month-to-date spend. Break it down by model and harness, or ask
for daily totals by agent to find the day spending jumped.

```bash
tclaude costs
tclaude costs --models --harnesses
tclaude costs --json --days --agents
```

**Check the cost type before comparing totals with a bill.** The dashboard uses
recorded API spend where available and an estimate of equivalent API spend for
subscription work. In JSON, compare `real_total_usd` with `what_if_total_usd`.

<details markdown="1">
<summary>Check one date range or an agent's own costs</summary>

```bash
tclaude costs --from 2026-10-01 --to 2026-10-03 --json
tclaude costs --self --json
```

Both dates count, in the daemon's time zone. Request up to 366 days at once.
An agent needs `costs.read` for costs and `usage.read` for quota. Use `--self`
inside the agent's session to follow its stable ID.

</details>

In the dashboard:

1. In **Groups**, locate the money bag beside a team.
2. Check the usage profile before adjusting its allowance.

![See which budget a group uses](assets/budget-each.png)

## Usage limits and budgets

Choose who shares the money in [Config → Usage & costs](dashboard-config.md#usage-costs).

| Goal | Use |
| --- | --- |
| Give the whole team $100 a week | A group limit. Everyone draws from one counter. |
| Give each reviewer $20 | A usage profile. Each agent gets its own counter. |
| Warn when the account uses 90% of a provider window | A global quota limit. Only current readings count. |

For a $500 monthly limit, this example alerts you at $250, asks agents to wrap up
at $450 and blocks new spawns at $500. **Running agents can keep spending.**

```bash
tclaude usage limit add --name monthly --period month --budget 500 \
  --step 50:notify:operator --step 90:wrap-up --step 100:block-spawn
tclaude usage rules
```

<details markdown="1">
<summary>Give each agent its own lifetime budget</summary>

Check `tclaude usage rules` first. Choose an unused profile name and review
the existing global assignment. The last command replaces that assignment,
including any hard stops you relied on.

```bash
tclaude usage profile set review-demo --name budget --period lifetime --budget 20 \
  --step 50:notify:agent --step 80:notify:agent+operator \
  --step 100:wrap-up --step 120:hard-stop
tclaude usage assign --scope global --profile review-demo
```

This changes the global default. Each covered agent gets a wrap-up request
at $20 and a hard stop at $24. An agent can check its own rules with
`tclaude usage self`.

</details>

### Which usage profiles apply to an agent

Read down the list and stop at the first layer with profiles.

1. Profiles assigned directly to the agent.
2. All profiles from all its groups, each with a separate counter.
3. The global default.

Profiles copied from a spawn profile apply **in addition** to inherited rules.
Check the agent's budgets in **Groups** if it stops earlier than expected.
Shared group limits count current members, so moving an agent moves its spend
for the period too.

### Readings, timing and edge cases

The daemon checks every three minutes, even with the dashboard closed. Reports
can arrive late. Leave room between wrap-up and hard stop for the last few turns.

**If an agent stops again on resume**, check `tclaude usage rules`. A hard stop
still applies when an offline agent returns during the same period.

- For an individual budget, extend the rule under **Agents** or snooze the agent.
- For a shared limit, raise or disable the limit, or wait for reset. Individual
  exemptions still count toward shared limits.

<details markdown="1">
<summary>Extend a budget or pause individual enforcement</summary>

Use the agent and rule ID from your readings. Run one of these as the operator.

```bash
tclaude usage adjust worker-1 --rule profile:1:budget --extra 10
tclaude usage adjust worker-1 --snooze 60
```

Raising the budget lets thresholds fire again at the new amount. Each new period
also resets them.

</details>

### Fleet limits: spend across peers

For a [federated team](federation.md), check `tclaude usage fleet` before relying on
a combined total. By default it includes this node. A disconnected peer's last
reading counts for up to ten minutes, then drops out. Check the contributing node
count when spending appears to fall.

<details markdown="1">
<summary>Choose which peers can see spend or stop agents</summary>

Each node chooses what to share. All three grants start off.

| Grant | What the peer can do |
| --- | --- |
| `usage.read` | Count this node's totals and see limit readings. |
| `usage-rules.manage` | Edit this node's rules and individual exceptions. |
| `usage-rules.enforce` | Apply fleet actions, including hard stops, to agents in scope. |

Use `all`, `peer:<name>` or `pool:<name>` to target the fleet. Each member rolls
over at its own local midnight, so a daily total can reset in stages.

</details>
