# Spawning and lifecycle

Want a second opinion on a diff? Start a reviewer in an existing group. Use a one-shot if you just need stdout. For a first group, start with [your first agent](learn/start.md).

## Spawning an agent

```bash
tclaude agent spawn crew --name reviewer --cwd . \
  --initial-message "Review the current diff in this checkout. Report the riskiest change."
```

Open the reviewer’s [terminal](dashboard-terminals.md#opening-a-terminal) to follow along. Use `--file brief.md` for a longer task. For editing, `--worktree review` creates or reuses the review branch in a separate checkout. Commit any changes it needs to see first.

> **You, to the Steward (✦ at the bottom right of the dashboard):**
> “Show me how to start a reviewer in crew with a separate worktree.”

| To choose | Pass |
|---|---|
| Program and model | `--harness`, `--model`, `--effort` |
| Saved settings and role | `--profile`, `--role-ref` |
| Working folder | `--cwd` |
| Access | [sandbox](sandboxing.md) and approval flags |
| Task link | `--task` |
| Process environment | Repeat `--env NAME=value`. **Values persist and appear in the dashboard.** |

Run `tclaude agent spawn --help` for the full list. An agent in exactly one active group can omit the group. Other callers must name it.

### One-shot non-interactive spawn

A script can use the group’s settings without enrolling a permanent member. Supply the entire prompt up front. A shell executes that text as a command.

```bash
tclaude agent spawn myteam --non-interactive --file task.md
tclaude agent spawn myteam --non-interactive --harness shell \
  --initial-message 'printf "hello\\n"'
```

The default timeout is one hour. The command returns the child’s exit code or 124 on timeout. Add `--group-context` to include the startup brief. Shell runs reject it. Interactive approvals, messaging and remote control require a session.

Successful non-shell runs print only the answer on stdout. Failed runs preserve stderr. Shell runs forward both streams. Claude, Codex and shell support harness-native and `tclaude-layer` sandbox implementations.

Use an interactive worker for managed instructions or model gateways. Inspect the worktree after a one-shot. It stays on disk.

<details markdown="1">
<summary>Resource limits and cleanup</summary>

Linux `resource-only` launches require a temporary cgroup even without ceilings.
On Linux, a configured resource limit is applied through a temporary cgroup.
A configured resource limit also
refuses the run on macOS or when the Linux daemon lacks a delegated cgroup.
Sandbox-profile `agent_directories` receive fresh private per-run bindings and
writable grants. Ordered `pre_launch` blocks run after profile environment
export and before the harness, with the same authority as an interactive launch:
inside the outer sandbox for `tclaude-layer`, in the host bootstrap
shell for `harness-builtin`/`resource-only`. `off` omits sandbox profiles, as it
does for interactive workers, so profile setup is not applied. Bash is required for scripts;
a failed block aborts launch and names the block.

The existing process-group/cgroup reaper handles completion, failure, timeout,
and cancellation. Per-run directory cleanup waits for proof that descendants
have stopped. A delegated cgroup is used opportunistically even without authored
ceilings, and its removal permits immediate directory cleanup. Without that
proof, directories remain under the tclaude cache's `agent-dirs/oneshot-*` tree;
the command reports the retained path. A private cleanup journal under
`~/.tclaude/data/one-shot-directories/` lets the startup/hourly sweep reclaim
abandoned cgroups and directories, or directories from a previous boot. On
macOS and Linux without delegation, these caches can accumulate until reboot;
operators may remove the reported tree and corresponding journal **after all
descendants have stopped**. Age alone does not prove that a process exited.

</details>

### Default resolution

Each launch field (`--harness`, `--model`, `--effort`, `--sandbox`,
`--sandbox-impl`, `--ask-for-approval`, `--ask-user-question-timeout`) is
resolved independently, highest tier first:

1. the explicit flag
2. `--profile` (a named spawn profile)
3. the group's default spawn profile
4. the global default spawn profile
5. the harness's own default

Run `tclaude agent profiles default show` and `tclaude agent groups ls` to inspect defaults. Check the launch output for the source of each value. The harness resolves first. If a profile suggests an incompatible setting, the resolver tries the next tier. An incompatible explicit flag stops launch.

**Codex approvals.** Codex CLI 0.180.0 rejects `untrusted` and `on-failure`.
Older installations can still use those saved policies. Before opening or
resuming a pane, tclaude checks those two values with the installed CLI’s
help parser. A confirmed rejection stops the launch. If the check is
inconclusive, the CLI receives the original value. Check `codex --help`
and choose a policy explicitly or use a compatible version. tclaude
leaves saved profiles and resume settings unchanged.

Environment variables use name-by-name overlay precedence, lowest to highest:
sandbox profile, group, global default spawn profile, group default spawn
profile, explicitly selected spawn profile, and explicit `--env` / spawn-dialog
values. A higher tier replaces only matching names. Reserved launch-control
names (`HOME`, `PATH`, `TCLAUDE_*`, `CODEX_*`, and similar) are rejected.

See [launch resolution](launch-resolution.md) for what a worker keeps on restart.

#### Remote control, auto memory, peer messaging and group context

For these switches, the explicit flag wins. Group remote-control policy comes next for remote control only. Then come the named, group default and global default profiles. Group context normally reaches interactive workers. A one-shot needs `--group-context`.

**Remote control can expose unattended workers to the Claude app.** Check [remote access](remote.md) before enabling it in a default profile. [Claude peer messaging](utilities.md#claude-code-peer-messaging) creates another way to contact workers outside the group inbox.

## The seven spawn guardrails

If an agent cannot spawn a child, check the denial in the [audit log](permissions-and-audit.md). Start with `agent.spawn` or `groups.members.spawn` for the destination. A grant can restrict both spawn and sandbox profiles.

1. Check the caller’s groups. By default an agent can start a worker in its own groups.
2. Check the rolling hourly limit. The default allows ten spawns per agent.
3. Check the source and destination harness pair in the group and global policies.
4. Keep the child’s sandbox at least as restrictive as the parent’s.
5. Check approval settings. The child normally needs the same or narrower automatic approvals.
6. Start in a directory the caller can prove it can write. Use `--worktree` for a sibling checkout.
7. Check [max members](agents-and-groups.md#max-members). Even a human spawn can hit this limit.

<details markdown="1">
<summary>Approval exceptions and directory checks</summary>

The approval check compares requested settings. A parent with write access to the child’s project can influence the child through project settings. Keep the [sandbox](sandboxing.md) as narrow as the task allows.

The CLI handles directory checks automatically. Scheduled work must also fit the owner’s write permissions when it starts. Access to a repository covers its Git metadata and checkout. For a sibling branch use `--worktree` so agentd can create the checkout outside that directory.

daemon vouches for it. A worktree the daemon did not create for the caller
still needs a proof like any other directory.

</details>

<details markdown="1">
<summary>Cross-harness policy in the dashboard</summary>

![The global cross-harness spawn policy matrix: which harness may spawn which, with a reason returned to the refused spawner](assets/spawn-cross-harness-policy.png)

</details>

## Capacity limits and the spawn queue

Run `tclaude agent queue ls` before retrying. Check whether your previous request already has a place. A full group needs a free membership slot. A busy host needs capacity.

If you see `node_busy`, check [host resources](host.md). Free memory and disk checks affect new launches only. With queueing enabled, agentd checks permissions and profiles again when the request reaches the front. Check your inbox or dashboard Messages for the result.

```sh
tclaude agent queue ls          # capacity, used/max, and waiting spawns with positions
tclaude agent queue ls --all    # also ended entries kept for a week
tclaude agent queue rm 12       # cancel a waiting spawn
```

<details markdown="1">
<summary>Set limits in ~/.tclaude/data/config.json</summary>

Add a capacity block to set limits. Zero or omitted resource limits disable those checks. The default action is `refuse`. Choose `queue` for CLI and dashboard spawns. At the waiting limit (default 50), new requests fail with `spawn_queue_full`.

```json
{
  "capacity": {
    "max_live_agents": 8,
    "min_free_ram_mb": 4096,
    "min_free_disk_mb": 10240,
    "when_full": "queue",
    "max_queued": 50
  }
}
```

- `max_live_agents` counts managed agents with a live pane, plus reservations:
  spawns still starting up, undecided or launching federation spawn requests,
  running remote jobs and incoming teleports. Plain `tclaude session new`
  panes and non-interactive one-shot runs do not count. The older
  `federation.max_live_agents` is the same cap and still applies when
  `capacity.max_live_agents` is unset.

- `min_free_ram_mb` and `min_free_disk_mb` gate new starts. If either required measurement fails, the request fails.
- `when_full` defaults to `refuse`. Requests with one-time authority or attachments cannot wait. Use `--no-queue` to fail immediately when full. A queued request survives a daemon restart. Check `tclaude agent queue ls --all` before resubmitting after an outage.

</details>

## Spawn profiles and roles

A profile saves launch choices. A role supplies a brief and permissions. Use the names from the first two commands in the third.

```bash
tclaude agent profiles ls
tclaude agent roles ls
tclaude agent spawn crew --name reviewer --profile worker --role-ref reviewer
```

Editing a profile affects future spawns. [Preview changes for existing workers](launch-resolution.md#apply-an-edited-profile) before restarting them. Disabled profiles block launch. Agents cannot select operator-only profiles.

<details markdown="1">
<summary>Who can edit roles and profiles?</summary>

All agents can read profiles and roles. Editing them requires `profiles.manage` and `roles.manage`, respectively.

A profile can be any group's default, or the global one, and a default
reaches every spawn there, trigger, schedule and process workers included.
So an agent writing a profile or role may only add access it could confer
itself, on top of the library slug:

- A permission grant, set as a profile's `permission_overrides`, or reached
  through a role the profile names, or in a role's own permissions, takes
  `permissions.grant`, and the agent has to have it itself, with no narrower a scope.
- `is_owner` takes `groups.owners.manage` unscoped, since the profile can
  reach any group.
- Setting the global default profile takes the same authority over
  everything that profile confers.

Only what a write adds is checked. Editing a profile's description or model,
or a role's brief, needs nothing more even when the profile or role already
grants, and a deny never needs authority. Imports (profile, template and
config bundle) are writes too. The operator is never refused.

</details>

## Promote

`tclaude agent promote <selector>` enrolls an existing plain conversation as an agent. You can also reinstate a retired conversation.

This requires `agent.promote` or `groups.members.promote` under the [manager pattern](#the-manager-pattern).

## The manager pattern

To manage yourself, check `self.<verb>`. Self-reincarnation needs no grant. To manage another agent, check `agent.<verb>` or `groups.members.<verb>` across **all** its active groups. Ownership covers the groups you own. A reviewer in two teams needs a manager with authority over both.

Most verbs also take `--ask-human <duration>` (capped at 300s; timeout is
a deny) to escalate a denial into a dashboard approval popup — see
[Permissions and audit](permissions-and-audit.md).

## Lifecycle verbs

Choose **resume** to continue, **clone** to explore two ideas at once, or **reincarnate** to start with a clean conversation. Use **morph** to switch model or harness.

### rename

Use `tclaude agent rename "Review checkout"` to change your conversation title.

### compact and context-info

Check remaining space with `tclaude agent context-info`. Use `tclaude agent compact` to summarize earlier turns in place. Save exact logs or decisions you’ll need before compacting.

### reincarnate

Write a handoff file first. `tclaude agent reincarnate "Read HANDOFF.md and finish the review"` gives your successor your agent ID, groups and permissions with a **fresh conversation**. Codex normally compacts automatically.

### morph

As the operator, preview a change with `tclaude agent morph reviewer --harness codex --ask-for-approval on-request --dry-run`. Check the [history report](harnesses.md#cross-harness-history-translation) before removing `--dry-run`.

Within a harness, change model, effort or approvals while keeping the conversation. Across harnesses, the agent keeps its ID, groups, permissions and inbox. The history translation can shorten tool results.

The destination needs its own approval setting. Only the operator can move an agent that uses the harness’s own sandbox. An agent caller needs a destination profile and must stay within the target’s sandbox and approval limits. Clear temporary unlocks and model proxy routes first.

For a second agent in the original harness, add `--backup`. A backup is a stopped clone with no groups or permissions. If history cannot be read, a live worker gets a handoff request automatically. An offline worker with unreadable history must come back online first.

<details markdown="1">
<summary>Choose how much history to carry</summary>

`--history` picks how the conversation is carried:

- `auto` (the default) installs the translated history natively. If that
  fails, the new conversation points the agent at the history saved as files.
- `summary` always asks the source agent for a summary of the earlier work
  first, as a large cut does automatically.
- `truncate` cuts without a summary, whatever the size of the cut; the
  carried notice names what was cut and where the full transcript is.
- `context-file` always uses the files.
- `handoff` first asks the agent, through its inbox, to write a handoff for its
  successor and submit it with `tclaude agent morph-handoff -f <file>`. The morph
  applies once the handoff is in and the agent is idle. The translated
  transcript is still kept beside the handoff. If no handoff arrives within 30
  minutes, the morph goes ahead with the files instead, stopping the agent if it
  is stuck.

</details>

### clone

To explore two approaches, run `tclaude agent clone` from the worker. Give it a follow-up such as `tclaude agent clone "Try a smaller patch"`. The sibling inherits groups, roles and grants. By default it gets a conversation copy. Pass `--no-copy-conv` for a fresh start. [Check copy support](harnesses.md#capability-matrix) before forking. Ownership requires `--copy-ownership`. To [limit what a clone inherits](permissions-and-audit.md#what-an-agent-can-give-others), review the source grants before launch. Use `--cwd` to change checkouts. When joining another group, review the destination sandbox and environment. With `--group`, use `--keep-sandbox` and `--keep-environment` to retain the source group’s settings.

### seance

`seance [question]` asks a dead predecessor one question: the daemon
resumes the retired incarnation headlessly for a single turn and returns
only its answer — nothing is reanimated. `--back N` walks further up the
chain; `--target` consults another agent's predecessor or an exact dead
generation; `--model`/`--effort` pick the medium (not with Vibe, which keeps the
conversation's own); `--print-cmd` dry-runs for free. Turns are capped at 10 minutes, are billable, and need the
predecessor's launch directory to still exist.

### stop and resume

Use `tclaude agent stop reviewer` to pause work and `tclaude agent resume reviewer` to continue. Save work first. Stop escalates to killing the process if it cannot exit cleanly. `--force` kills the pane immediately.

For `error:missing_cwd`, restore the working directory or request approval for `--recreate-dir`. For `error:start_folder_changed`, inspect both paths before granting access to the new destination with `--start-folder`. A changed symlink can expose a different folder. Only the operator can accept that change. Gemini and pi need the original folder to continue.

### retire, reinstate, delete

**Retire can remove the agent’s worktree, including ignored files.** Use `tclaude agent retire reviewer --no-delete-worktree` to keep the checkout. Use [stop](#stop-and-resume) for a temporary pause.

- **Retire** drops memberships, revokes grants and keeps the conversation. Shared and pre-existing worktrees stay. Unmerged branches survive. On `unsaved_changes` (exit 6), inspect the listed files. Commit them, keep the worktree or use `--discard-changes` to lose all unsaved work.
- **Reinstate** brings the agent back. Restore memberships and grants separately. Denials persist.
- **Delete** permanently removes the transcript and identity. Stop the session first. `--force` permits deletion while it runs.

Retiring or deleting a worker also removes schedules and cancels runs. Use `--keep-dependents` to preserve schedules. Check which jobs need to be enabled again after reinstatement.

<details markdown="1">
<summary>What happens to schedules and running tasks?</summary>

- It removes the agent's own cron jobs, standing orders and automations
  (trigger rules), plus the cron jobs and standing orders addressed to it.
- It cancels the process runs scoped to it.
- It clears template steps pinned to it. Those steps go back to their role,
  or to nobody yet, saved as a new template version with the note
  "cleared <agent> after it was retired". A step pinned to an agent is
  cleared only when the operator retires it, or an agent with
  `process.templates.manage` does.

`--keep-dependents` keeps all of that instead. The cron jobs and standing
orders the agent owns are then disabled, and a reinstate does not turn them
back on.

Either way, a running step the agent held falls back to its If-nobody rule
right away. The outcome lists what went. In the dashboard, the retire and
delete dialogs, single and bulk, list what would go with a checkbox that is
checked by default. Unchecking it is `--keep-dependents`. For an agent on
a linked node, the dialog says the cascade happens on that node; keeping
them is only possible from there.

</details>

### dir

`dir [selector]` reports the directory an agent is working in — the
current dir by default, `--start` for the immutable launch dir,
`--worktree` for the repo root. `--open` opens a terminal there via the
daemon, and `--repair` recreates your own deleted startup directory
(self-only, `self.dir-repair`, at a daemon-selected path).

### Other verbs

- `remote-control [on|off|toggle|status]` toggles Claude Code Remote
  Access on an agent; `status` reads the live pane and self-heals the
  tracked flag. Claude Code only — see [Remote](remote.md).
- `interrupt` interrupts an active Codex app-server turn;
  `codex-app-server status` shows drive diagnostics.
- `sandbox show|set` (formerly `sandbox-impl`, now a deprecated alias)
  reads or assigns the durable sandbox implementation and sandbox profile
  an agent relaunches under; `set --restart` applies it to a
  running, idle agent by stopping, assigning and resuming it. Its slug
  (`agent.sandbox-impl`) is deliberately not owner-conferred and not
  default-granted — effectively human-only. See
  [Sandboxing](sandboxing.md).

See [Teams at scale](teams-at-scale.md) for aliases, tags, task links and `present-pr`.

### Diagnosing slow startup

Enable **Config → Logs & housekeeping → Logging → Startup timings** and save. Start a worker and filter **Diagnostics → Logs** for `startup timing`. You can also search `~/.tclaude/data/output.log` for the same phrase.
