# Usage tab

Can the team finish a long run before your quota resets? Open **Usage**,
find the first window likely to run out and compare its forecast with the
reset time. For a surprise bill, start with [Costs](#costs).

## When the tab shows

Usage appears once there's a quota reading, OpenCode activity or recorded
spending. On a subscription, turn on **Show cost on subscription** under
[Config → Usage & costs](dashboard-config.md#usage-costs) to see estimates.
Figures marked **≈** show what the same work might cost at API rates.

## Overview

In the dashboard:

1. Open **Usage → Overview**. Look for the next predicted shortage.
2. Click a quota card to see when it resets, or **all costs ›** to see
   which agents spent the most.
3. Under **Limits**, choose **Set a limit…** to add a budget or
   **limits & budgets ›** to adjust one.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude usage
tclaude costs --models
```

</details>

![Check the month's spend and the first quota likely to run out](assets/usage-see.png)

The date range and filters you pick in **Costs** also affect Overview.
For a first budget, follow [Cost and usage](usage-guide.md).

## Quota

Read the solid line for actual usage and the dashed line for the forecast.
Here the team could run out 34 minutes before the reset. Check how old the
last reading is before rescheduling work.

![A five-hour quota forecast that reaches the limit before reset](assets/dashboard-usage.png)

<details markdown="1">
<summary>Why did the forecast change?</summary>

Under **Prediction**, **Span** uses the first and last readings in the
selected range. Try **Recent** after a sudden burst, or **Fit** for a trend
across the samples. A reset starts a new stretch of readings.

Click a bad sample to exclude it or a false reset's dashed line to ignore
that reset. Click again to restore it. These choices affect forecasts
elsewhere in the dashboard too.

</details>

In the dashboard:

1. In **Groups**, click the money bag beside the agent.
2. Read the spend and allowance before deciding whether to extend it.

![Inspect an individual overrun in Groups](assets/budget-more.png)

## Costs

Pick a period and filter by provider or model. Use **Breakdown** to see
which model accounts for a jump, then sort the agent table to find the
conversation. **This month** adds a projection. Hover over the line to
see a day's change.

![Daily spend by provider and totals for each agent](assets/dashboard-costs.png)

<details markdown="1">
<summary>When the numbers look wrong</summary>

- If an agent switched models during a day, its spend that day appears under
  the last recorded model. **Multipliers** change displayed dollars across
  the dashboard. **Reset all to ×1** shows the recorded amounts.
- For a duplicate, click ⊘ on the agent's row. This excludes the **whole
  conversation across all days** from totals, alerts and `tclaude costs`.
  Use **Ignored → Restore** to count it again.
- **Served to peers** is separate from your agents' totals. An agent billed
  to a peer is already excluded. See [Costs](usage-and-costs.md#costs).

</details>
