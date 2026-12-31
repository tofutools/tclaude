# Teams at scale

If you assemble the same reviewers for each release, save their roles and
instructions once. You can then give the next release its own team in one step.

## Group templates

[Build a team in the Library](learn/use-the-library.md#add-a-mixed-team) to see how agents from different providers can join an existing group.

Check the roster, permissions and startup context before creating a group.
A template can also give each member its own worktree and start members in waves.

```bash
tclaude agent templates ls
tclaude agent templates show review-team
tclaude agent templates instantiate review-team --group reviews
```

## Task forces

For a temporary team, deploy the template with a mission. Choose this path
when you want to retire the whole roster together after the release.

![Deploying a task force from a template: mission, group name, worktree options, and a roster preview](assets/task-force-deploy.png)

<details markdown="1">
<summary>Deploy, update the brief and stand down</summary>

```bash
tclaude agent task-force deploy review-team --mission "Review guest checkout before release"
tclaude agent task-force ls
```

Use the group name from the list. After editing the template, send the current
work pattern and mission again with `tclaude agent groups rebrief <group>`.

**Standing down retires the roster** and clears pending waves and recurring
template jobs. The group stays dormant. Run `tclaude agent task-force stand-down <group>`
when the team has handed over its work.

</details>

## Cron scheduling

Use **Automations** to send a recurring message. For example, ask the reviews group
for a one-line update every ten minutes during a release. Disable the job when the release ends.

![Creating a recurring group message in Automations](assets/cron-job-create.png)

```bash
tclaude agent cron add --name standup --interval 10m --target group:reviews --body "Post a one-line status."
tclaude agent cron ls
```

Check delivery with `tclaude agent cron logs <job>`. Stop the reminders with
`tclaude agent cron disable <job>`.

### Spawning on a schedule

Choose `cron add --action spawn` when each run needs a fresh worker. Supply
a group target, `--spawn-profile` and `--instruction`. Use `--concurrency Forbid`
to skip overlapping runs, `Replace` to retire the previous worker, or `Allow`
with `--max-live-workers` to share the load. Bound each run with `--worker-deadline`.

In the dashboard:

1. Open **Automations → Cron jobs** and start a job.
2. Select **1h**, then clear **Enabled** until the team and message are ready.

![Draft an hourly check-in](assets/focus-cron.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent cron ls
```

</details>

> **You, to the Steward:**
> **“List scheduled reminders for reviews. Check for an existing hourly job before we add one.”**

## Triggers and standing orders

For work that depends on an event, create a trigger in [Automations](dashboard-automations.md).
For example, ask for a review when CI passes or resume a queue when a usage window resets.
Only the operator can edit triggers. Inspect a rule with `tclaude agent triggers show <rule>`
and test a hypothetical event with `tclaude agent triggers explain`.

## Head aliases

Give the release lead a stable address with `tclaude agent alias set lead <selector>`.
The alias follows the current conversation through reincarnations. Check where it
points with `tclaude agent alias get lead`.

## Tags

Use `tclaude agent tags add needs-review` to flag work in the dashboard's Description
column. Clear the flag with `tclaude agent tags rm needs-review`.

## Task-reference links

Put the issue in the Task column with `tclaude agent task set https://github.com/acme/repo/issues/12`.
Use `task clear` when moving on.

## Presenting a PR

Show the PR immediately in the dashboard, even before branch detection catches up.

```bash
tclaude agent present-pr https://github.com/acme/repo/pull/42 \
  --summary "route generation fix" --state open
```

Use `--handled` when the operator has dealt with it.

## Dashboard exports

When the operator asks for a summary, use the request ID from the notice to check
the brief and return the files.

```bash
tclaude agent export show <id>
tclaude agent export submit <id> report.md metrics.csv
```

## The human's clipboard

An agent can put a draft on the operator's clipboard with
`tclaude agent clipboard --ask-human 2m --file draft.md`. Check the preview before approving. This replaces the current clipboard contents.
Even a group owner needs approval unless granted `human.clipboard`.
